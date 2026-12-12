// Package content_newsletter sends newsletters from the wiki.
//
// A newsletter (a list) has an audience in the wiki – people, groups and
// roles – and, if switched on, external contacts who sign up with the
// block "Sign up for the newsletter" and confirm by e-mail (double
// opt-in). Issues are written as drafts, tried with a test mail to oneself
// and sent. Rules:
//
//   - Every recipient gets a message of their own through the mail queue
//     of the wiki; a worker writes them in batches, each with its delivery
//     row in the same transaction, so a send continues after a crash and
//     never reaches anybody twice.
//   - Every message carries a one-click unsubscribe (List-Unsubscribe with
//     List-Unsubscribe-Post, RFC 8058) and a link in the text. Unsubscribing
//     keeps only a hash of the address, so nobody gets an issue again
//     without a new consent.
//   - Sign-up answers the same whatever the address, so nobody learns who
//     is subscribed; confirmation tokens are kept only as hashes and are
//     used with POST (link scanners do not confirm); unconfirmed sign-ups
//     are deleted after content.newsletter.pending_days.
//   - Issues are Markdown or HTML, sanitized; they contain no blocks of the
//     wiki, so no recipient learns more than the text of the issue.
package content_newsletter

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

//go:embed migrations/*.sql
var migrations embed.FS

const id = "content.newsletter"

// Permissions of the plugin (global).
const (
	permManage = id + ".manage" // newsletters, audience, contacts
	permWrite  = id + ".write"  // issues as drafts, test mails
	permSend   = id + ".send"   // send an issue to all recipients
)

// Plugin is the newsletter plugin.
type Plugin struct{}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Setup registers the API, the block and the workers of a site.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	s := &site{host: host}
	host.RegisterMacro(signupMacro{s: s})
	s.routes()
	host.RegisterWorker("send", 10*time.Second, s.sendDue)
	host.RegisterWorker("cleanup", time.Hour, s.cleanup)
	return nil
}

// site is the plugin on one site (its host).
type site struct{ host *coreplugin.Host }

// emailHash is the SHA-256 of an address (trimmed, in lower case): the key
// of opt-outs and deliveries.
func emailHash(addr string) []byte {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(addr))))
	return sum[:]
}

// unsubToken proves an unsubscribe link of list (key) for the hash h.
func unsubToken(key, h []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("unsubscribe\x00"))
	m.Write(h)
	return hex.EncodeToString(m.Sum(nil))
}

// unsubQuery is the query of the unsubscribe links of list for address.
func unsubQuery(listID int64, key []byte, addr string) string {
	h := emailHash(addr)
	return url.Values{"l": {strconv.FormatInt(listID, 10)}, "h": {hex.EncodeToString(h)}, "t": {unsubToken(key, h)}}.Encode()
}

// base is the address of the wiki (no slash at the end).
func (s *site) base() string { return strings.TrimRight(s.host.Config.Get().Server.BaseURL, "/") }

// cleanup deletes sign-ups that were never confirmed.
func (s *site) cleanup(ctx context.Context) error {
	days := s.host.Limit(id + ".pending_days")
	// acl: internal – a worker of the plugin
	_, err := s.host.DB.Exec(ctx, `DELETE FROM plugin_newsletter_contacts WHERE status='pending' AND created_at < now() - make_interval(days => $1::int)`, days)
	return err
}

// routes registers the API of the plugin.
func (s *site) routes() {
	s.routesLists()
	s.routesContacts()
	s.routesIssues()
}
