package site_stats

import (
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/httpx"
)

// The longest span one question covers, and the most pages in a list.
const (
	maxDays = 366
	topMax  = 20
)

func (s *site) routes() {
	// a page shown: counted as the settings say (always 204)
	// action: site.stats.hit
	s.host.Handle("POST", "/hit", s.countHit)
	// the sums of the last days and the pages read most (of those the
	// caller may see)
	// action: site.stats.summary
	s.host.Handle("GET", "/summary", s.summary)
	// how often one page was read per day
	// action: site.stats.elements.get
	s.host.Handle("GET", "/elements/{id}", s.element)
	// who read one page (only people who agreed), per day
	// action: site.stats.elements.readers
	s.host.Handle("GET", "/elements/{id}/readers", s.readers)
}

// days reads the span of a question (1 to maxDays, default 30) and
// returns its first day.
func days(r *http.Request) (int, time.Time) {
	n := min(max(httpx.QueryInt(r, "days", 30), 1), maxDays)
	return n, time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 1-n)
}

// Day is the count of one day, by guests and by signed-in people.
type Day struct {
	Day    string `json:"day"`
	Guests int64  `json:"guests"`
	Users  int64  `json:"users"`
}

// Top is a page read often, with its title per language.
type Top struct {
	ID     int64             `json:"id"`
	Titles map[string]string `json:"titles"`
	Count  int64             `json:"count"`
}

// summary: the sums per day over all pages and categories, and the pages
// read most in the span that the caller may see.
func (s *site) summary(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".view"); err != nil {
		return nil, err
	}
	ctx := r.Context()
	n, from := days(r)
	perDay, err := s.daySums(r, from, "", 0)
	if err != nil {
		return nil, err
	}
	// the most read pages, more than shown: some may be hidden from the caller
	rows, err := s.host.DB.Query(ctx, `SELECT object_id, sum(count) FROM plugin_stats_daily
		WHERE object_kind = 'element' AND day >= $1 GROUP BY object_id ORDER BY 2 DESC, 1 LIMIT $2`, from, topMax*5)
	if err != nil {
		return nil, err
	}
	type idCount struct{ id, n int64 }
	cands, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (idCount, error) {
		var x idCount
		return x, r.Scan(&x.id, &x.n)
	})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(cands))
	for i, c := range cands {
		ids[i] = c.id
	}
	seen, err := s.host.Content.VisibleElements(ctx, ids)
	if err != nil {
		return nil, err
	}
	var shown []int64
	for _, c := range cands {
		if seen[c.id] && len(shown) < topMax {
			shown = append(shown, c.id)
		}
	}
	titles := map[int64]map[string]string{}
	if len(shown) > 0 {
		// acl: only elements VisibleElements let through
		rows, err := s.host.DB.Query(ctx, `SELECT id, titles FROM elements WHERE id = ANY($1)`, shown)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var t map[string]string
			if err := rows.Scan(&id, &t); err != nil {
				rows.Close()
				return nil, err
			}
			titles[id] = t
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	top := []Top{}
	for _, c := range cands {
		if slices.Contains(shown, c.id) {
			top = append(top, Top{ID: c.id, Titles: titles[c.id], Count: c.n})
		}
	}
	return map[string]any{"days": n, "per_day": perDay, "top": top}, nil
}

// daySums are the sums per day from from on, of one object or of all
// (kind empty); every day of the span is there, also without counts.
func (s *site) daySums(r *http.Request, from time.Time, kind string, objectID int64) ([]Day, error) {
	rows, err := s.host.DB.Query(r.Context(), `SELECT day, coalesce(sum(count) FILTER (WHERE audience = 'guest'), 0), coalesce(sum(count) FILTER (WHERE audience = 'user'), 0)
		FROM plugin_stats_daily WHERE day >= $1 AND ($2 = '' OR (object_kind = $2 AND object_id = $3)) GROUP BY day`, from, kind, objectID)
	if err != nil {
		return nil, err
	}
	got := map[string]Day{}
	for rows.Next() {
		var d Day
		var day time.Time
		if err := rows.Scan(&day, &d.Guests, &d.Users); err != nil {
			rows.Close()
			return nil, err
		}
		d.Day = day.Format(time.DateOnly)
		got[d.Day] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []Day{}
	for d := from; !d.After(time.Now().UTC()); d = d.AddDate(0, 0, 1) {
		k := d.Format(time.DateOnly)
		out = append(out, Day{Day: k, Guests: got[k].Guests, Users: got[k].Users})
	}
	return out, nil
}

// elementID reads the page of a question that the caller may see; a page
// they may not see answers like one that does not exist.
func (s *site) elementID(r *http.Request) (int64, error) {
	eid, err := httpx.PathID(r, "id")
	if err != nil {
		return 0, err
	}
	if _, err := s.host.Content.ElementCategory(r.Context(), eid, acl.View); err != nil {
		return 0, apperr.NotFound("element")
	}
	return eid, nil
}

// element: how often one page was read per day.
func (s *site) element(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".view"); err != nil {
		return nil, err
	}
	eid, err := s.elementID(r)
	if err != nil {
		return nil, err
	}
	n, from := days(r)
	perDay, err := s.daySums(r, from, "element", eid)
	return map[string]any{"id": eid, "days": n, "per_day": perDay}, err
}

// Reader is a person who read the page, with the days.
type Reader struct {
	UserID int64    `json:"user_id"`
	Name   string   `json:"name"`
	Days   []string `json:"days"`
}

// readers: who read one page in the span, only people who agreed (the
// rows of others are deleted when they withdraw).
func (s *site) readers(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".readers"); err != nil {
		return nil, err
	}
	eid, err := s.elementID(r)
	if err != nil {
		return nil, err
	}
	_, from := days(r)
	rows, err := s.host.DB.Query(r.Context(), `SELECT user_id, array_agg(day ORDER BY day) FROM plugin_stats_readers
		WHERE element_id = $1 AND day >= $2 GROUP BY user_id ORDER BY max(day) DESC LIMIT 500`, eid, from)
	if err != nil {
		return nil, err
	}
	var out []Reader
	var ids []int64
	for rows.Next() {
		var rd Reader
		var ds []time.Time
		if err := rows.Scan(&rd.UserID, &ds); err != nil {
			rows.Close()
			return nil, err
		}
		for _, d := range ds {
			rd.Days = append(rd.Days, d.Format(time.DateOnly))
		}
		out = append(out, rd)
		ids = append(ids, rd.UserID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	names, err := s.host.Content.PeopleNames(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	// only people the caller may see by the rules of the people blocks
	list := []Reader{}
	for _, rd := range out {
		if rd.Name = names[rd.UserID]; rd.Name != "" {
			list = append(list, rd)
		}
	}
	return map[string]any{"id": eid, "readers": list}, nil
}
