package sdkplugins

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Connections of SDK plugins to other services (manifest: connections;
// plan-sdk-verbindungen-technik.md): the wiki signs in at the service
// (OAuth 2.0 with PKCE) or keeps a key, keeps the credentials sealed and
// adds them to the plugin's requests in its outgoing proxy, only for the
// hosts of the connection. The plugin never sees them.

// connectionsMax is the most connections a plugin declares.
const connectionsMax = 10

// headerNameRe is a header a key may be sent in (a token of RFC 9110).
var headerNameRe = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+.^_|~-]{1,64}$`)

// scopeRe is one OAuth 2.0 scope (RFC 6749, 3.3).
var scopeRe = regexp.MustCompile(`^[\x21\x23-\x5B\x5D-\x7E]{1,200}$`)

// forbiddenHeaders are headers a credential may never be sent in: they
// carry the request itself, the wiki's own instructions or a session.
var forbiddenHeaders = []string{"host", "cookie", "content-length", "transfer-encoding", "connection", "te", "upgrade", "trailer"}

// checkConnections: names like keys of personal data, each once, a label
// in English, a kind; OAuth 2.0 with https addresses whose hosts belong to
// the connection; keys without them; hosts the manifest also asks for as
// net targets; a header that is safe to fill; a connection of a person
// described as personal data of the same name.
func checkConnections(mf *pluginv1.Manifest) error {
	defs := mf.GetConnections()
	if len(defs) > connectionsMax {
		return fmt.Errorf("connections: at most %d", connectionsMax)
	}
	targets := map[string]bool{}
	for _, g := range mf.GetGrants() {
		if t, ok := strings.CutPrefix(g.GetKey(), "net:"); ok {
			targets[strings.ToLower(t)] = true
		}
	}
	seen := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		if !personalNameRe.MatchString(name) {
			return fmt.Errorf("connection %q: a name of lower-case letters, digits, - and _ (at most 40)", name)
		}
		if seen[name] {
			return fmt.Errorf("connection %s is listed twice", name)
		}
		seen[name] = true
		if d.GetLabel().GetText()["en"] == "" {
			return fmt.Errorf("connection %s: a label in English is required", name)
		}
		if len(d.GetHosts()) == 0 || len(d.GetHosts()) > 10 {
			return fmt.Errorf("connection %s: between 1 and 10 hosts the credentials may go to", name)
		}
		for _, h := range d.GetHosts() {
			t, err := hostTarget(h)
			if err != nil {
				return fmt.Errorf("connection %s: host %q: %w", name, h, err)
			}
			if !targets[t] && !targets[t+":443"] {
				return fmt.Errorf("connection %s: host %s is not a net target of the manifest (net:%s)", name, h, h)
			}
		}
		if err := checkApplyAs(d.GetApplyAs()); err != nil {
			return fmt.Errorf("connection %s: apply_as: %w", name, err)
		}
		switch d.GetKind() {
		case pluginv1.ConnectionDef_KIND_OAUTH2:
			if d.GetAuthorizeUrl() == "" || d.GetTokenUrl() == "" {
				return fmt.Errorf("connection %s: OAuth 2.0 needs authorize_url and token_url", name)
			}
			if (d.GetAccountUrl() == "") != (d.GetAccountField() == "") {
				return fmt.Errorf("connection %s: account_url and account_field go together", name)
			}
			if d.GetAccountUrl() != "" && !d.GetPerPerson() {
				return fmt.Errorf("connection %s: account_url only for a connection per person (it names the person's account)", name)
			}
			if f := d.GetAccountField(); f != "" && !accountFieldRe.MatchString(f) {
				return fmt.Errorf("connection %s: account_field must be a JSON pointer like /sub", name)
			}
			for field, u := range map[string]string{"authorize_url": d.GetAuthorizeUrl(), "token_url": d.GetTokenUrl(), "revoke_url": d.GetRevokeUrl(), "account_url": d.GetAccountUrl()} {
				if u == "" {
					continue
				}
				if err := checkServiceURL(u, d.GetHosts()); err != nil {
					return fmt.Errorf("connection %s: %s: %w", name, field, err)
				}
			}
			if len(d.GetScopes()) > 50 {
				return fmt.Errorf("connection %s: at most 50 scopes", name)
			}
			for _, s := range d.GetScopes() {
				if !scopeRe.MatchString(s) {
					return fmt.Errorf("connection %s: scope %q is not a valid scope", name, s)
				}
			}
		case pluginv1.ConnectionDef_KIND_API_KEY:
			if d.GetAuthorizeUrl() != "" || d.GetTokenUrl() != "" || d.GetRevokeUrl() != "" || len(d.GetScopes()) > 0 || d.GetAccountUrl() != "" || d.GetAccountField() != "" {
				return fmt.Errorf("connection %s: a key has no addresses and no scopes", name)
			}
		default:
			return fmt.Errorf("connection %s: kind is KIND_OAUTH2 or KIND_API_KEY", name)
		}
		if d.GetPerPerson() && !slices.ContainsFunc(mf.GetPersonalData(), func(p *pluginv1.PersonalDataDef) bool { return p.GetName() == name }) {
			return fmt.Errorf("connection %s: a connection of each person is personal data; describe it as personal_data of the same name", name)
		}
	}
	return nil
}

// hostTarget is a host of a connection as a net target: host or
// host:port, lower case, no scheme or path.
func hostTarget(h string) (string, error) {
	host, port, err := splitTargetName(h)
	if err != nil {
		return "", err
	}
	if port == "443" {
		return host, nil
	}
	return host + ":" + port, nil
}

// splitTargetName splits host[:port] (default 443) and checks both.
func splitTargetName(s string) (string, string, error) {
	if strings.ContainsAny(s, "/@ \t\r\n?#{}") || s == "" {
		return "", "", errors.New("a host name, with a port if it is not 443")
	}
	u, err := url.Parse("https://" + s)
	if err != nil || u.Hostname() == "" {
		return "", "", errors.New("a host name, with a port if it is not 443")
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), port, nil
}

// checkServiceURL: an https address (no user, no fragment) whose host is
// one of the connection: the wiki sends the client and the credentials to
// the token and revoke addresses, and the person signs in at the
// authorize address of the same service. Plain http only to this computer
// (a service next to the wiki; used only where the administrator allowed
// internal addresses for the plugin).
func checkServiceURL(raw string, hosts []string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && !(u.Scheme == "http" && Loopback(u.Hostname()))) || u.Host == "" || u.User != nil || u.Fragment != "" || strings.Contains(raw, "{") {
		return errors.New("an https address (http only to this computer; no user, fragment or settings references)")
	}
	t, err := hostTarget(u.Host)
	if err != nil {
		return err
	}
	for _, h := range hosts {
		if ht, err := hostTarget(h); err == nil && ht == t {
			return nil
		}
	}
	return fmt.Errorf("the host %s is not one of the hosts of the connection", u.Host)
}

// checkApplyAs: "bearer" or a header name that is safe to fill.
func checkApplyAs(v string) error {
	if v == "" || v == "bearer" {
		return nil
	}
	l := strings.ToLower(v)
	if !headerNameRe.MatchString(v) || slices.Contains(forbiddenHeaders, l) || strings.HasPrefix(l, "proxy-") || strings.HasPrefix(l, "ewiki-") {
		return fmt.Errorf("%q: bearer, or a header name other than Host, Cookie, Proxy-… and Ewiki-…", v)
	}
	return nil
}

// Loopback reports whether host names this computer.
func Loopback(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Connection is a declared connection of a usable plugin, with what the
// administrator confirmed for its network.
type Connection struct {
	Plugin string
	Def    *pluginv1.ConnectionDef
	// AllowInternal: the administrator allowed internal addresses for the
	// plugin (a service on this computer may then be reached with http).
	AllowInternal bool
}

// errNoConnection answers a connection the plugin did not declare.
var errNoConnection = errors.New("not a connection of the plugin's manifest")

// Connection finds the connection name of a usable plugin.
func (m *Manager) Connection(pluginID, name string) (Connection, error) {
	for _, c := range m.Connections(pluginID) {
		if c.Def.GetName() == name {
			return c, nil
		}
	}
	return Connection{}, errNoConnection
}

// Connections lists the connections of the usable plugins (all plugins
// for an empty pluginID), in the order of their manifests.
func (m *Manager) Connections(pluginID string) []Connection {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Connection
	for _, e := range m.entries {
		if (pluginID != "" && e.info.ID != pluginID) || e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetConnections() {
			out = append(out, Connection{Plugin: e.info.ID, Def: d, AllowInternal: e.conf.AllowInternal})
		}
	}
	return out
}

// accountFieldRe is a JSON pointer (RFC 6901) of at most 5 plain parts.
var accountFieldRe = regexp.MustCompile(`^(/[A-Za-z0-9_.-]{1,64}){1,5}$`)
