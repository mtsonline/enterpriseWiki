// Package chat_nextcloud connects the wiki to Nextcloud Talk as a bot.
//
// The administration installs the bot in Nextcloud (`occ talk:bot:install`
// with a secret and the address of the wiki's webhook) and enters the
// address of Nextcloud and the same secret in the wiki. Then:
//
//   - A person links the Talk account: the wiki gives a short-lived code,
//     the person sends `/wiki link CODE` to the bot in a conversation of
//     Talk. The signed webhook proves the Talk account, the code proves the
//     wiki account; the conversation gets the notifications from then on.
//   - Notifications of the wiki go to that conversation too (a channel of
//     the notification service), for the kinds the person switched on, by
//     default only title and link. They are written to an outbox in the
//     transaction of the notification and delivered with retries.
//   - `/wiki search WORDS` answers with pages, with the rights of the linked
//     person and only in the linked conversation (others in a group
//     conversation could read the answer).
//
// Every webhook is checked before anything else: the address of the
// sending Nextcloud, the HMAC-SHA256 signature over random value and body,
// and the random value is taken only once.
package chat_nextcloud

import (
	"embed"
	"io/fs"
	"net/http"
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
	id = "chat.nextcloud"
	// codeTTL is how long a code to link an account is valid.
	codeTTL = 10 * time.Minute
	// seenTTL is how long random values of webhooks are remembered.
	seenTTL = 24 * time.Hour
	// outboxBatch is how many messages one run of the outbox sends.
	outboxBatch = 50
)

// Plugin is the bot for Nextcloud Talk.
type Plugin struct {
	host *coreplugin.Host

	mu  sync.Mutex
	cl  *client
	sig string // settings the client was made with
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
	host.RegisterPersonalData("accounts", "plugin_chat_nextcloud_codes.user_id:own", "plugin_chat_nextcloud_links.user_id:own")
	p.host = host
	host.Notify.RegisterChannel(p)
	p.routes()
	host.RegisterWorker("outbox", 10*time.Second, p.deliver)
	return nil
}

// settings of the connection: the address of Nextcloud and the secret of
// the bot (a secret setting: masked in the API, sealed in the database).
func (p *Plugin) settings() (base, secret string, insecure bool) {
	m := p.host.Settings()
	str := func(k string) string { v, _ := m[k].(string); return strings.TrimSpace(v) }
	insecure, _ = m["insecure_http"].(bool)
	return strings.TrimRight(str("url"), "/"), str("bot_secret"), insecure
}

// client returns the client for the current settings (nil: not set up).
func (p *Plugin) client() (*client, error) {
	base, secret, insecure := p.settings()
	if base == "" || secret == "" {
		return nil, nil
	}
	if err := checkBase(base, insecure); err != nil {
		return nil, err
	}
	sig := base + "\x00" + secret
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cl != nil && p.sig == sig {
		return p.cl, nil
	}
	p.cl = &client{base: base, secret: []byte(secret), http: &http.Client{
		Timeout:   15 * time.Second,
		Transport: p.host.TrustTransport(),
		// a redirect would send the signed message elsewhere
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	p.sig = sig
	return p.cl, nil
}

// connected returns the client or an error that says what is missing.
func (p *Plugin) connected() (*client, error) {
	c, err := p.client()
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, apperr.Conflict("Nextcloud Talk is not set up: enter the address of Nextcloud and the secret of the bot")
	}
	return c, nil
}

// checkBase allows https addresses, and http only when the administration
// allowed it on purpose (insecure_http; messages would travel unencrypted).
func checkBase(base string, insecure bool) error {
	low := strings.ToLower(base)
	switch {
	case strings.HasPrefix(low, "https://"):
	case strings.HasPrefix(low, "http://") && insecure:
	default:
		return apperr.BadRequest("Nextcloud Talk: the address must start with https://")
	}
	if strings.ContainsAny(base, " \t\r\n?#") || strings.Count(base, "/") < 2 {
		return apperr.BadRequest("Nextcloud Talk: the address is not valid")
	}
	return nil
}
