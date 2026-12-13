// Package audit writes the immutable audit trail. Every mutation of users,
// permissions, categories, elements and settings is recorded with a before
// and after snapshot, which is also what category history and rollback use.
//
// Each entry records who (user, sign-in method, IP address, browser) did
// what (action "<area>.<verb>") to which object. Areas can be switched off
// in the settings except the security relevant ones (Always). Entries can be
// searched, exported and forwarded to other systems (forward.go).
package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Entry is one audit record.
type Entry struct {
	ID         int64           `json:"id"`
	At         time.Time       `json:"at"`
	UserID     *int64          `json:"user_id"`
	Actor      string          `json:"actor"`
	Action     string          `json:"action"`
	EntityType string          `json:"entity_type"`
	EntityID   *int64          `json:"entity_id"`
	Before     json.RawMessage `json:"before,omitempty"`
	After      json.RawMessage `json:"after,omitempty"`
	IP         string          `json:"ip,omitempty"`
	UserAgent  string          `json:"user_agent,omitempty"`
	Via        string          `json:"via,omitempty"` // session, apikey, ssh, cli, system
}

// Area returns the part of an action before the first dot ("user.update" → "user").
func Area(action string) string {
	a, _, _ := strings.Cut(action, ".")
	return a
}

// Always are areas that cannot be switched off.
var Always = []string{"auth", "site", "instance", "user", "group", "role", "permissions", "acl", "apikey", "sshkey", "settings", "plugin", "system", "license", "audit", "webhook", "mail"}

// Filter decides whether an action is logged (set by the application from
// the configuration; nil = everything).
type Filter func(action string) bool

// filters holds the filter of every open app (by its scope, see
// identity.PerScope).
var filters identity.PerScope[Filter]

// SetAppFilter installs the filter of the app with scope s on site; the
// app removes it again when it closes (RemoveAppFilter).
func SetAppFilter(s identity.Scope, site string, f Filter) { filters.Set(s, site, f) }

// RemoveAppFilter removes the filter of a closed app.
func RemoveAppFilter(s identity.Scope) { filters.Remove(s) }

// enabled reports whether an action is logged in the app of ctx.
func enabled(ctx context.Context, action string) bool {
	if slices.Contains(Always, Area(action)) {
		return true
	}
	if f, ok := filters.Get(ctx); ok && f != nil {
		return f(action)
	}
	return true
}

// request holds the client of an HTTP request.
type request struct{ ip, ua string }

type reqKey struct{}

// ClientIP returns the client's IP address stored by WithRequest ("" if none).
func ClientIP(ctx context.Context) string {
	r, _ := ctx.Value(reqKey{}).(request)
	return r.ip
}

type pluginKey struct{}

// ThroughPlugin marks what is logged with ctx as done through an SDK
// plugin on behalf of the person of ctx: the actor stays the person, and
// the entry names the plugin ("via" plugin:<id>), so that the log shows
// which plugin changed something in someone's name.
func ThroughPlugin(ctx context.Context, pluginID string) context.Context {
	return context.WithValue(ctx, pluginKey{}, pluginID)
}

// WithRequest stores the client's IP address and browser in ctx.
func WithRequest(ctx context.Context, ip, userAgent string) context.Context {
	if len(userAgent) > 300 {
		userAgent = strings.ToValidUTF8(userAgent[:300], "")
	}
	return context.WithValue(ctx, reqKey{}, request{ip, userAgent})
}

func toJSON(v any) any {
	if v == nil {
		return nil
	}
	if b, ok := v.(json.RawMessage); ok {
		if len(b) == 0 {
			return nil
		}
		return []byte(b)
	}
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return nil
	}
	return b
}

// Limits of the audit log of an app (expert settings).
type Limits struct {
	// Value returns the longest before/after value of an entry in bytes
	// (guest: the event has no signed-in user, e.g. a failed sign-in):
	// core.audit.value_guest_bytes and core.audit.value_bytes.
	Value func(guest bool) int
	// SearchDays is the period of the text search in the snapshots when
	// no start is given: core.audit.search_days.
	SearchDays func() int
}

var appLimits identity.PerScope[Limits]

// SetAppLimits installs the limits of the app with scope s on site; the app
// removes them when it closes (RemoveAppLimits).
func SetAppLimits(s identity.Scope, site string, l Limits) { appLimits.Set(s, site, l) }

// RemoveAppLimits removes the limits of a closed app.
func RemoveAppLimits(s identity.Scope) { appLimits.Remove(s) }

// valueLimit: see Limits.Value (1 kB for guests and 64 kB without settings).
func valueLimit(ctx context.Context, guest bool) int {
	if l, ok := appLimits.Get(ctx); ok && l.Value != nil {
		return l.Value(guest)
	}
	if guest {
		return 1 << 10
	}
	return 64 << 10
}

// searchDays: see Limits.SearchDays (90 without settings).
func searchDays(ctx context.Context) int {
	if l, ok := appLimits.Get(ctx); ok && l.SearchDays != nil {
		return l.SearchDays()
	}
	return 90
}

// bound keeps a value of an entry within max bytes (S-03): a larger one
// keeps its structure with each text shortened to a quarter of max (its
// original length is noted); what is still too large is only noted. The log
// must not grow without bound from input of the outside.
func bound(v any, max int) any {
	b, ok := v.([]byte)
	if !ok || len(b) <= max || max <= 0 {
		return v
	}
	var x any
	if json.Unmarshal(b, &x) == nil {
		if c, err := json.Marshal(shorten(x, max/4)); err == nil && len(c) <= max {
			return c
		}
	}
	out, _ := json.Marshal(map[string]any{"truncated": true, "bytes": len(b)})
	return out
}

func shorten(v any, max int) any {
	switch x := v.(type) {
	case string:
		if len(x) > max {
			return clip(x, max) + fmt.Sprintf("… (+%d bytes)", len(x)-max)
		}
	case map[string]any:
		for k, e := range x {
			x[k] = shorten(e, max)
		}
	case []any:
		for i, e := range x {
			x[i] = shorten(e, max)
		}
	}
	return v
}

// Log appends an audit record using q (pass the transaction so the record is
// committed atomically with the change).
func Log(ctx context.Context, q db.Querier, action, entityType string, entityID int64, before, after any) error {
	if !enabled(ctx, action) {
		return nil
	}
	p := identity.From(ctx)
	var uid *int64
	if p.ID() > 0 {
		id := p.ID()
		uid = &id
	}
	var eid *int64
	if entityID != 0 {
		eid = &entityID
	}
	req, _ := ctx.Value(reqKey{}).(request)
	via := "system"
	switch plugin, _ := ctx.Value(pluginKey{}).(string); {
	case plugin != "":
		via = "plugin:" + plugin
	case p != nil && p.Via != "":
		via = p.Via
	case p == nil && req.ip != "":
		via = "guest"
	}
	_, err := q.Exec(ctx, `INSERT INTO audit_log(user_id, actor, action, entity_type, entity_id, before, after, ip, user_agent, via)
		VALUES ($1,$2,$3,$4,$5,$6,$7,NULLIF($8,''),NULLIF($9,''),$10)`, uid, p.Handle(), action, entityType, eid,
		bound(toJSON(before), valueLimit(ctx, p == nil)), bound(toJSON(after), valueLimit(ctx, p == nil)), req.ip, clip(req.ua, 512), via)
	return err
}

// Search filters audit entries.
type Search struct {
	EntityType string    `json:"entity_type"`
	EntityID   int64     `json:"entity_id"`
	Area       string    `json:"area"`   // e.g. "user"
	Action     string    `json:"action"` // exact action or prefix with "*"
	Actor      string    `json:"actor"`  // part of the handle name@provider
	UserID     int64     `json:"user_id"`
	IP         string    `json:"ip"`
	Text       string    `json:"q"` // text in actor, action, object or the snapshots
	From, To   time.Time `json:"-"`
	Limit      int       `json:"limit"`
	Offset     int       `json:"offset"`
	AfterID    int64     `json:"-"` // forwarding: entries after this id, oldest first
}

const cols = `id, at, user_id, actor, action, entity_type, entity_id, before, after, COALESCE(ip, ''), COALESCE(user_agent, ''), COALESCE(via, '')`

func (s Search) where(ctx context.Context) (string, []any) {
	conds := []string{"true"}
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", fmt.Sprintf("$%d", len(args))))
	}
	if s.EntityType != "" {
		add("entity_type = ?", s.EntityType)
	}
	if s.EntityID != 0 {
		add("entity_id = ?", s.EntityID)
	}
	if s.Area != "" {
		add("split_part(action, '.', 1) = ?", s.Area)
	}
	if s.Action != "" {
		if strings.HasSuffix(s.Action, "*") {
			add("action LIKE ?", strings.TrimSuffix(s.Action, "*")+"%")
		} else {
			add("action = ?", s.Action)
		}
	}
	if s.Actor != "" {
		add("actor ILIKE ?", "%"+s.Actor+"%")
	}
	if s.UserID != 0 {
		add("user_id = ?", s.UserID)
	}
	if s.IP != "" {
		add("ip = ?", s.IP)
	}
	if !s.From.IsZero() {
		add("at >= ?", s.From)
	}
	if !s.To.IsZero() {
		add("at < ?", s.To)
	}
	if s.AfterID > 0 {
		add("id > ?", s.AfterID)
	}
	if t := strings.TrimSpace(s.Text); t != "" {
		// P-02: the snapshots are searched in a period only (without "from":
		// the last SnapshotSearchDays days); actor, action, object and
		// address always
		since := s.From
		if since.IsZero() {
			since = time.Now().AddDate(0, 0, -searchDays(ctx))
		}
		like := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(t)
		add("(actor ILIKE ? OR action ILIKE $X OR entity_type ILIKE $X OR COALESCE(ip,'') ILIKE $X OR (at >= $Y AND (before::text ILIKE $X OR after::text ILIKE $X)))", "%"+like+"%")
		n := fmt.Sprintf("$%d", len(args))
		args = append(args, since)
		conds[len(conds)-1] = strings.ReplaceAll(strings.ReplaceAll(conds[len(conds)-1], "$X", n), "$Y", fmt.Sprintf("$%d", len(args)))
	}
	return strings.Join(conds, " AND "), args
}

// Find returns entries (newest first; with AfterID oldest first) and the total.
func Find(ctx context.Context, q db.Querier, s Search) ([]Entry, int, error) {
	if s.Limit <= 0 || s.Limit > 1000 {
		s.Limit = 100
	}
	where, args := s.where(ctx)
	total := 0
	if s.AfterID == 0 {
		if err := q.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE `+where, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	order := "at DESC, id DESC"
	if s.AfterID > 0 {
		order = "id"
	}
	args = append(args, s.Limit, s.Offset)
	rows, err := q.Query(ctx, fmt.Sprintf(`SELECT `+cols+` FROM audit_log WHERE %s ORDER BY %s LIMIT $%d OFFSET $%d`, where, order, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.At, &e.UserID, &e.Actor, &e.Action, &e.EntityType, &e.EntityID, &e.Before, &e.After, &e.IP, &e.UserAgent, &e.Via); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// Query lists audit entries of an object, newest first.
func Query(ctx context.Context, q db.Querier, entityType string, entityID int64, limit, offset int) ([]Entry, error) {
	out, _, err := Find(ctx, q, Search{EntityType: entityType, EntityID: entityID, Limit: limit, Offset: offset})
	return out, err
}

// Areas returns the areas that occur in the log (for filters and settings).
func Areas(ctx context.Context, q db.Querier) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT split_part(action, '.', 1) FROM audit_log ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	for _, a := range append(slices.Clone(Always), "category", "element", "comment", "workflow", "event", "menu", "block", "shell", "search", "access") {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	slices.Sort(out)
	return out, rows.Err()
}

// clip shortens a text to at most n bytes (whole runes).
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s[:n])
	return string(r[:len(r)-1])
}
