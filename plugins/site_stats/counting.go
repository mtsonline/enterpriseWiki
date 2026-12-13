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

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/consent"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/useragent"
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

// settings is what applies to one report: the settings of the instance
// that counts it, and the uploaded databases of countries and networks
// (the only settings of the plugin itself).
type settings struct {
	instSettings
	GeoCountry, GeoASN string // file hashes
}

// globalGeo returns the hashes of the uploaded databases.
func (s *site) globalGeo() (country, asn string) {
	m := s.host.Settings()
	country, _ = m["geo_country"].(string)
	asn, _ = m["geo_asn"].(string)
	return country, asn
}

// settingsOf adds the databases to the settings of an instance.
func (s *site) settingsOf(in instance) settings {
	st := settings{instSettings: in.settings}
	st.GeoCountry, st.GeoASN = s.globalGeo()
	return st
}

// settingsFor returns the settings of the instance that counts a
// category; ok is false where no instance counts.
func (s *site) settingsFor(ctx context.Context, category int64) (settings, bool, error) {
	in, ok, err := s.scope.forCategory(ctx, category)
	if err != nil || !ok {
		return settings{}, false, err
	}
	return s.settingsOf(in), true, nil
}

// siteSettings returns the settings of the instance of the whole site,
// which alone counts what belongs to no category.
func (s *site) siteSettings(ctx context.Context) (settings, bool, error) {
	in, ok, err := s.scope.forSite(ctx)
	if err != nil || !ok {
		return settings{}, false, err
	}
	return s.settingsOf(in), true, nil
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
	host  *coreplugin.Host
	scope *scope

	mu       sync.Mutex
	counts   map[key]int64
	reads    map[read]bool
	dims     map[dimKey]int64
	flushing sync.Mutex // one write at a time

	geoCountry, geoASN geoDB
}

func newSite(host *coreplugin.Host) *site {
	return &site{host: host, scope: &scope{db: host.DB}, counts: map[key]int64{}, reads: map[read]bool{}, dims: map[dimKey]int64{}}
}

// hit is what the application reports when it shows a page.
type hit struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
	// Ref: the domain of another site the reader came from (first page of
	// a visit only); Lang: the language of the interface
	Ref  string `json:"ref,omitempty"`
	Lang string `json:"lang,omitempty"`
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
	category, visible := s.categoryOf(ctx, in.Kind, in.ID)
	if !visible {
		return httpx.NoContent{}, nil
	}
	st, ok, err := s.settingsFor(ctx, category)
	if err != nil || !ok {
		return httpx.NoContent{}, err
	}
	audience, ok, err := s.counted(r, st)
	if err != nil || !ok {
		return httpx.NoContent{}, err
	}
	p := identity.From(ctx)
	user := audience == "user"
	cfg := s.host.Config.Get().Consent
	day := time.Now().UTC().Format(time.DateOnly)
	var who *read
	if user && st.Readers && in.Kind == "element" {
		if ok, err := consent.Given(ctx, s.host.DB, cfg, purposeReaders); err != nil {
			return nil, err
		} else if ok {
			who = &read{day, in.ID, p.UserID}
		}
	}
	var dims []dimKey
	if st.Referrer {
		if d := s.referrer(in.Ref); d != "" {
			dims = append(dims, dimKey{day, dimReferrer, d})
		}
	}
	if st.Device {
		dims = append(dims, dimKey{day, dimDevice, deviceOf(r.UserAgent())})
	}
	if st.Lang && langRE.MatchString(in.Lang) {
		dims = append(dims, dimKey{day, dimLang, strings.ToLower(in.Lang)})
	}
	if country, network := s.geoValues(ctx, st); country != "" || network != "" {
		if country != "" {
			dims = append(dims, dimKey{day, dimCountry, country})
		}
		if network != "" {
			dims = append(dims, dimKey{day, dimASN, network})
		}
	}
	if s.add(key{day, in.Kind, in.ID, audience}, who, dims...) {
		s.flushSoon(r)
	}
	return httpx.NoContent{}, nil
}

// flushSoon writes now when too many counts wait, rather than grow.
func (s *site) flushSoon(r *http.Request) {
	if err := s.flush(context.WithoutCancel(r.Context())); err != nil {
		s.host.Log.Warn("statistics: writing the counts failed", "err", err)
	}
}

// counted reports whether a report of this reader is counted at all, and
// as which audience: the mode of the audience, a browser that asks not to
// be tracked, a program, an excluded group, consent where asked for.
func (s *site) counted(r *http.Request, st settings) (string, bool, error) {
	p := identity.From(r.Context())
	user := p != nil && p.UserID > 0
	mode, audience := st.Guests, "guest"
	if user {
		mode, audience = st.Users, "user"
	}
	switch {
	case mode == modeOff,
		st.RespectGPC && useragent.NoTracking(r.Header.Get("Sec-GPC"), r.Header.Get("DNT")),
		!st.CountBots && useragent.IsBot(r.UserAgent()),
		user && slices.ContainsFunc(p.Groups, func(g int64) bool { return slices.Contains(st.Exclude, g) }):
		return audience, false, nil
	}
	if mode == modeConsent {
		ok, err := consent.Given(r.Context(), s.host.DB, s.host.Config.Get().Consent, purposeCounting)
		return audience, ok, err
	}
	return audience, true, nil
}

// countDownload counts a file downloaded, of a file element (attachment)
// or of the media library (medium); the core checked the permission and
// delivered it. Counted under the same rules as a page.
func (s *site) countDownload(r *http.Request, kind string, objectID int64) {
	ctx := r.Context()
	var st settings
	var ok bool
	var err error
	switch kind {
	case "attachment": // a file element: the instance of its category
		category, visible := s.categoryOf(ctx, "element", objectID)
		if !visible {
			return
		}
		st, ok, err = s.settingsFor(ctx, category)
	case "medium": // the media library belongs to no category
		st, ok, err = s.siteSettings(ctx)
	default:
		return
	}
	if err != nil || !ok || !st.Downloads {
		return
	}
	audience, ok, err := s.counted(r, st)
	if err != nil || !ok {
		return
	}
	if s.add(key{time.Now().UTC().Format(time.DateOnly), kind, objectID, audience}, nil) {
		s.flushSoon(r)
	}
}

// categoryOf returns the category of an element (or the category itself)
// if the reader may see it: what one may not see is never counted (and
// the answer does not tell).
func (s *site) categoryOf(ctx context.Context, kind string, id int64) (int64, bool) {
	if kind == "category" {
		return id, s.host.ACL.Can(ctx, identity.From(ctx), id, acl.View)
	}
	category, err := s.host.Content.ElementCategory(ctx, id, acl.View)
	return category, err == nil
}

// add keeps a count (and who read) and reports whether so many wait that
// they should be written now.
func (s *site) add(k key, who *read, dims ...dimKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k.kind != "" {
		s.counts[k]++
	}
	if who != nil {
		s.reads[*who] = true
	}
	for _, d := range dims {
		s.dims[d]++
	}
	return int64(len(s.counts)+len(s.reads)+len(s.dims)) >= s.host.Limit(id+".pending")
}

func (s *site) take() (map[key]int64, map[read]bool, map[dimKey]int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, r, d := s.counts, s.reads, s.dims
	s.counts, s.reads, s.dims = map[key]int64{}, map[read]bool{}, map[dimKey]int64{}
	return c, r, d
}

// flush writes the waiting counts, each kind in one statement. If writing
// fails, the counts go back to wait for the next time (nothing is lost
// while the process runs).
func (s *site) flush(ctx context.Context) error {
	s.flushing.Lock()
	defer s.flushing.Unlock()
	counts, reads, dims := s.take()
	if len(counts) == 0 && len(reads) == 0 && len(dims) == 0 {
		return nil
	}
	err := s.write(ctx, counts, reads, dims)
	if err != nil {
		s.mu.Lock()
		for k, n := range counts {
			s.counts[k] += n
		}
		for r := range reads {
			s.reads[r] = true
		}
		for d, n := range dims {
			s.dims[d] += n
		}
		s.mu.Unlock()
	}
	return err
}

// write stores the waiting counts in one transaction: written all or
// none, so a retry never counts twice.
func (s *site) write(ctx context.Context, counts map[key]int64, reads map[read]bool, dims map[dimKey]int64) error {
	tx, err := s.host.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := writeTx(ctx, tx, counts, reads, dims); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func writeTx(ctx context.Context, tx pgx.Tx, counts map[key]int64, reads map[read]bool, dims map[dimKey]int64) error {
	if len(dims) > 0 {
		var days, names, values []string
		var ns []int64
		for d, n := range dims {
			days, names, values, ns = append(days, d.day), append(names, d.dim), append(values, d.value), append(ns, n)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_stats_dims (day, dim, value, count)
			SELECT d::date, k, v, n FROM unnest($1::text[], $2::text[], $3::text[], $4::bigint[]) AS x(d, k, v, n)
			ON CONFLICT (day, dim, value) DO UPDATE SET count = plugin_stats_dims.count + EXCLUDED.count`,
			days, names, values, ns); err != nil {
			return err
		}
	}
	if len(counts) > 0 {
		var days, kinds, audiences []string
		var ids, ns []int64
		for k, n := range counts {
			days, kinds, ids, audiences, ns = append(days, k.day), append(kinds, k.kind), append(ids, k.objectID), append(audiences, k.audience), append(ns, n)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_stats_daily (day, object_kind, object_id, audience, count)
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
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_stats_readers (day, element_id, user_id)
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
	if _, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_stats_dims WHERE day < current_date - $1::int`, s.host.Limit(id+".keep_days")); err != nil {
		return err
	}
	if _, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_stats_readers WHERE day < current_date - $1::int`, s.host.Limit(id+".readers_days")); err != nil {
		return err
	}
	// releases of pages that no longer exist
	// acl: internal – cleanup of the plugin's own table
	if _, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_stats_public p WHERE NOT EXISTS (SELECT 1 FROM elements e WHERE e.id = p.element_id)`); err != nil {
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
