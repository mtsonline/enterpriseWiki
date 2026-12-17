// Package storage_m365 connects each person's Microsoft 365 files to the
// media library: the own OneDrive and the libraries of the SharePoint sites
// the person follows (the files of Teams live there too). Files are taken
// from there (an upload, with every check of an upload) and media are saved
// there (only what the person may download, never replacing a file).
//
// The administration registers an app at Microsoft Entra (single tenant,
// a web platform with the redirect address of the wiki, a client secret,
// the delegated permissions below) and enters its ids here. A person
// connects with the authorization code flow with PKCE; the wiki keeps only
// the refresh token, sealed by the vault, and asks Graph always with the
// person's own token, so Microsoft applies the person's own rights. The
// wiki never sees the password at Microsoft.
package storage_m365

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/media"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

//go:embed migrations/*.sql
var migrations embed.FS

const (
	id = "storage.m365"
	// flowTTL is how long a sign-in at Microsoft may take.
	flowTTL = 10 * time.Minute
	// scopes are the delegated permissions: the own files and those shared
	// with the person (write), the sites and libraries the person may read,
	// the own profile and a refresh token. By Microsoft none needs the
	// consent of an administrator (a tenant may still restrict the consent
	// of users).
	scopes = "offline_access User.Read Files.ReadWrite.All Sites.Read.All"
)

var reGUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func init() {
	secrets.Register(secrets.Column{Table: "plugin_storage_m365_accounts", Key: "user_id::text", Value: "refresh_token", Purpose: "storage.m365.keys_accounts"})
	secrets.Register(secrets.Column{Table: "plugin_storage_m365_flows", Key: "user_id::text", Value: "verifier", Purpose: "storage.m365.keys_accounts"})
	coreplugin.Register(&Plugin{})
}

func accountAAD(uid int64) string {
	return secrets.AAD("plugin_storage_m365_accounts", strconv.FormatInt(uid, 10))
}

func flowAAD(uid int64) string {
	return secrets.AAD("plugin_storage_m365_flows", strconv.FormatInt(uid, 10))
}

// Plugin connects OneDrive and SharePoint.
type Plugin struct {
	host *coreplugin.Host

	mu   sync.Mutex
	conn *connection
	sig  string

	// access tokens of the persons on this node (short-lived; never stored)
	tmu    sync.Mutex
	tokens map[int64]*access
	locks  map[int64]*sync.Mutex
}

// access is an access token of a person and the connection it belongs to.
type access struct {
	token   string
	expires time.Time
	conn    *connection
}

// connection is what the current settings make.
type connection struct {
	oauth    *oauth2.Config
	graph    *graph
	redirect string
	http     *http.Client
}

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Setup registers the routes.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("accounts", "plugin_storage_m365_accounts.user_id:own", "plugin_storage_m365_flows.user_id:own")
	p.host = host
	p.tokens, p.locks = map[int64]*access{}, map[int64]*sync.Mutex{}
	p.routes()
	return nil
}

// redirectURL is the address Microsoft sends the person back to; it is
// registered in the app at Microsoft Entra.
func (p *Plugin) redirectURL() string {
	return strings.TrimRight(p.host.Config.Get().Server.BaseURL, "/") + "/api/v1/x/" + id + "/callback"
}

// connection returns the connection for the current settings (nil: not
// set up). client_secret is a secret setting. login_url and graph_url
// replace the addresses of Microsoft only for a test system; they must be
// https unless insecure_http is set.
func (p *Plugin) connection() (*connection, error) {
	m := p.host.Settings()
	str := func(k string) string { v, _ := m[k].(string); return strings.TrimSpace(v) }
	tenant, clientID, secret := str("tenant_id"), str("client_id"), str("client_secret")
	if tenant == "" || clientID == "" || secret == "" {
		return nil, nil
	}
	if !reGUID.MatchString(tenant) || !reGUID.MatchString(clientID) {
		return nil, apperr.BadRequest("OneDrive and SharePoint: the tenant id and the client id are GUIDs")
	}
	insecure, _ := m["insecure_http"].(bool)
	login, graphURL := strings.TrimRight(str("login_url"), "/"), strings.TrimRight(str("graph_url"), "/")
	if login == "" {
		login = "https://login.microsoftonline.com"
	}
	if graphURL == "" {
		graphURL = "https://graph.microsoft.com/v1.0"
	}
	for _, u := range []string{login, graphURL} {
		low := strings.ToLower(u)
		if !strings.HasPrefix(low, "https://") && !(insecure && strings.HasPrefix(low, "http://")) {
			return nil, apperr.BadRequest("OneDrive and SharePoint: the address %s must start with https://", u)
		}
		if strings.ContainsAny(u, " \t\r\n?#@") {
			return nil, apperr.BadRequest("OneDrive and SharePoint: the address %s is not valid", u)
		}
	}
	redirect := p.redirectURL()
	sig := strings.Join([]string{tenant, clientID, secret, login, graphURL, redirect, strconv.FormatBool(insecure)}, "\x00")
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn != nil && p.sig == sig {
		return p.conn, nil
	}
	hc := &http.Client{Timeout: 5 * time.Minute, Transport: p.host.TrustTransport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	base := login + "/" + strings.ToLower(tenant) + "/oauth2/v2.0"
	p.conn = &connection{
		oauth: &oauth2.Config{ClientID: clientID, ClientSecret: secret, RedirectURL: redirect, Scopes: strings.Fields(scopes),
			Endpoint: oauth2.Endpoint{AuthURL: base + "/authorize", TokenURL: base + "/token", AuthStyle: oauth2.AuthStyleInParams}},
		graph:    &graph{base: graphURL, insecure: insecure, http: hc},
		redirect: redirect,
		http:     hc,
	}
	p.sig = sig
	return p.conn, nil
}

func (p *Plugin) connected() (*connection, error) {
	c, err := p.connection()
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, apperr.Conflict("OneDrive and SharePoint are not set up: enter the app registration of Microsoft Entra")
	}
	return c, nil
}

// lock returns the lock of one person (one refresh at a time).
func (p *Plugin) lock(uid int64) *sync.Mutex {
	p.tmu.Lock()
	defer p.tmu.Unlock()
	l := p.locks[uid]
	if l == nil {
		l = &sync.Mutex{}
		p.locks[uid] = l
	}
	return l
}

// forget drops the access token of a person on this node.
func (p *Plugin) forget(uid int64) {
	p.tmu.Lock()
	delete(p.tokens, uid)
	p.tmu.Unlock()
}

// token returns Graph and an access token of the calling person: the one
// kept in memory while valid, otherwise a new one from the sealed refresh
// token (Microsoft may hand out a new refresh token; it replaces the old).
func (p *Plugin) token(ctx context.Context) (*graph, string, error) {
	uid := identity.From(ctx).ID()
	if uid == 0 {
		return nil, "", apperr.ErrUnauthorized
	}
	c, err := p.connected()
	if err != nil {
		return nil, "", err
	}
	l := p.lock(uid)
	l.Lock()
	defer l.Unlock()
	p.tmu.Lock()
	a := p.tokens[uid]
	p.tmu.Unlock()
	if a != nil && a.conn == c && time.Until(a.expires) > time.Minute {
		return c.graph, a.token, nil
	}
	var sealed []byte
	err = p.host.DB.QueryRow(ctx, `SELECT refresh_token FROM plugin_storage_m365_accounts WHERE user_id=$1`, uid).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", apperr.Conflict("connect OneDrive and SharePoint first (profile)")
	}
	if err != nil {
		return nil, "", err
	}
	rt, err := p.host.Secrets.Open(sealed, accountAAD(uid))
	if err != nil {
		return nil, "", err
	}
	tok, err := c.oauth.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, c.http), &oauth2.Token{RefreshToken: string(rt)}).Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.ErrorCode == "invalid_grant" {
			return nil, "", errDenied
		}
		return nil, "", err
	}
	if tok.RefreshToken != "" && tok.RefreshToken != string(rt) {
		ns, err := p.host.Secrets.Seal([]byte(tok.RefreshToken), accountAAD(uid))
		if err != nil {
			return nil, "", err
		}
		if _, err := p.host.DB.Exec(ctx, `UPDATE plugin_storage_m365_accounts SET refresh_token=$2 WHERE user_id=$1`, uid, ns); err != nil {
			return nil, "", err
		}
	}
	p.tmu.Lock()
	p.tokens[uid] = &access{token: tok.AccessToken, expires: tok.Expiry, conn: c}
	p.tmu.Unlock()
	return c.graph, tok.AccessToken, nil
}

// failed turns an error of Microsoft into an answer of the wiki.
func failed(err error) error {
	var ae *apperr.Error
	switch {
	case errors.As(err, &ae), errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, errDenied):
		return apperr.Conflict("Microsoft refused the connection: connect OneDrive and SharePoint again (profile)")
	case errors.Is(err, errMissing):
		return apperr.NotFound("file or folder in OneDrive or SharePoint")
	case errors.Is(err, errExists):
		return apperr.Conflict("a file with this name exists in this folder")
	case errors.Is(err, errNotAFile):
		return apperr.BadRequest("choose a file, not a folder")
	}
	return apperr.Busy("OneDrive and SharePoint: %s", err.Error())
}

// Account is the connection of the own account (GET /me).
type Account struct {
	Configured  bool       `json:"configured"`
	Connected   bool       `json:"connected"`
	AccountName string     `json:"account_name,omitempty"`
	ConnectedAt *time.Time `json:"connected_at,omitempty"`
}

// Status is what the administration sees (GET /status).
type Status struct {
	Configured  bool   `json:"configured"`
	RedirectURL string `json:"redirect_url"`
	Connected   int    `json:"connected"`
}

func randomString() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (p *Plugin) routes() {
	host := p.host
	me := func(r *http.Request) (int64, error) {
		uid := identity.From(r.Context()).ID()
		if uid == 0 {
			return 0, apperr.ErrUnauthorized
		}
		return uid, nil
	}

	// GET /me: whether the own Microsoft account is connected
	// action: storage.m365.me
	host.Handle("GET", "/me", func(w http.ResponseWriter, r *http.Request) (any, error) {
		uid, err := me(r)
		if err != nil {
			return nil, err
		}
		c, _ := p.connection()
		a := Account{Configured: c != nil}
		var at time.Time
		err = host.DB.QueryRow(r.Context(), `SELECT account_name, connected_at FROM plugin_storage_m365_accounts WHERE user_id=$1`, uid).Scan(&a.AccountName, &at)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return nil, err
		default:
			a.Connected, a.ConnectedAt = true, &at
		}
		return a, nil
	})

	// POST /me/connect: start the sign-in at Microsoft (the person opens
	// login_url and comes back through /callback)
	// action: storage.m365.me.connect
	host.Handle("POST", "/me/connect", func(w http.ResponseWriter, r *http.Request) (any, error) {
		uid, err := me(r)
		if err != nil {
			return nil, err
		}
		c, err := p.connected()
		if err != nil {
			return nil, err
		}
		state, err := randomString()
		if err != nil {
			return nil, err
		}
		verifier := oauth2.GenerateVerifier()
		sealed, err := host.Secrets.Seal([]byte(verifier), flowAAD(uid))
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256([]byte(state))
		if _, err := host.DB.Exec(r.Context(), `INSERT INTO plugin_storage_m365_flows(user_id, state_hash, verifier, expires_at) VALUES ($1,$2,$3,$4)
			ON CONFLICT (user_id) DO UPDATE SET state_hash=EXCLUDED.state_hash, verifier=EXCLUDED.verifier, expires_at=EXCLUDED.expires_at`,
			uid, sum[:], sealed, time.Now().Add(flowTTL)); err != nil {
			return nil, err
		}
		u := c.oauth.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("prompt", "select_account"))
		return h.Created{V: map[string]string{"login_url": u}}, nil
	})

	// GET /callback: Microsoft sends the person back here with a code (or
	// an error); the answer is a redirect to the profile
	// action: storage.m365.callback
	host.Handle("GET", "/callback", func(w http.ResponseWriter, r *http.Request) (any, error) {
		back := func(result string) (any, error) {
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Redirect(w, r, "/app/profile?"+url.Values{id: {result}}.Encode()+"#ew-m365-files", http.StatusSeeOther)
			return h.Handled{}, nil
		}
		uid, err := me(r)
		if err != nil {
			return nil, err
		}
		result, err := p.finish(r, uid)
		if err != nil {
			return nil, err
		}
		return back(result)
	})

	// DELETE /me: end the connection (the refresh token is deleted)
	// action: storage.m365.me.disconnect
	host.Handle("DELETE", "/me", func(w http.ResponseWriter, r *http.Request) (any, error) {
		uid, err := me(r)
		if err != nil {
			return nil, err
		}
		err = pgx.BeginFunc(r.Context(), host.DB, func(tx pgx.Tx) error {
			var name string
			err := tx.QueryRow(r.Context(), `DELETE FROM plugin_storage_m365_accounts WHERE user_id=$1 RETURNING account_name`, uid).Scan(&name)
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("connection to OneDrive and SharePoint")
			}
			if err != nil {
				return err
			}
			return audit.Log(r.Context(), tx, id+".disconnect", "user", uid, map[string]string{"account": name}, nil)
		})
		if err != nil {
			return nil, err
		}
		p.forget(uid)
		return h.NoContent{}, nil
	})

	// GET /files?location=…: what is at a location (start, site, library, folder)
	// action: storage.m365.files
	host.Handle("GET", "/files", func(w http.ResponseWriter, r *http.Request) (any, error) {
		loc, err := parseLocation(r.URL.Query().Get("location"))
		if err != nil {
			return nil, apperr.BadRequest("invalid location")
		}
		g, tok, err := p.token(r.Context())
		if err != nil {
			return nil, failed(err)
		}
		entries, err := g.list(r.Context(), tok, loc, int(host.Limit(id+".entries")))
		if err != nil {
			return nil, failed(err)
		}
		if entries == nil {
			entries = []Entry{}
		}
		return map[string]any{"entries": entries}, nil
	})

	// POST /import: copy a file of OneDrive or SharePoint into the media
	// library (an upload: rights in the category, size, quota and filters)
	// action: storage.m365.import
	host.Handle("POST", "/import", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Location    string              `json:"location"`
			CategoryID  int64               `json:"category_id"`
			Title       string              `json:"title"`
			Alt         string              `json:"alt"`
			Description string              `json:"description"`
			Download    *bool               `json:"download"`
			Watermark   media.WatermarkSpec `json:"watermark"`
			ACL         []media.Rule        `json:"acl"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		loc, err := parseLocation(in.Location)
		if err != nil || loc.item == "" {
			return nil, apperr.BadRequest("invalid location")
		}
		if in.CategoryID <= 0 {
			return nil, apperr.BadRequest("category_id is required")
		}
		g, tok, err := p.token(r.Context())
		if err != nil {
			return nil, failed(err)
		}
		name, body, err := g.download(r.Context(), tok, loc)
		if err != nil {
			return nil, failed(err)
		}
		defer body.Close()
		// a file larger than the limit of uploads stops at the limit (the
		// media library refuses it)
		limited := io.LimitReader(body, host.Files.MaxBytes()+1)
		md, err := host.Media.Upload(r.Context(), media.UploadInput{CategoryID: in.CategoryID, Name: name, Title: in.Title, Alt: in.Alt,
			Description: in.Description, Download: in.Download, Watermark: in.Watermark, ACL: in.ACL}, limited)
		if err != nil {
			return nil, err
		}
		return h.Created{V: md}, nil
	})

	// POST /export: save a medium in a library or folder (only what one may
	// download; an existing file is never replaced)
	// action: storage.m365.export
	host.Handle("POST", "/export", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			MediaID  int64  `json:"media_id"`
			Location string `json:"location"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		loc, err := parseLocation(in.Location)
		if err != nil || loc.drive == "" {
			return nil, apperr.BadRequest("invalid location")
		}
		d, err := host.Media.Deliver(r.Context(), in.MediaID, media.DeliverInput{Download: true})
		if err != nil {
			return nil, err
		}
		if d.ViewOnly || d.Data == nil {
			return nil, apperr.Forbidden("this medium may only be viewed, not downloaded")
		}
		g, tok, err := p.token(r.Context())
		if err != nil {
			return nil, failed(err)
		}
		name, err := g.upload(r.Context(), tok, loc, d.Name, d.Data, d.Mime)
		if err != nil {
			return nil, failed(err)
		}
		if err := audit.Log(r.Context(), host.DB, id+".export", "media", in.MediaID, nil, map[string]string{"location": in.Location, "name": name}); err != nil {
			return nil, err
		}
		return h.Created{V: map[string]string{"name": name}}, nil
	})

	// GET /status: the redirect address to register and how many are connected
	// action: storage.m365.status
	host.Handle("GET", "/status", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".manage"); err != nil {
			return nil, err
		}
		c, _ := p.connection()
		s := Status{Configured: c != nil, RedirectURL: p.redirectURL()}
		if err := host.DB.QueryRow(r.Context(), `SELECT count(*) FROM plugin_storage_m365_accounts`).Scan(&s.Connected); err != nil {
			return nil, err
		}
		return s, nil
	})

	// POST /test: get a token of the app itself (proves tenant, client id
	// and secret)
	// action: storage.m365.test
	host.Handle("POST", "/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".manage"); err != nil {
			return nil, err
		}
		c, err := p.connected()
		if err != nil {
			return nil, err
		}
		form := url.Values{"grant_type": {"client_credentials"}, "client_id": {c.oauth.ClientID}, "client_secret": {c.oauth.ClientSecret},
			"scope": {strings.TrimSuffix(c.graph.base, "/v1.0") + "/.default"}}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, c.oauth.Endpoint.TokenURL, strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res, err := c.http.Do(req) // #nosec G704 -- the token address of Microsoft Entra (or the test system the administration set)
		if err != nil {
			return nil, apperr.Busy("OneDrive and SharePoint: %s", err.Error())
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, apperr.Conflict("Microsoft Entra refused the app registration (%d): check tenant, client id and secret", res.StatusCode)
		}
		return map[string]bool{"ok": true}, nil
	})
}

// finish takes the answer of Microsoft at /callback: the state must be the
// one of this person's own sign-in (so nobody can connect their account
// to another person's wiki account), used once, in time; the code is
// exchanged with the PKCE verifier. It returns the result for the profile
// ("connected", "denied", "expired", "failed").
func (p *Plugin) finish(r *http.Request, uid int64) (string, error) {
	ctx := r.Context()
	q := r.URL.Query()
	var hash, sealed []byte
	var expires time.Time
	err := p.host.DB.QueryRow(ctx, `DELETE FROM plugin_storage_m365_flows WHERE user_id=$1 RETURNING state_hash, verifier, expires_at`, uid).Scan(&hash, &sealed, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return "expired", nil
	}
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(q.Get("state")))
	if subtle.ConstantTimeCompare(sum[:], hash) != 1 {
		return "failed", nil
	}
	if time.Now().After(expires) {
		return "expired", nil
	}
	if q.Get("error") != "" {
		return "denied", nil
	}
	c, err := p.connected()
	if err != nil {
		return "failed", nil
	}
	verifier, err := p.host.Secrets.Open(sealed, flowAAD(uid))
	if err != nil {
		return "", err
	}
	octx := context.WithValue(ctx, oauth2.HTTPClient, c.http)
	tok, err := c.oauth.Exchange(octx, q.Get("code"), oauth2.VerifierOption(string(verifier)))
	if err != nil || tok.RefreshToken == "" {
		p.host.Log.Warn("OneDrive and SharePoint: the code could not be exchanged", "err", err)
		return "failed", nil
	}
	m, err := c.graph.me(ctx, tok.AccessToken)
	if err != nil {
		p.host.Log.Warn("OneDrive and SharePoint: the account could not be read", "err", err)
		return "failed", nil
	}
	rt, err := p.host.Secrets.Seal([]byte(tok.RefreshToken), accountAAD(uid))
	if err != nil {
		return "", err
	}
	name := m.UPN
	if len(name) > 300 {
		name = name[:300]
	}
	err = pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_storage_m365_accounts(user_id, ms_user_id, account_name, refresh_token) VALUES ($1,$2,$3,$4)
			ON CONFLICT (user_id) DO UPDATE SET ms_user_id=EXCLUDED.ms_user_id, account_name=EXCLUDED.account_name, refresh_token=EXCLUDED.refresh_token, connected_at=now()`,
			uid, m.ID, name, rt); err != nil {
			return err
		}
		return audit.Log(ctx, tx, id+".connect", "user", uid, nil, map[string]string{"account": name})
	})
	if err != nil {
		return "", err
	}
	p.forget(uid)
	p.tmu.Lock()
	p.tokens[uid] = &access{token: tok.AccessToken, expires: tok.Expiry, conn: c}
	p.tmu.Unlock()
	return "connected", nil
}
