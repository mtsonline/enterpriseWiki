// Package uni_campusonline shows data of the campus management system
// CAMPUSonline in the wiki, through its Public REST API (documented with
// OpenAPI by every university under …/co/public/app/).
//
// The administration enters the address of the Course API, the token
// address and a client (OAuth 2.0 client credentials with the scope
// co-course.read). The element type "Courses" lists the courses of
// organisations in a semester; a click shows the description and the
// lecturers. Rules:
//
//   - The wiki asks CAMPUSonline only with the filters of an element, and
//     gives details only of courses in the list of that element, so it is
//     never an open door to CAMPUSonline.
//   - Of a lecturer only title and name are read (no other personal data).
//   - Texts of CAMPUSonline are sanitized like every foreign HTML.
//   - Answers are kept for a short time (limit uni.campusonline.cache_seconds),
//     lists are limited (uni.campusonline.max_courses), requests have a
//     timeout (uni.campusonline.timeout_s); redirects are not followed.
package uni_campusonline

import (
	"embed"
	"io/fs"
	"net/http"
	"net/url"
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

const id = "uni.campusonline"

// Plugin is the connection to CAMPUSonline.
type Plugin struct {
	host *coreplugin.Host

	mu   sync.Mutex
	conn *client
	sig  string
}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Setup registers the element type and the API.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	p.host = host
	host.RegisterElementType(Type{p: p})
	p.routes(host)
	return nil
}

// connection returns the client for the current settings (nil: not set
// up). client_secret is a secret setting. The addresses must be https
// unless insecure_http is set (test systems only).
func (p *Plugin) connection(host *coreplugin.Host) (*client, error) {
	m := host.Settings()
	str := func(k string) string { v, _ := m[k].(string); return strings.TrimSpace(v) }
	courseAPI, tokenURL, clientID, secret := strings.TrimRight(str("course_api"), "/"), str("token_url"), str("client_id"), str("client_secret")
	if courseAPI == "" || tokenURL == "" || clientID == "" || secret == "" {
		return nil, nil
	}
	insecure, _ := m["insecure_http"].(bool)
	for _, u := range []string{courseAPI, tokenURL} {
		parsed, err := url.Parse(u)
		if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
			!(parsed.Scheme == "https" || (insecure && parsed.Scheme == "http")) {
			return nil, apperr.BadRequest("CAMPUSonline: the address %s must be an https address without user, query or fragment", u)
		}
	}
	timeout := time.Duration(host.Limit(id+".timeout_s")) * time.Second
	sig := strings.Join([]string{courseAPI, tokenURL, clientID, secret, timeout.String()}, "\x00")
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn != nil && p.sig == sig {
		return p.conn, nil
	}
	hc := &http.Client{Timeout: timeout, Transport: host.TrustTransport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	p.conn = &client{courseAPI: courseAPI, tokens: &tokens{endpoint: tokenURL, clientID: clientID, secret: secret, http: hc}, http: hc,
		cache: newCache(512)}
	p.sig = sig
	return p.conn, nil
}

// connected is connection, with an error when nothing is set up.
func (p *Plugin) connected(host *coreplugin.Host) (*client, error) {
	c, err := p.connection(host)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, apperr.Conflict("CAMPUSonline is not set up: enter the address of the Course API, the token address and the client")
	}
	return c, nil
}
