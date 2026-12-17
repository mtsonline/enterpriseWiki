package site_stats

import (
	"context"
	"encoding/json"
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
	"github.com/mtsonline/enterprisewiki/internal/geodb"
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
// that counts it, and the databases of countries, networks and cities in
// use (their sources are the only settings of the plugin itself).
type settings struct {
	instSettings
	instance                    int64  // the id of the statistics
	GeoCountry, GeoASN, GeoCity string // sources: file hashes or shippedKey
}

// geoFiles are the sources of the databases in use and where they come
// from (geoUploaded, geoUpdated, geoShipped or geoNone), by dimension.
type geoFiles struct {
	country, asn, city string
	source             map[string]string
}

// globalGeo picks the source of each database: uploaded, else fetched by
// the update, else shipped (geoship.go).
func (s *site) globalGeo() geoFiles {
	m := s.host.Settings()
	updated := s.updatedGeo()
	g := geoFiles{source: map[string]string{}}
	pick := func(dim string, k geodb.Kind, setting string) string {
		if h, _ := m[setting].(string); h != "" {
			g.source[dim] = geoUploaded
			return h
		}
		if u := updated[k]; u.hash != "" {
			g.source[dim] = geoUpdated
			return u.hash
		}
		if s.shipped(k) {
			g.source[dim] = geoShipped
			return shippedKey(k)
		}
		g.source[dim] = geoNone
		return ""
	}
	g.country = pick(dimCountry, geodb.Country, "geo_country")
	g.asn = pick(dimASN, geodb.ASN, "geo_asn")
	g.city = pick(dimCity, geodb.City, "geo_city")
	return g
}

// settingsOf adds the databases to the settings of an instance.
func (s *site) settingsOf(in instance) settings {
	g := s.globalGeo()
	return settings{instSettings: in.settings, instance: in.id, GeoCountry: g.country, GeoASN: g.asn, GeoCity: g.city}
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
	pageDims map[pageDimKey]int64
	visits   []visit
	// hits for the analytics of SDK plugins (Host.Analytics), kept only
	// while a plugin receives them
	hits     []coreplugin.AnalyticsHit
	flushing sync.Mutex // one write at a time

	geoCountry, geoASN, geoCity geoDB
	geo                         geoSources
}

func newSite(host *coreplugin.Host) *site {
	return &site{host: host, scope: &scope{db: host.DB}, counts: map[key]int64{}, reads: map[read]bool{}, dims: map[dimKey]int64{}, pageDims: map[pageDimKey]int64{},
		geoCountry: geoDB{kind: geodb.Country}, geoASN: geoDB{kind: geodb.ASN}, geoCity: geoDB{kind: geodb.City}}
}

// hit is what the application reports when it shows a page.
type hit struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
	// Ref: the domain of another site the reader came from (first page of
	// a visit only); Lang: the language of the interface
	Ref  string `json:"ref,omitempty"`
	Lang string `json:"lang,omitempty"`
	// Device: what the page read from the device (only with consent)
	Device device `json:"device"`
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
	user := audience == "user"
	cfg := s.host.Config.Get().Consent
	now := time.Now()
	day := now.UTC().Format(time.DateOnly)
	var who *read
	if user && st.Readers && in.Kind == "element" {
		if ok, err := consent.Given(ctx, s.host.DB, cfg, purposeReaders); err != nil {
			return nil, err
		} else if ok {
			who = &read{day, in.ID, identity.From(ctx).UserID}
		}
	}
	// the properties of this page shown: the site-wide sums (dims), the
	// sums per page and, where kept, the visit with all of them
	p := props{}
	var dims []dimKey
	site := func(dim, value string) {
		if value != "" {
			p.set(dim, value)
			dims = append(dims, dimKey{day, dim, value})
		}
	}
	if st.Referrer {
		site(dimReferrer, s.referrer(in.Ref))
	}
	if st.Device {
		site(dimDevice, deviceOf(r.UserAgent()))
	}
	if st.Lang && langRE.MatchString(in.Lang) {
		site(dimLang, strings.ToLower(in.Lang))
	}
	country, network, city := s.geoValues(ctx, st)
	site(dimCountry, country)
	site(dimASN, network)
	p.set(dimCity, city)
	browserProps(st, r, p)
	if err := s.deviceProps(ctx, st, in.Device, p); err != nil {
		return nil, err
	}
	pageDims := make([]pageDimKey, 0, len(p))
	for dim, value := range p {
		pageDims = append(pageDims, pageDimKey{day, in.Kind, in.ID, dim, cleanValue(value)})
	}
	var v *visit
	if st.Visits {
		v = &visit{roundTime(now, st.VisitHours), st.instance, in.Kind, in.ID, audience, p}
	}
	if s.keepView(key{day, in.Kind, in.ID, audience}, who, dims, pageDims, v) {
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
	full := s.add(key{time.Now().UTC().Format(time.DateOnly), kind, objectID, audience}, nil)
	full = s.addHit("download", kind, objectID, nil, "") || full
	if full {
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

// batch is what waits to be written.
type batch struct {
	counts   map[key]int64
	reads    map[read]bool
	dims     map[dimKey]int64
	pageDims map[pageDimKey]int64
	visits   []visit
	hits     []coreplugin.AnalyticsHit
}

func (b batch) empty() bool {
	return len(b.counts) == 0 && len(b.reads) == 0 && len(b.dims) == 0 && len(b.pageDims) == 0 && len(b.visits) == 0 && len(b.hits) == 0
}

// keepView keeps everything of a page shown and reports whether so many
// wait that they should be written now. Each part is kept first: an "or"
// of the calls would leave out the later parts once an earlier one is full.
func (s *site) keepView(k key, who *read, dims []dimKey, pageDims []pageDimKey, v *visit) bool {
	full := s.add(k, who, dims...)
	full = s.addDetail(pageDims, v) || full
	full = s.addHit("view", k.kind, k.objectID, who, "") || full
	return full
}

// addHit keeps a hit for the analytics of SDK plugins, if a plugin receives
// them, and reports whether so many wait that they should be written now.
// The person only where the statistics may name the reader (who), never a
// guest; the time to the minute.
func (s *site) addHit(kind, objectKind string, objectID int64, who *read, query string) bool {
	if !s.host.Analytics.Wanted() {
		return false
	}
	h := coreplugin.AnalyticsHit{At: time.Now().UTC().Truncate(time.Minute), Kind: kind, ObjectKind: objectKind, ObjectID: objectID, Query: query}
	if who != nil {
		h.UserID, h.ConsentKind, h.ConsentVersion = who.userID, consent.Kind(purposeReaders), s.readersVersion()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hits = append(s.hits, h)
	return s.full()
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
	return s.full()
}

// addDetail keeps the properties of a page shown and the visit, and
// reports whether so many wait that they should be written now.
func (s *site) addDetail(pageDims []pageDimKey, v *visit) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range pageDims {
		s.pageDims[d]++
	}
	if v != nil {
		s.visits = append(s.visits, *v)
	}
	return s.full()
}

// full reports whether the limit of waiting counts is reached (s.mu held).
func (s *site) full() bool {
	return int64(len(s.counts)+len(s.reads)+len(s.dims)+len(s.pageDims)+len(s.visits)+len(s.hits)) >= s.host.Limit(id+".pending")
}

// take hands over what waits.
func (s *site) take() batch {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := batch{s.counts, s.reads, s.dims, s.pageDims, s.visits, s.hits}
	s.counts, s.reads, s.dims, s.pageDims, s.visits, s.hits = map[key]int64{}, map[read]bool{}, map[dimKey]int64{}, map[pageDimKey]int64{}, nil, nil
	return b
}

// flush writes what waits in one transaction; if that fails, it waits
// again for the next try (nothing counted is lost).
func (s *site) flush(ctx context.Context) error {
	s.flushing.Lock()
	defer s.flushing.Unlock()
	b := s.take()
	if b.empty() {
		return nil
	}
	err := s.write(ctx, b)
	if err != nil {
		s.mu.Lock()
		for k, n := range b.counts {
			s.counts[k] += n
		}
		for r := range b.reads {
			s.reads[r] = true
		}
		for d, n := range b.dims {
			s.dims[d] += n
		}
		for d, n := range b.pageDims {
			s.pageDims[d] += n
		}
		s.visits = append(b.visits, s.visits...)
		s.hits = append(b.hits, s.hits...)
		s.mu.Unlock()
	}
	return err
}

func (s *site) write(ctx context.Context, b batch) error {
	tx, err := s.host.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := writeTx(ctx, tx, b); err != nil {
		return err
	}
	// the hits for the analytics of SDK plugins: kept with the counts
	if err := s.host.Analytics.RecordTx(ctx, tx, b.hits); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func writeTx(ctx context.Context, tx pgx.Tx, b batch) error {
	if len(b.dims) > 0 {
		var days, names, values []string
		var ns []int64
		for d, n := range b.dims {
			days, names, values, ns = append(days, d.day), append(names, d.dim), append(values, d.value), append(ns, n)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_stats_dims (day, dim, value, count)
			SELECT d::date, k, v, n FROM unnest($1::text[], $2::text[], $3::text[], $4::bigint[]) AS x(d, k, v, n)
			ON CONFLICT (day, dim, value) DO UPDATE SET count = plugin_stats_dims.count + EXCLUDED.count`,
			days, names, values, ns); err != nil {
			return err
		}
	}
	if len(b.counts) > 0 {
		var days, kinds, audiences []string
		var ids, ns []int64
		for k, n := range b.counts {
			days, kinds, ids, audiences, ns = append(days, k.day), append(kinds, k.kind), append(ids, k.objectID), append(audiences, k.audience), append(ns, n)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_stats_daily (day, object_kind, object_id, audience, count)
			SELECT d::date, k, i, a, n FROM unnest($1::text[], $2::text[], $3::bigint[], $4::text[], $5::bigint[]) AS x(d, k, i, a, n)
			ON CONFLICT (day, object_kind, object_id, audience) DO UPDATE SET count = plugin_stats_daily.count + EXCLUDED.count`,
			days, kinds, ids, audiences, ns); err != nil {
			return err
		}
	}
	if len(b.reads) > 0 {
		var days []string
		var elements, users []int64
		for r := range b.reads {
			days, elements, users = append(days, r.day), append(elements, r.elementID), append(users, r.userID)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_stats_readers (day, element_id, user_id)
			SELECT d::date, e, u FROM unnest($1::text[], $2::bigint[], $3::bigint[]) AS x(d, e, u) ON CONFLICT DO NOTHING`,
			days, elements, users); err != nil {
			return err
		}
	}
	if len(b.pageDims) > 0 {
		var days, kinds, names, values []string
		var ids, ns []int64
		for d, n := range b.pageDims {
			days, kinds, ids, names, values, ns = append(days, d.day), append(kinds, d.kind), append(ids, d.objectID), append(names, d.dim), append(values, d.value), append(ns, n)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_stats_page_dims (day, object_kind, object_id, dim, value, count)
			SELECT d::date, k, i, m, v, n FROM unnest($1::text[], $2::text[], $3::bigint[], $4::text[], $5::text[], $6::bigint[]) AS x(d, k, i, m, v, n)
			ON CONFLICT (day, object_kind, object_id, dim, value) DO UPDATE SET count = plugin_stats_page_dims.count + EXCLUDED.count`,
			days, kinds, ids, names, values, ns); err != nil {
			return err
		}
	}
	if len(b.visits) > 0 {
		var ats []time.Time
		var kinds, audiences []string
		var instances, ids []int64
		var all [][]byte
		for _, v := range b.visits {
			raw, err := json.Marshal(v.props)
			if err != nil {
				return err
			}
			ats, instances, kinds, ids, audiences, all = append(ats, v.at), append(instances, v.instance), append(kinds, v.kind), append(ids, v.objectID), append(audiences, v.audience), append(all, raw)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_stats_visits (at, instance_id, object_kind, object_id, audience, props)
			SELECT a, s, k, i, u, p::jsonb FROM unnest($1::timestamptz[], $2::bigint[], $3::text[], $4::bigint[], $5::text[], $6::text[]) AS x(a, s, k, i, u, p)`,
			ats, instances, kinds, ids, audiences, bytesToStrings(all)); err != nil {
			return err
		}
	}
	return nil
}

func bytesToStrings(list [][]byte) []string {
	out := make([]string, len(list))
	for i, b := range list {
		out[i] = string(b)
	}
	return out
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
	if err := s.cleanupDetail(ctx); err != nil {
		return err
	}
	// releases of pages that no longer exist
	// acl: internal – cleanup of the plugin's own table
	if _, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_stats_public p WHERE NOT EXISTS (SELECT 1 FROM elements e WHERE e.id = p.element_id)`); err != nil {
		return err
	}
	version := s.readersVersion()
	_, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_stats_readers r WHERE NOT EXISTS (
			SELECT 1 FROM consents c WHERE c.user_id = r.user_id AND c.kind = $1 AND c.version = $2 AND c.granted)`,
		consent.Kind(purposeReaders), version)
	return err
}

// readersVersion is the version of the consent to named readers in force.
func (s *site) readersVersion() int {
	for _, a := range consent.Active(s.host.Config.Get().Consent, nil) {
		if a.ID == purposeReaders {
			return a.Version
		}
	}
	return 0
}

// close writes what is waiting when the site closes.
func (s *site) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.flush(ctx); err != nil {
		s.host.Log.Warn("statistics: writing the counts at the end failed", "err", err)
	}
}
