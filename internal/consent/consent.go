// Package consent keeps the voluntary consents to purposes (decision of
// the project owner, 12.12.2026): a plugin announces a purpose for which
// it needs a person's consent (Register), the administration switches it
// on with its own title and text (config.Consent.Purposes), and every
// person agrees or declines, equally easily. Nobody is ever made to agree
// (no coupling, Art. 7(4) GDPR): declining locks nothing. A plugin
// processes data for a purpose only if Given says so.
//
// Signed-in people's choices are kept in the table consents (kind
// "purpose:<id>", granted or not, per version, with an audit entry).
// Guests choose in the cookie banner; the choice stays in their browser,
// and the application tells the server the granted purposes in the header
// X-Ewiki-Consent (no cookie, no id).
package consent

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Purpose is a purpose a plugin needs consent for.
type Purpose struct {
	// ID: the plugin id and a name ("site.stats.personal").
	ID string `json:"id"`
	// Plugin that announces it: while the plugin is switched off, nobody
	// is asked (it would process nothing). Empty: always (the core).
	Plugin string `json:"plugin,omitempty"`
	// Title and Text per language: what the plugin does with the data,
	// shown until the administration writes its own.
	Title map[string]string `json:"title"`
	Text  map[string]string `json:"text"`
}

var (
	mu       sync.RWMutex
	purposes = map[string]Purpose{}
)

// Register announces a purpose (plugins, when they are registered). An
// invalid or repeated id is a programming error.
func Register(p Purpose) {
	if !config.ConsentPurposeID.MatchString(p.ID) || len(p.ID) > 80 {
		panic("consent: invalid purpose id " + p.ID)
	}
	mu.Lock()
	defer mu.Unlock()
	if _, dup := purposes[p.ID]; dup {
		panic("consent: purpose registered twice: " + p.ID)
	}
	purposes[p.ID] = p
}

// Registered returns the announced purposes, ordered by id.
func Registered() []Purpose {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Purpose, 0, len(purposes))
	for _, p := range purposes {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Known reports whether a purpose is announced.
func Known(id string) bool {
	mu.RLock()
	defer mu.RUnlock()
	_, ok := purposes[id]
	return ok
}

// Asked is a purpose as people are asked for it: announced and switched
// on, with the administration's title and text where it wrote them.
type Asked struct {
	ID      string            `json:"id"`
	Version int               `json:"version"`
	Title   map[string]string `json:"title"`
	Text    map[string]string `json:"text"`
}

// Active returns the purposes people are asked for now: switched on by
// the administration and announced by a plugin that is on (enabled; nil
// takes every plugin as on, for a plugin asking about its own purposes).
func Active(c config.Consent, enabled func(plugin string) bool) []Asked {
	var out []Asked
	for _, p := range Registered() {
		set, ok := c.Purposes[p.ID]
		if !ok || !set.Enabled || !pluginOn(p, enabled) {
			continue
		}
		a := Asked{ID: p.ID, Version: max(set.Version, 1), Title: p.Title, Text: p.Text}
		if len(set.Title) > 0 {
			a.Title = set.Title
		}
		if len(set.Text) > 0 {
			a.Text = set.Text
		}
		out = append(out, a)
	}
	return out
}

// pluginOn reports whether the plugin announcing p is switched on.
func pluginOn(p Purpose, enabled func(string) bool) bool {
	return p.Plugin == "" || enabled == nil || enabled(p.Plugin)
}

// Kind is the kind of a purpose in the table consents.
func Kind(id string) string { return "purpose:" + id }

type guestKey struct{}

// WithGuest keeps the purposes a guest's browser says were granted
// (header X-Ewiki-Consent, ids separated by commas); only for guests.
func WithGuest(ctx context.Context, header string) context.Context {
	if header == "" {
		return ctx
	}
	var ids []string
	for _, id := range strings.Split(header, ",") {
		if id = strings.TrimSpace(id); config.ConsentPurposeID.MatchString(id) && len(id) <= 80 && len(ids) < 50 {
			ids = append(ids, id)
		}
	}
	return context.WithValue(ctx, guestKey{}, ids)
}

// Given reports whether the person of ctx agreed to purpose in the version
// asked for now. No: the purpose is off or unknown, nobody chose, the
// person declined or agreed to an older version. A signed-in person's
// choice is read from the database (q), a guest's from the header; a
// guest's header never counts for a signed-in person. Only the plugin of
// the purpose asks, so it is on.
func Given(ctx context.Context, q db.Querier, c config.Consent, purpose string) (bool, error) {
	var asked *Asked
	for _, a := range Active(c, nil) {
		if a.ID == purpose {
			asked = &a
			break
		}
	}
	if asked == nil {
		return false, nil
	}
	p := identity.From(ctx)
	if p == nil || p.UserID == 0 {
		ids, _ := ctx.Value(guestKey{}).([]string)
		// a guest's choice says no version: the banner asks again when the
		// version rises (the version is part of the stored choice there)
		return slices.Contains(ids, purpose), nil
	}
	key := cacheKey{p.UserID, purpose, asked.Version}
	if v, ok := cached(key); ok {
		return v, nil
	}
	var granted bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM consents WHERE user_id = $1 AND kind = $2 AND version = $3 AND granted)`,
		p.UserID, Kind(purpose), asked.Version).Scan(&granted)
	if err == nil {
		remember(key, granted)
	}
	return granted, err
}

// The answers of Given are kept a short while: it is asked on every page
// a person opens. A change on this node clears them at once (Forget);
// other nodes of a cluster follow within cacheTTL.
const (
	cacheTTL = time.Minute
	cacheMax = 10000
)

type cacheKey struct {
	user    int64
	purpose string
	version int
}

type cacheEntry struct {
	granted bool
	until   time.Time
}

var (
	cacheMu sync.Mutex
	cache   = map[cacheKey]cacheEntry{}
)

func cached(k cacheKey) (bool, bool) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	e, ok := cache[k]
	if !ok || time.Now().After(e.until) {
		return false, false
	}
	return e.granted, true
}

func remember(k cacheKey, granted bool) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if len(cache) >= cacheMax {
		clear(cache) // bounded: start over rather than grow
	}
	cache[k] = cacheEntry{granted, time.Now().Add(cacheTTL)}
}

// Forget drops what is kept about a person's choices (after a change).
func Forget(user int64) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	for k := range cache {
		if k.user == user {
			delete(cache, k)
		}
	}
}
