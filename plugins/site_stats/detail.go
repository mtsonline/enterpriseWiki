package site_stats

// The properties of a page shown (decisions of the project owner,
// 13.12.2026): each counted per page and day (plugin_stats_page_dims), so
// that pages can be compared by any property, and, where the statistics
// keep single visits, one row per visit with all properties together
// (plugin_stats_visits), so that any properties can be combined. Never a
// name, an address or an identifier. What a page reads from the device
// (screen, window, pixel density, colour scheme, touch, motion, time zone)
// is kept only after the consent site.stats.device, or where the
// administration switched it on without asking (device_props "always",
// with a note on the law in the editor).

import (
	"context"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/consent"
	"github.com/mtsonline/enterprisewiki/internal/useragent"
)

// purposeDevice is the voluntary consent to reading properties of the
// device.
const purposeDevice = id + ".device"

// What is read from the device, as the statistics allow it.
const (
	deviceOff     = "off"
	deviceConsent = "consent"
	deviceAlways  = "always"
)

// The properties of a page shown besides those counted for the whole site.
const (
	dimBrowser        = "browser"         // family
	dimBrowserVersion = "browser_version" // family and major version
	dimOS             = "os"
	dimScreen         = "screen"   // width x height in CSS pixels
	dimViewport       = "viewport" // the window, rounded to 50 pixels
	dimDPR            = "dpr"      // device pixels per CSS pixel, one decimal
	dimScheme         = "scheme"   // light or dark
	dimTouch          = "touch"    // yes or no
	dimMotion         = "motion"   // reduce or full
	dimTimeZone       = "tz"
)

// Dims are the properties one can ask about, in the order shown.
var Dims = []string{dimReferrer, dimCountry, dimCity, dimASN, dimDevice, dimBrowser, dimBrowserVersion, dimOS, dimLang,
	dimScreen, dimViewport, dimDPR, dimScheme, dimTouch, dimMotion, dimTimeZone}

// device is what the application reads from the device and reports
// (only sent with the consent, and kept only as the statistics allow).
type device struct {
	Screen   string  `json:"screen,omitempty"`   // "1920x1080"
	Viewport string  `json:"viewport,omitempty"` // "1280x720"
	DPR      float64 `json:"dpr,omitempty"`
	Scheme   string  `json:"scheme,omitempty"` // light, dark
	Touch    *bool   `json:"touch,omitempty"`
	Motion   string  `json:"motion,omitempty"` // reduce, full
	TZ       string  `json:"tz,omitempty"`     // IANA name
}

var (
	sizeRE = regexp.MustCompile(`^([1-9][0-9]{1,4})x([1-9][0-9]{1,4})$`)
	tzRE   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]{0,30}(?:/[A-Za-z0-9_+-]{1,30}){0,2}$`)
)

// size checks "WxH" and rounds both to step pixels; "" if invalid.
func size(v string, step int) string {
	m := sizeRE.FindStringSubmatch(v)
	if m == nil {
		return ""
	}
	w, _ := strconv.Atoi(m[1])
	h, _ := strconv.Atoi(m[2])
	if w > 20000 || h > 20000 {
		return ""
	}
	round := func(n int) int { return max(step, (n+step/2)/step*step) }
	return strconv.Itoa(round(w)) + "x" + strconv.Itoa(round(h))
}

// props collects the properties of one page shown.
type props map[string]string

func (p props) set(dim, value string) {
	if value != "" {
		p[dim] = value
	}
}

// deviceProps adds what the device reported, checked and coarsened, if
// the statistics allow it for this reader.
func (s *site) deviceProps(ctx context.Context, st settings, d device, p props) error {
	switch st.DeviceProps {
	case deviceAlways:
	case deviceConsent:
		ok, err := consent.Given(ctx, s.host.DB, s.host.Config.Get().Consent, purposeDevice)
		if err != nil || !ok {
			return err
		}
	default:
		return nil
	}
	p.set(dimScreen, size(d.Screen, 1))
	p.set(dimViewport, size(d.Viewport, 50))
	if d.DPR >= 0.5 && d.DPR <= 8 && !math.IsNaN(d.DPR) {
		p.set(dimDPR, strconv.FormatFloat(math.Round(d.DPR*10)/10, 'f', -1, 64))
	}
	if d.Scheme == "light" || d.Scheme == "dark" {
		p.set(dimScheme, d.Scheme)
	}
	if d.Touch != nil {
		p.set(dimTouch, map[bool]string{true: "yes", false: "no"}[*d.Touch])
	}
	if d.Motion == "reduce" || d.Motion == "full" {
		p.set(dimMotion, d.Motion)
	}
	if tzRE.MatchString(d.TZ) {
		if _, err := time.LoadLocation(d.TZ); err == nil {
			p.set(dimTimeZone, d.TZ)
		}
	}
	return nil
}

// browserProps adds the browser and the system, as the statistics count
// them.
func browserProps(st settings, r *http.Request, p props) {
	b := useragent.ParseBrowser(r.UserAgent())
	if st.BrowserName {
		p.set(dimBrowser, b.Name)
		if b.Version != "" {
			p.set(dimBrowserVersion, b.Name+" "+b.Version)
		}
	}
	if st.OS {
		p.set(dimOS, b.OS)
	}
}

// pageDimKey is one daily sum of a property of a page or category.
type pageDimKey struct {
	day      string
	kind     string
	objectID int64
	dim      string
	value    string
}

// visit is one page shown, kept with all its properties.
type visit struct {
	at       time.Time
	instance int64
	kind     string
	objectID int64
	audience string
	props    props
}

// roundTime rounds a time down to whole hours (1, 6 or 24), in UTC.
func roundTime(t time.Time, hours int) time.Time {
	t = t.UTC()
	h := t.Hour() - t.Hour()%max(hours, 1)
	return time.Date(t.Year(), t.Month(), t.Day(), h, 0, 0, 0, time.UTC)
}

// cleanValue keeps a value within the length the tables allow.
func cleanValue(v string) string {
	v = strings.TrimSpace(v)
	if r := []rune(v); len(r) > 253 {
		v = string(r[:253])
	}
	return v
}

// monthDays is how long the properties per page are kept per day; older
// days are added up per month (the first of the month).
const monthDays = 400

// cleanupDetail deletes single visits after the days their statistics
// keep them (at most site.stats.visits_days; visits of deleted statistics
// after that limit), adds up the properties per page older than monthDays
// per month, and deletes the sums older than site.stats.keep_days.
func (s *site) cleanupDetail(ctx context.Context) error {
	m, err := s.scope.instances(ctx)
	if err != nil {
		return err
	}
	limit := int(s.host.Limit(id + ".visits_days"))
	ids := make([]int64, 0, len(m))
	keep := make([]int32, 0, len(m))
	for _, in := range m {
		ids, keep = append(ids, in.id), append(keep, int32(min(in.settings.VisitDays, limit))) // #nosec G115 -- at most maxVisitDays
	}
	if _, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_stats_visits v USING unnest($1::bigint[], $2::int[]) AS x(id, days)
		WHERE v.instance_id = x.id AND v.at < now() - make_interval(days => x.days)`, ids, keep); err != nil {
		return err
	}
	if _, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_stats_visits WHERE instance_id <> ALL($1) AND at < now() - make_interval(days => $2)`,
		ids, limit); err != nil {
		return err
	}
	tx, err := s.host.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// the days older than monthDays become sums of their month, in one
	// transaction (nothing counted twice or lost)
	if _, err := tx.Exec(ctx, `WITH old AS (
			DELETE FROM plugin_stats_page_dims WHERE day < current_date - $1::int AND extract(day FROM day) <> 1 RETURNING *)
		INSERT INTO plugin_stats_page_dims (day, object_kind, object_id, dim, value, count)
		SELECT date_trunc('month', day)::date, object_kind, object_id, dim, value, sum(count) FROM old
		GROUP BY 1, 2, 3, 4, 5
		ON CONFLICT (day, object_kind, object_id, dim, value) DO UPDATE SET count = plugin_stats_page_dims.count + EXCLUDED.count`, monthDays); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM plugin_stats_page_dims WHERE day < current_date - $1::int`, s.host.Limit(id+".keep_days")); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
