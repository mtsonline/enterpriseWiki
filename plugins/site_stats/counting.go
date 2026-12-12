package site_stats

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/consent"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

const (
	flushEvery   = 10 * time.Second
	cleanupEvery = 6 * time.Hour
)

// Modes of counting for guests and for signed-in people.
const (
	modeCount   = "count"   // anonymous sums, without asking (the default)
	modeConsent = "consent" // anonymous sums, only after consent (purpose site.stats.counting)
	modeOff     = "off"     // not counted
)

// settings are the administration's choices (plugin_settings.site.stats).
type settings struct {
	Guests, Users string // a mode
	Readers       bool   // keep who read a page (with consent, purpose site.stats.readers)
	RespectGPC    bool   // a browser that asks not to be followed is not counted
	CountBots     bool   // count programs that say they are one (default: no)
	ExcludeGroups []int64
}

func (s *site) settings() settings {
	m := s.host.Settings()
	mode := func(key string) string {
		switch v, _ := m[key].(string); v {
		case modeConsent, modeOff:
			return v
		}
		return modeCount
	}
	out := settings{Guests: mode("guests"), Users: mode("users"), RespectGPC: true}
	if v, ok := m["readers"].(bool); ok {
		out.Readers = v
	}
	if v, ok := m["respect_gpc"].(bool); ok {
		out.RespectGPC = v
	}
	if v, ok := m["count_bots"].(bool); ok {
		out.CountBots = v
	}
	if list, ok := m["exclude_groups"].([]any); ok {
		for _, x := range list {
			if g, ok := groupID(x); ok {
				out.ExcludeGroups = append(out.ExcludeGroups, g)
			}
		}
	}
	return out
}

// groupID reads the id of a group from the settings: a number as JSON
// (float64) or YAML (int) gives it, positive and whole.
func groupID(x any) (int64, bool) {
	switch v := x.(type) {
	case int:
		return int64(v), v > 0
	case int64:
		return v, v > 0
	case float64:
		return int64(v), v > 0 && v == math.Trunc(v) && v <= math.MaxInt64
	case json.Number:
		n, err := v.Int64()
		return n, err == nil && n > 0
	}
	return 0, false
}

// botMarks are parts of the browser name (User-Agent) of programs that
// read pages: search engines, previews of links, tools and browsers run
// without a screen. A program that hides is not found; the counts stay
// a guide, not a proof.
var botMarks = []string{"bot", "crawl", "spider", "slurp", "archiver", "facebookexternalhit", "embedly", "preview",
	"headless", "lighthouse", "python-", "curl/", "wget/", "go-http-client", "okhttp", "java/", "libwww", "httpclient", "scrapy", "phantomjs"}

// isBot reports whether a browser name is one of a program (or empty).
func isBot(ua string) bool {
	ua = strings.ToLower(ua)
	return ua == "" || slices.ContainsFunc(botMarks, func(m string) bool { return strings.Contains(ua, m) })
}

// key is one daily sum.
type key struct {
	day      string // YYYY-MM-DD, UTC
	kind     string
	objectID int64
	audience string
}

// read is one "who read" entry.
type read struct {
	day       string
	elementID int64
	userID    int64
}

// site is the plugin on one site, with the counts not written yet.
type site struct {
	host *coreplugin.Host

	mu       sync.Mutex
	counts   map[key]int64
	reads    map[read]bool
	flushing sync.Mutex // one write at a time
}

func newSite(host *coreplugin.Host) *site {
	return &site{host: host, counts: map[key]int64{}, reads: map[read]bool{}}
}

// hit is what the application reports when it shows a page.
type hit struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
}

// countHit counts one page shown, if the settings and the reader allow it.
// It answers the same in every case (204), so the answer tells nothing
// about what is counted or what exists.
func (s *site) countHit(w http.ResponseWriter, r *http.Request) (any, error) {
	var in hit
	if err := httpx.Decode(r, &in); err != nil {
		return nil, err
	}
	if (in.Kind != "element" && in.Kind != "category") || in.ID < 0 {
		return nil, apperr.BadRequest("kind is element or category, id a number")
	}
	ctx := r.Context()
	st := s.settings()
	p := identity.From(ctx)
	user := p != nil && p.UserID > 0
	mode, audience := st.Guests, "guest"
	if user {
		mode, audience = st.Users, "user"
	}
	switch {
	case mode == modeOff,
		st.RespectGPC && (r.Header.Get("Sec-GPC") == "1" || r.Header.Get("DNT") == "1"),
		!st.CountBots && isBot(r.UserAgent()),
		user && slices.ContainsFunc(p.Groups, func(g int64) bool { return slices.Contains(st.ExcludeGroups, g) }),
		!s.visible(ctx, in.Kind, in.ID):
		return httpx.NoContent{}, nil
	}
	cfg := s.host.Config.Get().Consent
	if mode == modeConsent {
		ok, err := consent.Given(ctx, s.host.DB, cfg, purposeCounting)
		if err != nil || !ok {
			return httpx.NoContent{}, err
		}
	}
	day := time.Now().UTC().Format(time.DateOnly)
	var who *read
	if user && st.Readers && in.Kind == "element" {
		if ok, err := consent.Given(ctx, s.host.DB, cfg, purposeReaders); err != nil {
			return nil, err
		} else if ok {
			who = &read{day, in.ID, p.UserID}
		}
	}
	if s.add(key{day, in.Kind, in.ID, audience}, who) {
		// too many waiting: write now rather than grow
		if err := s.flush(context.WithoutCancel(ctx)); err != nil {
			s.host.Log.Warn("statistics: writing the counts failed", "err", err)
		}
	}
	return httpx.NoContent{}, nil
}

// visible reports whether the reader may see the element or category: what
// one may not see is never counted (and the answer does not tell).
func (s *site) visible(ctx context.Context, kind string, id int64) bool {
	if kind == "category" {
		return s.host.ACL.Can(ctx, identity.From(ctx), id, acl.View)
	}
	_, err := s.host.Content.ElementCategory(ctx, id, acl.View)
	return err == nil
}

// add keeps a count (and who read) and reports whether so many wait that
// they should be written now.
func (s *site) add(k key, who *read) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts[k]++
	if who != nil {
		s.reads[*who] = true
	}
	return int64(len(s.counts)+len(s.reads)) >= s.host.Limit(id+".pending")
}

func (s *site) take() (map[key]int64, map[read]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, r := s.counts, s.reads
	s.counts, s.reads = map[key]int64{}, map[read]bool{}
	return c, r
}

// flush writes the waiting counts, each kind in one statement. If writing
// fails, the counts go back to wait for the next time (nothing is lost
// while the process runs).
func (s *site) flush(ctx context.Context) error {
	s.flushing.Lock()
	defer s.flushing.Unlock()
	counts, reads := s.take()
	if len(counts) == 0 && len(reads) == 0 {
		return nil
	}
	err := s.write(ctx, counts, reads)
	if err != nil {
		s.mu.Lock()
		for k, n := range counts {
			s.counts[k] += n
		}
		for r := range reads {
			s.reads[r] = true
		}
		s.mu.Unlock()
	}
	return err
}

func (s *site) write(ctx context.Context, counts map[key]int64, reads map[read]bool) error {
	if len(counts) > 0 {
		var days, kinds, audiences []string
		var ids, ns []int64
		for k, n := range counts {
			days, kinds, ids, audiences, ns = append(days, k.day), append(kinds, k.kind), append(ids, k.objectID), append(audiences, k.audience), append(ns, n)
		}
		if _, err := s.host.DB.Exec(ctx, `INSERT INTO plugin_stats_daily (day, object_kind, object_id, audience, count)
			SELECT d::date, k, i, a, n FROM unnest($1::text[], $2::text[], $3::bigint[], $4::text[], $5::bigint[]) AS x(d, k, i, a, n)
			ON CONFLICT (day, object_kind, object_id, audience) DO UPDATE SET count = plugin_stats_daily.count + EXCLUDED.count`,
			days, kinds, ids, audiences, ns); err != nil {
			return err
		}
	}
	if len(reads) > 0 {
		var days []string
		var elements, users []int64
		for r := range reads {
			days, elements, users = append(days, r.day), append(elements, r.elementID), append(users, r.userID)
		}
		if _, err := s.host.DB.Exec(ctx, `INSERT INTO plugin_stats_readers (day, element_id, user_id)
			SELECT d::date, e, u FROM unnest($1::text[], $2::bigint[], $3::bigint[]) AS x(d, e, u) ON CONFLICT DO NOTHING`,
			days, elements, users); err != nil {
			return err
		}
	}
	return nil
}

// cleanup removes what is kept longer than allowed, and who read a page of
// people who no longer agree (withdrawn, or a new version of the text not
// agreed to yet) or no longer exist.
func (s *site) cleanup(ctx context.Context) error {
	if _, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_stats_daily WHERE day < current_date - $1::int`, s.host.Limit(id+".keep_days")); err != nil {
		return err
	}
	if _, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_stats_readers WHERE day < current_date - $1::int`, s.host.Limit(id+".readers_days")); err != nil {
		return err
	}
	version := 0
	for _, a := range consent.Active(s.host.Config.Get().Consent, nil) {
		if a.ID == purposeReaders {
			version = a.Version
		}
	}
	_, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_stats_readers r WHERE NOT EXISTS (
			SELECT 1 FROM consents c WHERE c.user_id = r.user_id AND c.kind = $1 AND c.version = $2 AND c.granted)`,
		consent.Kind(purposeReaders), version)
	return err
}

// close writes what is waiting when the site closes.
func (s *site) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.flush(ctx); err != nil {
		s.host.Log.Warn("statistics: writing the counts at the end failed", "err", err)
	}
}
