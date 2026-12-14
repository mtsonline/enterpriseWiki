// Package chat_teams connects the wiki to Microsoft Teams as a bot of the
// Bot Framework.
//
// The administration registers a bot (an app registration of Microsoft
// Entra, single tenant, with the messaging endpoint of the wiki) and enters
// its app id, client secret and tenant here. Then:
//
//   - A person links the Teams account: the wiki gives a short-lived code,
//     the person sends `link CODE` to the bot in the personal chat. The
//     token of the Bot Connector proves the Teams account, the code proves
//     the wiki account; the personal chat gets the notifications.
//   - Notifications of the wiki go to that chat too (a channel of the
//     notification service), through an outbox written in the transaction
//     of the notification and delivered with retries.
//   - `search WORDS` answers with pages, with the rights of the linked
//     person, only in the personal chat.
//   - The menu on names offers a call in Teams (a deep link of Teams with
//     the address of the person, only when the viewer may see it).
//
// Every activity is checked before anything else (see auth.go): the JWT of
// the Bot Connector with keys endorsed for Teams, issuer, audience and
// service URL, the tenant, the service URL against the allowed ones, and
// each activity id is taken only once.
package chat_teams

import (
	"embed"
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

//go:embed migrations/*.sql
var migrations embed.FS

const (
	id          = "chat.teams"
	codeTTL     = 10 * time.Minute
	seenTTL     = 24 * time.Hour
	outboxBatch = 50
	// defaultServiceURL is where the Bot Connector of Teams runs.
	defaultServiceURL = "https://smba.trafficmanager.net/"
)

var reGUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Plugin is the bot for Microsoft Teams.
type Plugin struct {
	host *coreplugin.Host

	mu   sync.Mutex
	conn *connection
	sig  string
}

// connection is what the current settings make: the keys to check
// incoming tokens and the bot's own tokens.
type connection struct {
	appID, tenant string
	services      []string // allowed service URLs (prefixes)
	keys          *keyring
	tokens        *tokens
	http          *http.Client
}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Setup registers the routes, the notification channel and the outbox.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("accounts", "plugin_chat_teams_codes.user_id:own", "plugin_chat_teams_links.user_id:own")
	p.host = host
	host.Notify.RegisterChannel(p)
	p.routes()
	host.RegisterWorker("outbox", 10*time.Second, p.deliver)
	return nil
}

// connection returns the connection for the current settings (nil: not
// set up). app_password is a secret setting. openid_metadata and token_url
// replace the addresses of Microsoft only for a test system; they must be
// https unless insecure_http is set.
func (p *Plugin) connection() (*connection, error) {
	m := p.host.Settings()
	str := func(k string) string { v, _ := m[k].(string); return strings.TrimSpace(v) }
	appID, secret, tenant := str("app_id"), str("app_password"), str("tenant_id")
	if appID == "" || secret == "" || tenant == "" {
		return nil, nil
	}
	if !reGUID.MatchString(appID) || !reGUID.MatchString(tenant) {
		return nil, apperr.BadRequest("Microsoft Teams: the app id and the tenant id are GUIDs")
	}
	insecure, _ := m["insecure_http"].(bool)
	metadata, tokenURL := str("openid_metadata"), str("token_url")
	if metadata == "" {
		metadata = botMetadata
	}
	if tokenURL == "" {
		tokenURL = "https://login.microsoftonline.com/" + tenant + "/oauth2/v2.0/token"
	}
	services := []string{defaultServiceURL}
	if s := str("service_urls"); s != "" {
		services = strings.Fields(s)
	}
	for _, u := range append([]string{metadata, tokenURL}, services...) {
		low := strings.ToLower(u)
		if !strings.HasPrefix(low, "https://") && !(insecure && strings.HasPrefix(low, "http://")) {
			return nil, apperr.BadRequest("Microsoft Teams: the address %s must start with https://", u)
		}
	}
	sig := strings.Join(append([]string{appID, secret, tenant, metadata, tokenURL}, services...), "\x00")
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn != nil && p.sig == sig {
		return p.conn, nil
	}
	hc := &http.Client{Timeout: 20 * time.Second, Transport: p.host.TrustTransport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	p.conn = &connection{appID: appID, tenant: strings.ToLower(tenant), services: services, http: hc,
		keys:   &keyring{metadata: metadata, insecure: insecure, http: hc},
		tokens: &tokens{endpoint: tokenURL, appID: appID, secret: secret, http: hc}}
	p.sig = sig
	return p.conn, nil
}

func (p *Plugin) connected() (*connection, error) {
	c, err := p.connection()
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, apperr.Conflict("Microsoft Teams is not set up: enter the app id, the client secret and the tenant of the bot")
	}
	return c, nil
}

// serviceAllowed reports whether a service URL of an activity is one the
// bot may send its token to.
func (c *connection) serviceAllowed(u string) bool {
	if strings.ContainsAny(u, " \t\r\n?#@\\") || len(u) > 300 {
		return false
	}
	for _, s := range c.services {
		if strings.HasPrefix(strings.ToLower(u), strings.ToLower(s)) {
			return true
		}
	}
	return false
}
