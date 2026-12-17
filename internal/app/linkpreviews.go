package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Link previews of SDK plugins (plan-sdk-linkvorschau-technik.md; the block
// in plugins/core_macros/linkpreview.go, what is stored in
// internal/content/linkpreviews.go). The wiki asks the plugin whose pattern
// matches the address, always with a call token of one person, so the
// plugin's connection acts for that person only:
//
//   - for a reader ("only for those allowed"): only with a connection of
//     each person (one of the wiki would show everyone the same), only for
//     a page the reader may see, at most linkPreviewRate times a minute,
//     kept for that person at most linkPreviewCacheMax;
//   - for the person who saves ("stored for all"): with their connection,
//     a person's or the wiki's.
//
// Only text comes back (title, description, status), cut to a length;
// pictures of the other system are never loaded (they would tell it who
// reads the page).

// Limits of link previews.
const (
	linkPreviewTimeout  = 5 * time.Second
	linkPreviewCacheMax = 5 * time.Minute
	linkPreviewRate     = 60 // asks of one person per minute
	linkPreviewEntries  = 5000
	maxPreviewTitle     = 200
	maxPreviewText      = 500
	maxPreviewStatus    = 40
)

// LinkPreviewView is what a reader sees of an address.
type LinkPreviewView struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Status      string `json:"status"`
}

// PluginPrincipal is whom a request acts for, as an SDK plugin sees it:
// id, user name and display name, never the e-mail address (that needs the
// grant emails.read and People.Resolve); a guest without a person.
func PluginPrincipal(p *identity.Principal) *pluginv1.Principal {
	if p == nil || p.UserID == 0 {
		return &pluginv1.Principal{Kind: pluginv1.Principal_KIND_GUEST}
	}
	return &pluginv1.Principal{Kind: pluginv1.Principal_KIND_PERSON, Provider: p.Provider, Language: p.Language,
		Person: &pluginv1.PersonRef{Id: p.UserID, Username: p.Username, DisplayName: p.DisplayName}}
}

// errNoPreview: there is no preview to show (no plugin, no connection,
// the plugin did not answer); the block stays a link.
var errNoPreview = errors.New("no link preview")

// LinkPreviewForReader returns the preview of an address on an element
// for the signed-in reader of ctx, with the reader's own connection; nil
// when there is none to show.
func (a *App) LinkPreviewForReader(ctx context.Context, elementID int64, raw string) (*LinkPreviewView, error) {
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	seen, err := a.Content.VisibleElements(ctx, []int64{elementID})
	if err != nil {
		return nil, err
	}
	if !seen[elementID] {
		return nil, apperr.NotFound("element")
	}
	lp, ok := a.Instance.SDK.LinkPreviewFor(raw)
	if !ok || !lp.Connection.Def.GetPerPerson() {
		return nil, nil
	}
	key := strings.Join([]string{a.Site, strconv.FormatInt(p.UserID, 10), raw}, "\x00")
	if v, ok := previewCache.get(key); ok {
		return v, nil
	}
	if !previewRate.allow(a.Site + "\x00" + strconv.FormatInt(p.UserID, 10)) {
		return nil, apperr.TooMany("too many link previews; try again in a minute")
	}
	v, ttl, err := a.fetchLinkPreview(ctx, p, lp, raw)
	if errors.Is(err, errNoPreview) {
		previewCache.put(key, nil, 30*time.Second) // not asked again at once
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	previewCache.put(key, v, ttl)
	return v, nil
}

// storedLinkPreview fetches the preview of an address with the connection
// of the person who saves (content.LinkPreviewer).
func (a *App) storedLinkPreview(ctx context.Context, raw string) (*content.StoredLinkPreview, error) {
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return nil, errNoPreview
	}
	lp, ok := a.Instance.SDK.LinkPreviewFor(raw)
	if !ok {
		return nil, errNoPreview
	}
	v, _, err := a.fetchLinkPreview(ctx, p, lp, raw)
	if err != nil {
		return nil, err
	}
	return &content.StoredLinkPreview{URL: raw, Plugin: lp.Plugin, Title: v.Title, Description: v.Description, Status: v.Status}, nil
}

// fetchLinkPreview asks the plugin for the preview of an address for the
// person p, if p (or the wiki, for a connection of the wiki) is connected;
// it returns how long the answer may be kept.
func (a *App) fetchLinkPreview(ctx context.Context, p *identity.Principal, lp sdkplugins.LinkPreview, raw string) (*LinkPreviewView, time.Duration, error) {
	connected, err := a.linkConnected(ctx, lp, p.UserID)
	if err != nil {
		return nil, 0, err
	}
	if !connected {
		return nil, 0, errNoPreview
	}
	tctx, cancel := context.WithTimeout(ctx, linkPreviewTimeout)
	defer cancel()
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: p.Language, Identity: p}
	res, err := a.Instance.SDK.Preview(tctx, lp.Plugin, &pluginv1.PreviewRequest{Url: raw}, call)
	if err != nil {
		a.Log.Info("SDK plugin: no link preview", "plugin", lp.Plugin, "preview", lp.Name, "err", err)
		return nil, 0, errNoPreview
	}
	v := &LinkPreviewView{Title: previewText(localized(res.GetTitle().GetText(), p.Language), maxPreviewTitle),
		Description: previewText(res.GetDescription(), maxPreviewText), Status: previewText(res.GetStatus(), maxPreviewStatus)}
	if v.Title == "" && v.Description == "" && v.Status == "" {
		return nil, 0, errNoPreview
	}
	ttl := linkPreviewCacheMax
	if s := time.Duration(res.GetMaxAgeSeconds()) * time.Second; s > 0 && s < ttl {
		ttl = s
	}
	return v, ttl, nil
}

// linkConnected reports whether the connection of a link preview is
// there: the person's own, or the wiki's.
func (a *App) linkConnected(ctx context.Context, lp sdkplugins.LinkPreview, user int64) (bool, error) {
	def := lp.Connection.Def
	var status string
	var err error
	if def.GetPerPerson() {
		err = a.DB.QueryRow(ctx, `SELECT status FROM plugin_connections WHERE plugin_id = $1 AND name = $2 AND user_id = $3`, lp.Plugin, def.GetName(), user).Scan(&status)
	} else {
		err = a.Instance.Shared.QueryRow(ctx, `SELECT status FROM plugin_connections_instance WHERE plugin_id = $1 AND name = $2`, lp.Plugin, def.GetName()).Scan(&status)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return status == "connected", nil
}

// localized picks the text in lang, else English, else any.
func localized(m map[string]string, lang string) string {
	if v := m[lang]; v != "" {
		return v
	}
	if v := m["en"]; v != "" {
		return v
	}
	for _, v := range m {
		return v
	}
	return ""
}

// previewText makes a plugin's text safe to keep: valid UTF-8, without
// control characters, spaces collapsed, at most max characters.
func previewText(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max-1]) + "…"
	}
	return s
}

// newCallID names one call to a plugin (for its logs).
func newCallID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// previewCache keeps the previews of readers for a while (per node,
// bounded); nil entries mean "none" for a short time.
var previewCache = &viewCache{m: map[string]cachedView{}}

type cachedView struct {
	v     *LinkPreviewView
	until time.Time
}

type viewCache struct {
	mu sync.Mutex
	m  map[string]cachedView
}

func (c *viewCache) get(key string) (*LinkPreviewView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || time.Now().After(e.until) {
		return nil, false
	}
	return e.v, true
}

func (c *viewCache) put(key string, v *LinkPreviewView, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= linkPreviewEntries {
		now := time.Now()
		for k, e := range c.m {
			if now.After(e.until) {
				delete(c.m, k)
			}
		}
		if len(c.m) >= linkPreviewEntries {
			c.m = map[string]cachedView{}
		}
	}
	c.m[key] = cachedView{v: v, until: time.Now().Add(ttl)}
}

// previewRate counts the asks of each person in the current minute.
var previewRate = &minuteRate{limit: linkPreviewRate, n: map[string]int{}}

// minuteRate allows each key at most limit times in a minute.
type minuteRate struct {
	limit  int
	mu     sync.Mutex
	minute int64
	n      map[string]int
}

func (r *minuteRate) allow(who string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m := time.Now().Unix() / 60; m != r.minute {
		r.minute, r.n = m, map[string]int{}
	}
	if r.n[who] >= r.limit {
		return false
	}
	r.n[who]++
	return true
}
