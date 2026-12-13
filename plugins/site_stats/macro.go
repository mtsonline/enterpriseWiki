package site_stats

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// statsMacro (::stats) shows the reads of the page it is on, or of the
// category of the page with its subcategories (decision of the project
// owner, 12.12.2026): by default only to people with the permission to see
// statistics, all others do not see it; someone with that permission who
// may change the page can release the numbers of the page's blocks to all
// its readers (table plugin_stats_public). Who read a page is never shown
// here.
type statsMacro struct{ s *site }

func lm(en, de string) map[string]string { return map[string]string{"en": en, "de": de} }

func (statsMacro) Name() string  { return "stats" }
func (statsMacro) Group() string { return "data" }
func (statsMacro) Labels() map[string]string {
	return lm("Statistics", "Statistik")
}
func (statsMacro) Description() map[string]string {
	return lm("How often this page or the pages of its category were read. Only people who may see statistics see it, unless released for all readers.",
		"Wie oft diese Seite oder die Seiten ihrer Kategorie gelesen wurden. Nur Personen, die Statistik sehen dürfen, sehen den Baustein, außer er ist für alle freigegeben.")
}
func (statsMacro) HasBody() bool { return false }

// The spans a block may show (days).
var macroDays = []string{"7", "30", "90", "365"}

func (statsMacro) Params() []content.MacroParam {
	return []content.MacroParam{
		{Name: "show", Labels: lm("Show", "Zeigen"), Type: "select", Options: []string{"page", "category"}, Default: "page",
			OptionLabels: map[string]map[string]string{"page": lm("This page", "Diese Seite"), "category": lm("The category of the page with its subcategories", "Die Kategorie der Seite mit Unterkategorien")}},
		{Name: "days", Labels: lm("Days", "Tage"), Type: "select", Options: macroDays, Default: "30"},
		{Name: "title", Labels: lm("Heading", "Überschrift"), Type: "text"},
	}
}

// topInBlock is how many pages the block of a category lists.
const topInBlock = 5

func (m statsMacro) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	s := m.s
	if mc.ElementID == 0 || !s.host.Active() {
		return "", nil
	}
	may := perm.HasP(mc.Principal, id+".view")
	public, err := s.released(ctx, mc.ElementID)
	if err != nil {
		return "", err
	}
	if !may && !public {
		return "", nil // not shown at all (the default)
	}
	n := 30
	if v := mc.Params["days"]; slices.Contains(macroDays, v) {
		n, _ = strconv.Atoi(v)
	}
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 1-n)
	t := func(key string, params map[string]string) string { return s.host.T(ctx, mc.Lang, key, params) }
	esc := html.EscapeString
	var perDay []Day
	var top []blockPage
	if mc.Params["show"] == "category" {
		if perDay, top, err = s.categoryReads(ctx, mc, from); err != nil {
			return "", err
		}
	} else if perDay, err = s.daySums(ctx, from, "element", mc.ElementID); err != nil {
		return "", err
	}
	total := int64(0)
	for _, d := range perDay {
		total += d.Guests + d.Users
	}
	title := strings.TrimSpace(mc.Params["title"])
	if title == "" {
		title = t("site.stats.title", nil)
	}
	hid := fmt.Sprintf("ews-%d-%d", mc.ElementID, mc.Index)
	var b strings.Builder
	b.WriteString(`<section class="ews-block" aria-labelledby="` + hid + `"><h2 id="` + hid + `">` + esc(title) + `</h2>`)
	b.WriteString(`<p class="ews-total">` + esc(t("site.stats.block_total", map[string]string{"n": strconv.FormatInt(total, 10), "days": strconv.Itoa(n)})) + `</p>`)
	var rows strings.Builder
	for i := len(perDay) - 1; i >= 0; i-- {
		if d := perDay[i]; d.Guests+d.Users > 0 {
			rows.WriteString(`<tr><th scope="row">` + esc(d.Day) + `</th><td>` + strconv.FormatInt(d.Guests+d.Users, 10) + `</td></tr>`)
		}
	}
	if rows.Len() > 0 {
		b.WriteString(`<details><summary>` + esc(t("site.stats.per_day", nil)) + `</summary><table class="ew-table"><caption class="sr-only">` + esc(t("site.stats.per_day", nil)) +
			`</caption><thead><tr><th scope="col">` + esc(t("site.stats.day", nil)) + `</th><th scope="col">` + esc(t("site.stats.count", nil)) + `</th></tr></thead><tbody>` +
			rows.String() + `</tbody></table></details>`)
	}
	if len(top) > 0 {
		b.WriteString(`<h3>` + esc(t("site.stats.top", nil)) + `</h3><ol class="ews-top">`)
		for _, p := range top {
			b.WriteString(`<li><a href="/e/` + strconv.FormatInt(p.ID, 10) + `">` + esc(p.Title) + `</a> (` + strconv.FormatInt(p.Count, 10) + `)</li>`)
		}
		b.WriteString(`</ol>`)
	}
	// the release: seen by who may change it; the application adds the button
	if may && s.mayChange(identity.With(ctx, mc.Principal), mc.ElementID) {
		state := "0"
		if public {
			state = "1"
		}
		b.WriteString(`<div data-ew-widget="site.stats.public" data-element="` + strconv.FormatInt(mc.ElementID, 10) + `" data-public="` + state + `"></div>`)
	} else if public && may {
		b.WriteString(`<p class="ew-help">` + esc(t("site.stats.released", nil)) + `</p>`)
	}
	b.WriteString(`</section>`)
	return b.String(), nil
}

// blockPage is a page listed in the block of a category.
type blockPage struct {
	ID    int64
	Title string
	Count int64
}

// categoryReads are the reads per day of the pages in the category of the
// block and below it that the viewer may see, and the pages read most.
func (s *site) categoryReads(ctx context.Context, mc content.MacroContext, from time.Time) ([]Day, []blockPage, error) {
	f, err := s.host.ACL.ElementFilter(ctx, mc.Principal, acl.View)
	if err != nil {
		return nil, nil, err
	}
	args := []any{mc.CategoryID, from}
	cond := f.SQL("e", &args)
	// acl: filtered (ElementFilter)
	rows, err := s.host.DB.Query(ctx, `SELECT d.day, coalesce(sum(d.count) FILTER (WHERE d.audience = 'guest'), 0), coalesce(sum(d.count) FILTER (WHERE d.audience = 'user'), 0)
		FROM plugin_stats_daily d JOIN elements e ON e.id = d.object_id
		WHERE d.object_kind = 'element' AND d.day >= $2 AND e.deleted_at IS NULL
		  AND e.category_id IN (SELECT id FROM categories WHERE path <@ (SELECT path FROM categories WHERE id = $1) AND deleted_at IS NULL)
		  AND `+cond+` GROUP BY d.day`, args...)
	if err != nil {
		return nil, nil, err
	}
	got := map[string]Day{}
	for rows.Next() {
		var d Day
		var day time.Time
		if err := rows.Scan(&day, &d.Guests, &d.Users); err != nil {
			rows.Close()
			return nil, nil, err
		}
		d.Day = day.Format(time.DateOnly)
		got[d.Day] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var perDay []Day
	for d := from; !d.After(time.Now().UTC()); d = d.AddDate(0, 0, 1) {
		k := d.Format(time.DateOnly)
		perDay = append(perDay, Day{Day: k, Guests: got[k].Guests, Users: got[k].Users})
	}
	args = []any{mc.CategoryID, from, mc.Lang, topInBlock}
	cond = f.SQL("e", &args)
	// acl: filtered (ElementFilter)
	rows, err = s.host.DB.Query(ctx, `SELECT e.id, COALESCE(NULLIF(e.titles->>$3, ''), e.titles->>e.original_lang, ''), sum(d.count)
		FROM plugin_stats_daily d JOIN elements e ON e.id = d.object_id
		WHERE d.object_kind = 'element' AND d.day >= $2 AND e.deleted_at IS NULL
		  AND e.category_id IN (SELECT id FROM categories WHERE path <@ (SELECT path FROM categories WHERE id = $1) AND deleted_at IS NULL)
		  AND `+cond+` GROUP BY e.id ORDER BY 3 DESC, e.id LIMIT $4`, args...)
	if err != nil {
		return nil, nil, err
	}
	top, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (blockPage, error) {
		var p blockPage
		return p, r.Scan(&p.ID, &p.Title, &p.Count)
	})
	return perDay, top, err
}

// released reports whether the numbers of the blocks on an element are
// released to all its readers.
func (s *site) released(ctx context.Context, elementID int64) (bool, error) {
	var ok bool
	err := s.host.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_stats_public WHERE element_id = $1)`, elementID).Scan(&ok)
	return ok, err
}

// setPublic releases the numbers of the statistics blocks on a page to all
// its readers, or takes the release back: only who may see statistics and
// change the page; with an audit entry, and the page counts as changed (so
// kept copies for guests are renewed).
func (s *site) setPublic(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".view"); err != nil {
		return nil, err
	}
	eid, err := httpx.PathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Public *bool `json:"public"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return nil, err
	}
	if in.Public == nil {
		return nil, apperr.BadRequest("say whether the numbers are public (public: true or false)")
	}
	ctx := r.Context()
	if _, err := s.host.Content.ElementCategory(ctx, eid, acl.Edit); err != nil {
		return nil, err
	}
	before, err := s.released(ctx, eid)
	if err != nil {
		return nil, err
	}
	if before == *in.Public {
		return map[string]any{"public": before}, nil
	}
	var after func()
	err = pgx.BeginFunc(ctx, s.host.DB, func(tx pgx.Tx) error {
		var err error
		if *in.Public {
			_, err = tx.Exec(ctx, `INSERT INTO plugin_stats_public (element_id, released_by) VALUES ($1, $2) ON CONFLICT DO NOTHING`, eid, userID(ctx))
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM plugin_stats_public WHERE element_id = $1`, eid)
		}
		if err != nil {
			return err
		}
		action := "site.stats.private"
		if *in.Public {
			action = "site.stats.public"
		}
		if err := audit.Log(ctx, tx, action, "element", eid, map[string]bool{"public": before}, map[string]bool{"public": *in.Public}); err != nil {
			return err
		}
		after, err = s.host.Content.TouchTx(ctx, tx, eid)
		return err
	})
	if err != nil {
		return nil, err
	}
	if after != nil {
		after()
	}
	return map[string]any{"public": *in.Public}, nil
}

// mayChange reports whether the person of ctx may change the element.
func (s *site) mayChange(ctx context.Context, elementID int64) bool {
	_, err := s.host.Content.ElementCategory(ctx, elementID, acl.Edit)
	return err == nil
}

// userID is the signed-in person of ctx (0: none).
func userID(ctx context.Context) int64 {
	if p := identity.From(ctx); p != nil {
		return p.UserID
	}
	return 0
}
