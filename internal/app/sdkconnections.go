package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/netguard"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Connections of SDK plugins to other services (manifest: connections;
// plan-sdk-verbindungen-technik.md). The wiki keeps every credential,
// sealed with its place as AAD: the access and refresh tokens of a person
// (table plugin_connections of the site) or of the instance
// (plugin_connections_instance), and the OAuth 2.0 client a connection
// signs in with (plugin_connection_clients, entered by an administrator).
// A plugin learns only the state of a connection; the outgoing proxy adds
// the credential to a request (Credential), only to the connection's
// hosts, and only during a call of the person whose connection it is.

// TrustConnections is the trust list for the https certificates of the
// services plugins connect to (next to the system certificates).
const TrustConnections = "core.plugins.connections"

// Limits of connections.
const (
	connectStateTTL   = 10 * time.Minute // a sign-in at the service must end within
	connectHTTPLimit  = 64 << 10         // the largest answer of a token address
	connectKeyMax     = 4096             // the longest key a person or an administrator enters
	connectRenewEarly = 30 * time.Second // a token this close to its end is renewed first
)

// sdkConnections answers the Connections service and the proxy.
type sdkConnections struct{ in *Instance }

// connection finds a declared connection of the plugin and checks that
// the call asks for the right kind (of each person, or of the instance).
func (b sdkConnections) connection(q sdkhost.ConnectionQuery, name string, instance bool) (sdkplugins.Connection, error) {
	c, err := b.in.SDK.Connection(q.PluginID, name)
	switch {
	case err != nil:
		return c, status.Error(codes.InvalidArgument, err.Error())
	case instance && c.Def.GetPerPerson():
		return c, status.Error(codes.InvalidArgument, "the connection is one of each person, not of the instance")
	case !instance && !c.Def.GetPerPerson():
		return c, status.Error(codes.InvalidArgument, "the connection is one of the instance")
	}
	return c, nil
}

// person returns the site and account of the call; a connection of a
// person is reached only in a call of that person.
func (b sdkConnections) person(q sdkhost.ConnectionQuery) (*App, *identity.Principal, error) {
	if q.Caller == nil {
		return nil, nil, status.Error(codes.FailedPrecondition, "a connection of a person is reached only in a call of that person")
	}
	p, ok := q.Caller.Identity.(*identity.Principal)
	a := b.in.Site(q.Caller.Site)
	if !ok || p == nil || a == nil || p.UserID <= 0 {
		return nil, nil, status.Error(codes.PermissionDenied, "only a signed-in person has connections")
	}
	return a, p, nil
}

// connRow is a stored connection (of a person or of the instance).
type connRow struct {
	Account         string
	Scopes          []string
	Access, Refresh []byte
	ExpiresAt       *time.Time
	Status          string
	ConnectedAt     time.Time
}

// aad is the place a credential is sealed for: it cannot be moved to
// another plugin, connection, person or site.
func connAAD(site, plugin, name string, user int64, part string) string {
	if user == 0 {
		return fmt.Sprintf("plugin-connection:instance:%s:%s:%s", plugin, name, part)
	}
	return fmt.Sprintf("plugin-connection:%s:%s:%s:%d:%s", site, plugin, name, user, part)
}

// loadPerson reads the connection of a person on site a.
func loadPerson(ctx context.Context, a *App, plugin, name string, user int64) (*connRow, error) {
	var r connRow
	err := a.DB.QueryRow(ctx, `SELECT account, scopes, access, refresh, expires_at, status, connected_at FROM plugin_connections
		WHERE plugin_id = $1 AND name = $2 AND user_id = $3`, plugin, name, user).
		Scan(&r.Account, &r.Scopes, &r.Access, &r.Refresh, &r.ExpiresAt, &r.Status, &r.ConnectedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

// loadInstance reads the connection of the instance.
func (b sdkConnections) loadInstance(ctx context.Context, plugin, name string) (*connRow, error) {
	var r connRow
	err := b.in.Shared.QueryRow(ctx, `SELECT account, scopes, access, refresh, expires_at, status, connected_at FROM plugin_connections_instance
		WHERE plugin_id = $1 AND name = $2`, plugin, name).
		Scan(&r.Account, &r.Scopes, &r.Access, &r.Refresh, &r.ExpiresAt, &r.Status, &r.ConnectedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

// state is the answer to the plugin: never a credential.
func (r *connRow) state(name string) *pluginv1.Connection {
	if r == nil {
		return &pluginv1.Connection{Name: name, Status: pluginv1.Connection_STATUS_NOT_CONNECTED}
	}
	st := pluginv1.Connection_STATUS_CONNECTED
	if r.Status == "expired" {
		st = pluginv1.Connection_STATUS_EXPIRED
	}
	return &pluginv1.Connection{Name: name, Status: st, Account: r.Account, Scopes: r.Scopes, ConnectedAt: timestamppb.New(r.ConnectedAt)}
}

// GetConnection implements sdkhost.ConnectionsBackend.
func (b sdkConnections) GetConnection(ctx context.Context, q sdkhost.ConnectionQuery, name string, instance bool) (*pluginv1.Connection, error) {
	if _, err := b.connection(q, name, instance); err != nil {
		return nil, err
	}
	if instance {
		r, err := b.loadInstance(ctx, q.PluginID, name)
		if err != nil {
			return nil, err
		}
		return r.state(name), nil
	}
	a, p, err := b.person(q)
	if err != nil {
		return nil, err
	}
	r, err := loadPerson(ctx, a, q.PluginID, name, p.UserID)
	if err != nil {
		return nil, err
	}
	return r.state(name), nil
}

// StartConnect implements sdkhost.ConnectionsBackend: a connection of the
// person of the call with OAuth 2.0 starts on the wiki's page, where the
// person sees what is asked and agrees.
func (b sdkConnections) StartConnect(ctx context.Context, q sdkhost.ConnectionQuery, name, returnPath string, scopes []string) (string, error) {
	c, err := b.connection(q, name, false)
	if err != nil {
		return "", err
	}
	a, p, err := b.person(q)
	if err != nil {
		return "", err
	}
	if p.DemoVisitor {
		return "", status.Error(codes.PermissionDenied, "the demo account cannot connect services")
	}
	st, err := a.startConnect(ctx, c, p.UserID, false, returnPath, scopes)
	if err != nil {
		return "", grpcFromApp(err)
	}
	return "/app/connect/" + st, nil
}

// Disconnect implements sdkhost.ConnectionsBackend: a person's connection
// is revoked at the service (where it can) and forgotten; a connection of
// the instance only the administration removes.
func (b sdkConnections) Disconnect(ctx context.Context, q sdkhost.ConnectionQuery, name string, instance bool) error {
	c, err := b.connection(q, name, instance)
	if err != nil {
		return err
	}
	if instance {
		return status.Error(codes.PermissionDenied, "a connection of the instance is removed by the administration")
	}
	a, p, err := b.person(q)
	if err != nil {
		return err
	}
	return grpcFromApp(a.disconnectPerson(audit.ThroughPlugin(identity.With(ctx, p), q.PluginID), c, p.UserID))
}

// grpcFromApp turns the wiki's refusals into gRPC codes for the plugin.
func grpcFromApp(err error) error {
	if err == nil {
		return nil
	}
	code, _, msg := apperr.Status(err)
	switch code {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return status.Error(codes.InvalidArgument, msg)
	case http.StatusForbidden, http.StatusUnauthorized:
		return status.Error(codes.PermissionDenied, msg)
	case http.StatusNotFound:
		return status.Error(codes.NotFound, msg)
	case http.StatusConflict:
		return status.Error(codes.FailedPrecondition, msg)
	}
	return err
}

// Credential implements sdkhost.ConnectionsBackend: the header for one
// request of the plugin to host:port, renewed first if it is about to
// end. The host must be one of the connection; a person's credential only
// in that person's call.
func (b sdkConnections) Credential(ctx context.Context, q sdkhost.ConnectionQuery, name string, instance bool, host, port string) (*sdkhost.Credential, error) {
	c, err := b.connection(q, name, instance)
	if err != nil {
		return nil, errors.Join(sdkhost.ErrNotAllowedHere, err)
	}
	if !connectionHost(c.Def, host, port) {
		return nil, fmt.Errorf("%w: %s:%s is not a host of the connection", sdkhost.ErrNotAllowedHere, host, port)
	}
	a := b.in.Site("main")
	var user int64
	if !instance {
		ap, p, err := b.person(q)
		if err != nil {
			return nil, errors.Join(sdkhost.ErrNotAllowedHere, err)
		}
		a, user = ap, p.UserID
	}
	value, err := a.connectionAccess(ctx, c, user)
	if err != nil {
		return nil, err
	}
	roots, err := a.connectionRoots(ctx)
	if err != nil {
		return nil, err
	}
	header := "Authorization"
	if c.Def.GetApplyAs() != "" && c.Def.GetApplyAs() != "bearer" {
		header = c.Def.GetApplyAs()
	} else {
		value = "Bearer " + value
	}
	return &sdkhost.Credential{Header: header, Value: value, Roots: roots}, nil
}

// connectionHost reports whether host:port is one of the connection.
func connectionHost(d *pluginv1.ConnectionDef, host, port string) bool {
	for _, h := range d.GetHosts() {
		u, err := url.Parse("https://" + h)
		if err != nil {
			continue
		}
		p := u.Port()
		if p == "" {
			p = "443"
		}
		if strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), host) && p == port {
			return true
		}
	}
	return false
}

// connectionRoots: the system certificates plus the trust list of plugin
// connections.
func (a *App) connectionRoots(ctx context.Context) (*x509.CertPool, error) {
	pool, err := keys.TrustPool(ctx, a.DB, TrustConnections)
	if err != nil || pool != nil {
		return pool, err
	}
	return x509.SystemCertPool()
}

// connectionAccess returns the access of a connection (user 0: of the
// instance), renewed under a lock if it ends within connectRenewEarly.
func (a *App) connectionAccess(ctx context.Context, c sdkplugins.Connection, user int64) (string, error) {
	plugin, name := c.Plugin, c.Def.GetName()
	var out string
	q, table, where, args := a.DB, "plugin_connections", "plugin_id = $1 AND name = $2 AND user_id = $3", []any{plugin, name, user}
	if user == 0 {
		q, table, where, args = a.Instance.Shared, "plugin_connections_instance", "plugin_id = $1 AND name = $2", []any{plugin, name}
	}
	err := pgx.BeginFunc(ctx, q, func(tx pgx.Tx) error {
		var access, refresh []byte
		var expires *time.Time
		var st string
		// FOR UPDATE: one node renews, the others wait and read the new token
		err := tx.QueryRow(ctx, `SELECT access, refresh, expires_at, status FROM `+table+` WHERE `+where+` FOR UPDATE`, args...).
			Scan(&access, &refresh, &expires, &st)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return sdkhost.ErrNotConnected
		case err != nil:
			return err
		case st == "expired":
			return sdkhost.ErrConnectionExpired
		}
		plain, err := a.Instance.Secrets.Open(access, connAAD(a.Site, plugin, name, user, "access"))
		if err != nil {
			return err
		}
		if expires == nil || time.Until(*expires) > connectRenewEarly {
			out = string(plain)
			return nil
		}
		// about to end: renew with the refresh token, or mark it expired
		if len(refresh) == 0 {
			_, err := tx.Exec(ctx, `UPDATE `+table+` SET status = 'expired', updated_at = now() WHERE `+where, args...)
			if err == nil {
				err = sdkhost.ErrConnectionExpired
			}
			return err
		}
		rt, err := a.Instance.Secrets.Open(refresh, connAAD(a.Site, plugin, name, user, "refresh"))
		if err != nil {
			return err
		}
		tok, err := a.tokenRequest(ctx, c, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {string(rt)}})
		var refused *tokenRefused
		if errors.As(err, &refused) {
			// the service no longer accepts the grant: the person must connect again
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET status = 'expired', updated_at = now() WHERE `+where, args...); err != nil {
				return err
			}
			return sdkhost.ErrConnectionExpired
		}
		if err != nil {
			return err
		}
		if tok.RefreshToken == "" {
			tok.RefreshToken = string(rt) // the service keeps the refresh token
		}
		sa, sr, err := a.sealTokens(plugin, name, user, tok)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE `+table+` SET access = $`+strconv.Itoa(len(args)+1)+`, refresh = $`+strconv.Itoa(len(args)+2)+
			`, expires_at = $`+strconv.Itoa(len(args)+3)+`, updated_at = now() WHERE `+where, append(args, sa, sr, tok.expires())...); err != nil {
			return err
		}
		out = tok.AccessToken
		return nil
	})
	return out, err
}

// tokenAnswer is the answer of a token address (RFC 6749, 5.1).
type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
}

// expires is when the access ends (nil: the service did not say).
func (t *tokenAnswer) expires() *time.Time {
	if t.ExpiresIn <= 0 {
		return nil
	}
	e := time.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
	return &e
}

// tokenRefused: the service refused the grant (RFC 6749, 5.2).
type tokenRefused struct{ code string }

func (e *tokenRefused) Error() string { return "the service refused: " + e.code }

// sealTokens seals access and refresh for their place.
func (a *App) sealTokens(plugin, name string, user int64, t *tokenAnswer) ([]byte, []byte, error) {
	sa, err := a.Instance.Secrets.Seal([]byte(t.AccessToken), connAAD(a.Site, plugin, name, user, "access"))
	if err != nil {
		return nil, nil, err
	}
	var sr []byte
	if t.RefreshToken != "" {
		if sr, err = a.Instance.Secrets.Seal([]byte(t.RefreshToken), connAAD(a.Site, plugin, name, user, "refresh")); err != nil {
			return nil, nil, err
		}
	}
	return sa, sr, nil
}

// connectionClient is the OAuth 2.0 client of a connection, as the
// administration entered it.
func (a *App) connectionClient(ctx context.Context, plugin, name string) (id, secret string, err error) {
	var sealed []byte
	err = a.Instance.Shared.QueryRow(ctx, `SELECT client_id, client_secret FROM plugin_connection_clients WHERE plugin_id = $1 AND name = $2`,
		plugin, name).Scan(&id, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", apperr.Conflict("the administration has not set up the client of this connection yet")
	}
	if err != nil || len(sealed) == 0 {
		return id, "", err
	}
	plain, err := a.Instance.Secrets.Open(sealed, clientAAD(plugin, name))
	return id, string(plain), err
}

func clientAAD(plugin, name string) string { return "plugin-connection-client:" + plugin + ":" + name }

// serviceClient is the HTTP client for a token or revoke address of a
// connection: the trust list, the network guard (internal addresses only
// where the administrator allowed them for the plugin), no redirects.
func (a *App) serviceClient(ctx context.Context, c sdkplugins.Connection) (*http.Client, error) {
	roots, err := a.connectionRoots(ctx)
	if err != nil {
		return nil, err
	}
	cl := httpsClient(roots)
	tr := cl.Transport.(*http.Transport)
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if !connectionHost(c.Def, strings.ToLower(host), port) {
			return nil, sdkhost.ErrNotAllowedHere
		}
		ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		var last error = netguard.ErrBlocked
		for _, ip := range ips {
			if !c.AllowInternal && netguard.Internal(ip) {
				continue
			}
			conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			last = err
		}
		return nil, last
	}
	cl.Timeout = 20 * time.Second
	return cl, nil
}

// tokenRequest asks the token address of the connection (client in the
// form's basic authentication, RFC 6749, 2.3.1).
func (a *App) tokenRequest(ctx context.Context, c sdkplugins.Connection, form url.Values) (*tokenAnswer, error) {
	id, secret, err := a.connectionClient(ctx, c.Plugin, c.Def.GetName())
	if err != nil {
		return nil, err
	}
	cl, err := a.serviceClient(ctx, c)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Def.GetTokenUrl(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret))
	res, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the token address of the service: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, connectHTTPLimit))
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusUnauthorized {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		if e.Error == "invalid_grant" {
			return nil, &tokenRefused{code: e.Error}
		}
		return nil, fmt.Errorf("the token address of the service refused: %d %s", res.StatusCode, cleanCode(e.Error))
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the token address of the service answered %d", res.StatusCode)
	}
	var t tokenAnswer
	if err := json.Unmarshal(body, &t); err != nil || t.AccessToken == "" || len(t.AccessToken) > 16<<10 || len(t.RefreshToken) > 16<<10 {
		return nil, errors.New("the token address of the service gave no valid token")
	}
	if t.TokenType != "" && !strings.EqualFold(t.TokenType, "bearer") {
		return nil, fmt.Errorf("the service gives tokens of type %q; only bearer is supported", cleanCode(t.TokenType))
	}
	return &t, nil
}

// accountID asks the account address of the connection, with the new
// access, for the fixed id of the account (the field account_field, a
// JSON pointer): text or a whole number, printable, at most 255 bytes.
func (a *App) accountID(ctx context.Context, c sdkplugins.Connection, access string) (string, error) {
	cl, err := a.serviceClient(ctx, c)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Def.GetAccountUrl(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	res, err := cl.Do(req)
	if err != nil {
		return "", fmt.Errorf("the account address of the service: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the account address of the service answered %d", res.StatusCode)
	}
	var doc any
	dec := json.NewDecoder(io.LimitReader(res.Body, connectHTTPLimit))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return "", errors.New("the account address of the service gave no JSON")
	}
	for _, part := range strings.Split(strings.TrimPrefix(c.Def.GetAccountField(), "/"), "/") {
		m, ok := doc.(map[string]any)
		if !ok {
			return "", errors.New("the answer of the account address has no such field")
		}
		doc = m[part]
	}
	var id string
	switch v := doc.(type) {
	case string:
		id = v
	case json.Number:
		if _, err := v.Int64(); err != nil {
			return "", errors.New("the id of the account is no whole number")
		}
		id = v.String()
	default:
		return "", errors.New("the answer of the account address has no id in the field")
	}
	if id == "" || len(id) > 255 || !utf8.ValidString(id) || strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", errors.New("the id of the account is empty, too long or not printable")
	}
	return id, nil
}

// cleanCode keeps an error code of a service printable and short.
func cleanCode(s string) string {
	s = strings.Map(func(r rune) rune {
		if r > unicode.MaxASCII || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}

// startConnect records a sign-in at the service for the person user (or,
// instance, for the instance by an administrator) and returns its state.
// A path to return to must be a path of this site; scopes beyond the
// manifest's are refused (none: those of the manifest).
func (a *App) startConnect(ctx context.Context, c sdkplugins.Connection, user int64, instance bool, returnPath string, scopes []string) (string, error) {
	if c.Def.GetKind() != pluginv1.ConnectionDef_KIND_OAUTH2 {
		return "", apperr.BadRequest("this connection uses a key; it is entered, not signed in")
	}
	if returnPath == "" {
		returnPath = "/app/profile"
	}
	if !localPath(returnPath) {
		return "", apperr.BadRequest("return_path: a path of this site (beginning with one /)")
	}
	if len(scopes) == 0 {
		scopes = c.Def.GetScopes()
	}
	for _, s := range scopes {
		if !slices.Contains(c.Def.GetScopes(), s) {
			return "", apperr.BadRequest("scope %s is not one of the connection", s)
		}
	}
	if _, _, err := a.connectionClient(ctx, c.Plugin, c.Def.GetName()); err != nil {
		return "", err
	}
	raw := make([]byte, 32)
	verifier := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	if _, err := rand.Read(verifier); err != nil {
		return "", err
	}
	state := base64.RawURLEncoding.EncodeToString(raw)
	var uid any
	if user > 0 {
		uid = user
	}
	// old sign-ins that never ended go with each new one
	if _, err := a.DB.Exec(ctx, `DELETE FROM plugin_connect_states WHERE created_at < now() - make_interval(secs => $1)`, connectStateTTL.Seconds()); err != nil {
		return "", err
	}
	if _, err := a.DB.Exec(ctx, `INSERT INTO plugin_connect_states (state, plugin_id, name, user_id, instance, verifier, scopes, return_path)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, state, c.Plugin, c.Def.GetName(), uid, instance,
		[]byte(base64.RawURLEncoding.EncodeToString(verifier)), scopes, returnPath); err != nil {
		return "", err
	}
	return state, nil
}

// localPath: a path of this site, not one that leaves it ("//host",
// "/\host", a scheme), at most 512 characters, without control characters.
func localPath(p string) bool {
	if len(p) > 512 || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "/\\") ||
		strings.ContainsFunc(p, unicode.IsControl) || strings.Contains(p, "\\") {
		return false
	}
	u, err := url.Parse(p)
	return err == nil && u.Scheme == "" && u.Host == ""
}

// ConnectStateInfo is what the page of a sign-in at a service shows.
type ConnectStateInfo struct {
	Plugin   string   `json:"plugin"`
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Scopes   []string `json:"scopes"`
	Hosts    []string `json:"hosts"`
	Instance bool     `json:"instance"`
}

// connectState reads a sign-in in progress of the caller (an instance
// sign-in for an administrator only); expired or foreign ones answer
// "not found".
func (a *App) connectState(ctx context.Context, state string) (*sdkplugins.Connection, *connectRow, error) {
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return nil, nil, apperr.ErrUnauthorized
	}
	var r connectRow
	var user *int64
	err := a.DB.QueryRow(ctx, `SELECT plugin_id, name, user_id, instance, verifier, scopes, return_path FROM plugin_connect_states
		WHERE state = $1 AND created_at > now() - make_interval(secs => $2)`, state, connectStateTTL.Seconds()).
		Scan(&r.plugin, &r.name, &user, &r.instance, &r.verifier, &r.scopes, &r.returnPath)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (user == nil || *user != p.UserID || (r.instance && !p.Instance()))) {
		return nil, nil, apperr.NotFound("sign-in")
	}
	if err != nil {
		return nil, nil, err
	}
	c, err := a.Instance.SDK.Connection(r.plugin, r.name)
	if err != nil {
		return nil, nil, apperr.NotFound("connection")
	}
	r.user = *user
	return &c, &r, nil
}

// connectRow is a sign-in in progress.
type connectRow struct {
	plugin, name, returnPath string
	user                     int64
	instance                 bool
	verifier                 []byte
	scopes                   []string
}

// ConnectInfo is the page of a sign-in: what the person agrees to.
func (a *App) ConnectInfo(ctx context.Context, state string) (*ConnectStateInfo, error) {
	c, r, err := a.connectState(ctx, state)
	if err != nil {
		return nil, err
	}
	label := c.Def.GetLabel().GetText()["en"]
	if l := c.Def.GetLabel().GetText()[identity.From(ctx).Language]; l != "" {
		label = l
	}
	return &ConnectStateInfo{Plugin: r.plugin, Name: r.name, Label: label, Scopes: r.scopes, Hosts: c.Def.GetHosts(), Instance: r.instance}, nil
}

// ConnectAuthorize is the address of the service where the person signs
// in, after agreeing on the wiki's page (PKCE S256, the state).
func (a *App) ConnectAuthorize(ctx context.Context, state string) (string, error) {
	c, r, err := a.connectState(ctx, state)
	if err != nil {
		return "", err
	}
	id, _, err := a.connectionClient(ctx, c.Plugin, c.Def.GetName())
	if err != nil {
		return "", err
	}
	redirect, err := a.connectCallbackURL()
	if err != nil {
		return "", err
	}
	u, err := url.Parse(c.Def.GetAuthorizeUrl())
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(r.verifier)
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", id)
	q.Set("redirect_uri", redirect)
	q.Set("state", state)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	q.Set("code_challenge_method", "S256")
	if len(r.scopes) > 0 {
		q.Set("scope", strings.Join(r.scopes, " "))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// connectCallbackURL is where a service sends the person back.
func (a *App) connectCallbackURL() (string, error) {
	base := strings.TrimRight(a.Config.Get().Server.BaseURL, "/")
	if base == "" {
		return "", apperr.Conflict("the address of the wiki (server.base_url) is needed to connect services")
	}
	return base + "/api/v1/plugins/connections/callback", nil
}

// ConnectCallback ends a sign-in at a service: the state is used once and
// must be the caller's; the code is exchanged with PKCE at the token
// address, and the tokens are kept sealed. It returns the path to go back
// to.
func (a *App) ConnectCallback(ctx context.Context, state, code, serviceError string) (string, error) {
	c, r, err := a.connectState(ctx, state)
	if err != nil {
		return "", err
	}
	// once: the state goes before anything else happens
	tag, err := a.DB.Exec(ctx, `DELETE FROM plugin_connect_states WHERE state = $1`, state)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", apperr.NotFound("sign-in")
	}
	if serviceError != "" || code == "" {
		return withQuery(r.returnPath, "connection_error", cleanCode(serviceError)), nil
	}
	redirect, err := a.connectCallbackURL()
	if err != nil {
		return "", err
	}
	tok, err := a.tokenRequest(ctx, *c, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
		"code_verifier": {string(r.verifier)}})
	if err != nil {
		a.Log.Warn("plugin connection: sign-in at the service", "plugin", c.Plugin, "connection", c.Def.GetName(), "err", err)
		return withQuery(r.returnPath, "connection_error", "token"), nil
	}
	scopes := r.scopes
	if tok.Scope != "" {
		scopes = strings.Fields(tok.Scope)
	}
	user := r.user
	if r.instance {
		user = 0
	}
	// the fixed id of the person's account, asked by the wiki itself (the
	// plugin never sets it); without it the connection still works, only
	// no chat account finds the person through it
	account := ""
	if user != 0 && c.Def.GetAccountUrl() != "" {
		if account, err = a.accountID(ctx, *c, tok.AccessToken); err != nil {
			a.Log.Warn("plugin connection: the id of the account", "plugin", c.Plugin, "connection", c.Def.GetName(), "err", err)
			account = ""
		}
	}
	if err := a.storeConnection(ctx, *c, user, account, scopes, tok); err != nil {
		return "", err
	}
	return withQuery(r.returnPath, "connected", c.Def.GetName()), nil
}

// withQuery adds a parameter to a local path.
func withQuery(p, k, v string) string {
	u, err := url.Parse(p)
	if err != nil {
		return "/app/profile"
	}
	q := u.Query()
	q.Set(k, v)
	u.RawQuery = q.Encode()
	return u.String()
}

// storeConnection keeps the tokens (or a key) of a connection of the
// person user (0: of the instance), replacing an earlier one, with an
// audit entry.
func (a *App) storeConnection(ctx context.Context, c sdkplugins.Connection, user int64, account string, scopes []string, tok *tokenAnswer) error {
	sa, sr, err := a.sealTokens(c.Plugin, c.Def.GetName(), user, tok)
	if err != nil {
		return err
	}
	if scopes == nil {
		scopes = []string{}
	}
	if user == 0 {
		_, err = a.Instance.Shared.Exec(ctx, `INSERT INTO plugin_connections_instance (plugin_id, name, account, scopes, access, refresh, expires_at, connected_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (plugin_id, name) DO UPDATE SET account = $3, scopes = $4, access = $5, refresh = $6, expires_at = $7, status = 'connected',
				connected_by = $8, connected_at = now(), updated_at = now()`,
			c.Plugin, c.Def.GetName(), account, scopes, sa, sr, tok.expires(), handleOfCtx(ctx))
	} else {
		_, err = a.DB.Exec(ctx, `INSERT INTO plugin_connections (plugin_id, name, user_id, account, scopes, access, refresh, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (plugin_id, name, user_id) DO UPDATE SET account = $4, scopes = $5, access = $6, refresh = $7, expires_at = $8,
				status = 'connected', connected_at = now(), updated_at = now()`,
			c.Plugin, c.Def.GetName(), user, account, scopes, sa, sr, tok.expires())
	}
	if err != nil {
		return err
	}
	return audit.Log(ctx, a.DB, "plugin.connection.connect", "plugin", 0, nil,
		map[string]any{"plugin": c.Plugin, "connection": c.Def.GetName(), "instance": user == 0, "scopes": scopes})
}

// handleOfCtx names the caller for records (user@provider).
func handleOfCtx(ctx context.Context) string {
	p := identity.From(ctx)
	if p == nil {
		return ""
	}
	return p.Username + "@" + p.Provider
}

// SetConnectionKey keeps a key a person (user) or an administrator (user
// 0: the instance) entered for a connection of kind key.
func (a *App) SetConnectionKey(ctx context.Context, c sdkplugins.Connection, user int64, key string) error {
	if c.Def.GetKind() != pluginv1.ConnectionDef_KIND_API_KEY {
		return apperr.BadRequest("this connection signs in at the service; it takes no key")
	}
	key = strings.TrimSpace(key)
	if key == "" || len(key) > connectKeyMax || strings.ContainsFunc(key, unicode.IsControl) {
		return apperr.BadRequest("key: 1 to %d characters, no line breaks", connectKeyMax)
	}
	return a.storeConnection(ctx, c, user, "", nil, &tokenAnswer{AccessToken: key})
}

// disconnectPerson forgets the connection of the person user; the
// trigger of the table queues the revocation at the service in the same
// transaction, and the job plugin.connections.revoke asks it.
func (a *App) disconnectPerson(ctx context.Context, c sdkplugins.Connection, user int64) error {
	var gone bool
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM plugin_connections WHERE plugin_id = $1 AND name = $2 AND user_id = $3`, c.Plugin, c.Def.GetName(), user)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		gone = true
		// a calendar written with this account has nothing to write with now
		return forgetCalendar(ctx, tx, c.Plugin, c.Def.GetName(), user)
	})
	if err != nil || !gone {
		return err
	}
	if err := audit.Log(ctx, a.DB, "plugin.connection.disconnect", "plugin", 0, nil,
		map[string]any{"plugin": c.Plugin, "connection": c.Def.GetName()}); err != nil {
		return err
	}
	a.Workers.Trigger("plugin.connections.revoke")
	return nil
}

// DisconnectInstance forgets the connection of the instance (the
// administration); its revocation is queued like a person's.
func (a *App) DisconnectInstance(ctx context.Context, c sdkplugins.Connection) error {
	tag, err := a.Instance.Shared.Exec(ctx, `DELETE FROM plugin_connections_instance WHERE plugin_id = $1 AND name = $2`, c.Plugin, c.Def.GetName())
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err := audit.Log(ctx, a.DB, "plugin.connection.disconnect", "plugin", 0, nil,
		map[string]any{"plugin": c.Plugin, "connection": c.Def.GetName(), "instance": true}); err != nil {
		return err
	}
	if m := a.Instance.Site("main"); m != nil {
		m.Workers.Trigger("plugin.connections.revoke")
	}
	return nil
}

// revokeBatch is how many revocations one run of the job asks at most.
const revokeBatch = 50

// RunConnectionRevocations asks the services to end the connections that
// went (RFC 7009), refresh token first. A connection whose plugin is gone
// or whose service offers no revocation is only forgotten; a failure is
// asked again later with a growing wait, at most 10 times (then it is
// forgotten with a warning: the wiki holds no access any more either
// way). Rows are claimed with SKIP LOCKED (cluster); the main site also
// handles the connections of the instance.
func (a *App) RunConnectionRevocations(ctx context.Context) error {
	type item struct {
		id              int64
		plugin, name    string
		user            int64
		access, refresh []byte
		attempts        int
	}
	run := func(q interface {
		Begin(context.Context) (pgx.Tx, error)
	}, table string, instance bool) error {
		return pgx.BeginFunc(ctx, q, func(tx pgx.Tx) error {
			cols := "id, plugin_id, name, 0::bigint, access, refresh, attempts"
			if !instance {
				cols = "id, plugin_id, name, user_id, access, refresh, attempts"
			}
			rows, err := tx.Query(ctx, `SELECT `+cols+` FROM `+table+` WHERE next_at <= now() ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED`, revokeBatch)
			if err != nil {
				return err
			}
			var items []item
			for rows.Next() {
				var it item
				if err := rows.Scan(&it.id, &it.plugin, &it.name, &it.user, &it.access, &it.refresh, &it.attempts); err != nil {
					rows.Close()
					return err
				}
				items = append(items, it)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, it := range items {
				c, err := a.Instance.SDK.Connection(it.plugin, it.name)
				if err == nil && c.Def.GetRevokeUrl() != "" {
					err = a.revoke(ctx, c, it.user, it.access, it.refresh)
					if err != nil && it.attempts+1 < 10 {
						wait := time.Duration(1<<min(it.attempts, 10)) * time.Minute
						if _, err := tx.Exec(ctx, `UPDATE `+table+` SET attempts = attempts + 1, next_at = now() + make_interval(secs => $2) WHERE id = $1`,
							it.id, wait.Seconds()); err != nil {
							return err
						}
						continue
					}
					if err != nil {
						a.Log.Warn("plugin connection: not revoked, forgotten", "plugin", it.plugin, "connection", it.name, "err", err)
					}
				}
				if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE id = $1`, it.id); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err := run(a.DB, "plugin_connection_revocations", false); err != nil {
		return err
	}
	if a.Site == "main" && a.Instance != nil {
		return run(a.Instance.Shared, "plugin_connection_revocations_instance", true)
	}
	return nil
}

// revoke asks the service to revoke the tokens (RFC 7009), refresh
// first (it ends the access too at most services).
func (a *App) revoke(ctx context.Context, c sdkplugins.Connection, user int64, access, refresh []byte) error {
	id, secret, err := a.connectionClient(ctx, c.Plugin, c.Def.GetName())
	if err != nil {
		return err
	}
	cl, err := a.serviceClient(ctx, c)
	if err != nil {
		return err
	}
	for _, t := range []struct {
		sealed []byte
		part   string
		hint   string
	}{{refresh, "refresh", "refresh_token"}, {access, "access", "access_token"}} {
		if len(t.sealed) == 0 {
			continue
		}
		plain, err := a.Instance.Secrets.Open(t.sealed, connAAD(a.Site, c.Plugin, c.Def.GetName(), user, t.part))
		if err != nil {
			return err
		}
		form := url.Values{"token": {string(plain)}, "token_type_hint": {t.hint}}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Def.GetRevokeUrl(), strings.NewReader(form.Encode()))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret))
		res, err := cl.Do(req)
		if err != nil {
			return err
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("the revoke address of the service answered %d", res.StatusCode)
		}
	}
	return nil
}

// StartConnect starts a sign-in at the service of connection c for the
// person user (instance: for the instance, by an administrator) and
// returns its state; the person agrees on the wiki's page /app/connect/.
func (a *App) StartConnect(ctx context.Context, c sdkplugins.Connection, user int64, instance bool, returnPath string) (string, error) {
	return a.startConnect(ctx, c, user, instance, returnPath, nil)
}

// DisconnectPerson removes the connection of the person user.
func (a *App) DisconnectPerson(ctx context.Context, c sdkplugins.Connection, user int64) error {
	return a.disconnectPerson(ctx, c, user)
}

// MyConnection is a connection of a person as the profile lists it.
type MyConnection struct {
	Plugin      string     `json:"plugin"`
	Name        string     `json:"name"`
	Label       string     `json:"label"`
	Kind        string     `json:"kind"` // oauth2 | key
	Hosts       []string   `json:"hosts"`
	Status      string     `json:"status"` // connected | expired | not_connected
	Account     string     `json:"account,omitempty"`
	Scopes      []string   `json:"scopes,omitempty"`
	ConnectedAt *time.Time `json:"connected_at,omitempty"`
	// Ready: the administration set up the client (OAuth 2.0); a person
	// cannot connect before.
	Ready bool `json:"ready"`
}

// connKind names the kind of a connection for the interface.
func connKind(d *pluginv1.ConnectionDef) string {
	if d.GetKind() == pluginv1.ConnectionDef_KIND_API_KEY {
		return "key"
	}
	return "oauth2"
}

// connLabel is the label of a connection in lang (English otherwise).
func connLabel(d *pluginv1.ConnectionDef, lang string) string {
	if l := d.GetLabel().GetText()[lang]; l != "" {
		return l
	}
	return d.GetLabel().GetText()["en"]
}

// clientsReady lists which connections have a client set up.
func (a *App) clientsReady(ctx context.Context) (map[string]bool, error) {
	rows, err := a.Instance.Shared.Query(ctx, `SELECT plugin_id || '/' || name FROM plugin_connection_clients`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out, nil
}

// MyConnections lists the connections of each person of the running
// plugins with the state of the person user (one query for all).
func (a *App) MyConnections(ctx context.Context, user int64) ([]MyConnection, error) {
	out := []MyConnection{}
	if a.Instance == nil {
		return out, nil
	}
	lang := ""
	if p := identity.From(ctx); p != nil {
		lang = p.Language
	}
	ready, err := a.clientsReady(ctx)
	if err != nil {
		return nil, err
	}
	type stored struct {
		account     string
		scopes      []string
		status      string
		connectedAt time.Time
	}
	have := map[string]stored{}
	rows, err := a.DB.Query(ctx, `SELECT plugin_id || '/' || name, account, scopes, status, connected_at FROM plugin_connections WHERE user_id = $1`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var s stored
		if err := rows.Scan(&k, &s.account, &s.scopes, &s.status, &s.connectedAt); err != nil {
			return nil, err
		}
		have[k] = s
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, c := range a.Instance.SDK.Connections("") {
		if !c.Def.GetPerPerson() {
			continue
		}
		k := c.Plugin + "/" + c.Def.GetName()
		m := MyConnection{Plugin: c.Plugin, Name: c.Def.GetName(), Label: connLabel(c.Def, lang), Kind: connKind(c.Def), Hosts: c.Def.GetHosts(),
			Status: "not_connected", Ready: c.Def.GetKind() == pluginv1.ConnectionDef_KIND_API_KEY || ready[k]}
		if s, ok := have[k]; ok {
			at := s.connectedAt
			m.Status, m.Account, m.Scopes, m.ConnectedAt = s.status, s.account, s.scopes, &at
		}
		out = append(out, m)
	}
	return out, nil
}

// AdminConnection is a connection of an SDK plugin as the administration
// lists it: whether its client is set up, and the instance's state.
type AdminConnection struct {
	MyConnection
	PerPerson   bool   `json:"per_person"`
	ClientID    string `json:"client_id,omitempty"`
	ClientSaved bool   `json:"client_secret_saved"`
	RevokeURL   string `json:"revoke_url,omitempty"`
}

// AdminConnections lists the connections of the plugin id.
func (a *App) AdminConnections(ctx context.Context, id string) ([]AdminConnection, error) {
	lang := ""
	if p := identity.From(ctx); p != nil {
		lang = p.Language
	}
	out := []AdminConnection{}
	for _, c := range a.Instance.SDK.Connections(id) {
		m := AdminConnection{MyConnection: MyConnection{Plugin: c.Plugin, Name: c.Def.GetName(), Label: connLabel(c.Def, lang), Kind: connKind(c.Def),
			Hosts: c.Def.GetHosts(), Status: "not_connected"}, PerPerson: c.Def.GetPerPerson(), RevokeURL: c.Def.GetRevokeUrl()}
		var secret []byte
		err := a.Instance.Shared.QueryRow(ctx, `SELECT client_id, client_secret FROM plugin_connection_clients WHERE plugin_id = $1 AND name = $2`,
			c.Plugin, c.Def.GetName()).Scan(&m.ClientID, &secret)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		m.ClientSaved = len(secret) > 0
		m.Ready = c.Def.GetKind() == pluginv1.ConnectionDef_KIND_API_KEY || m.ClientID != ""
		if !c.Def.GetPerPerson() {
			r, err := sdkConnections{in: a.Instance}.loadInstance(ctx, c.Plugin, c.Def.GetName())
			if err != nil {
				return nil, err
			}
			if r != nil {
				at := r.ConnectedAt
				m.Status, m.Account, m.Scopes, m.ConnectedAt = r.Status, r.Account, r.Scopes, &at
			}
		}
		out = append(out, m)
	}
	return out, nil
}

// SetConnectionClient keeps the OAuth 2.0 client of connection c (its id
// and, sealed, its secret; secret nil keeps the stored one, "" removes
// it), with an audit entry that never holds the secret.
func (a *App) SetConnectionClient(ctx context.Context, c sdkplugins.Connection, clientID string, secret *string) error {
	if c.Def.GetKind() != pluginv1.ConnectionDef_KIND_OAUTH2 {
		return apperr.BadRequest("this connection uses a key; it has no client")
	}
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || len(clientID) > 512 || strings.ContainsFunc(clientID, unicode.IsControl) {
		return apperr.BadRequest("client_id: 1 to 512 characters")
	}
	var sealed []byte
	keep := secret == nil
	if secret != nil && *secret != "" {
		if len(*secret) > connectKeyMax || strings.ContainsFunc(*secret, unicode.IsControl) {
			return apperr.BadRequest("client_secret: at most %d characters, no line breaks", connectKeyMax)
		}
		var err error
		if sealed, err = a.Instance.Secrets.Seal([]byte(*secret), clientAAD(c.Plugin, c.Def.GetName())); err != nil {
			return err
		}
	}
	if _, err := a.Instance.Shared.Exec(ctx, `INSERT INTO plugin_connection_clients (plugin_id, name, client_id, client_secret, updated_by)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (plugin_id, name) DO UPDATE SET client_id = $3,
			client_secret = CASE WHEN $6 THEN plugin_connection_clients.client_secret ELSE $4 END, updated_by = $5, updated_at = now()`,
		c.Plugin, c.Def.GetName(), clientID, sealed, handleOfCtx(ctx), keep); err != nil {
		return err
	}
	return audit.Log(ctx, a.DB, "plugin.connection.client", "plugin", 0, nil,
		map[string]any{"plugin": c.Plugin, "connection": c.Def.GetName(), "client_id": clientID, "secret_changed": !keep})
}
