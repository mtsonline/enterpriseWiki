package chat_teams

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

// The Bot Framework: Teams sends each activity to the bot's messaging
// endpoint with a JWT of the Bot Connector service; the bot answers with
// calls to the service URL of the activity and a token of Microsoft Entra
// (client credentials of the bot's app registration).
//
// An incoming token must (Bot Framework authentication, "Connector to
// Bot"): be signed by a key of the Bot Framework's OpenID metadata whose
// endorsements name the channel msteams, have the issuer
// https://api.botframework.com and the bot's app id as audience, be valid
// now, and its claim serviceurl must equal the service URL of the activity.

const (
	// botIssuer is the issuer of the tokens of the Bot Connector service.
	botIssuer = "https://api.botframework.com"
	// botMetadata is the OpenID metadata of the Bot Framework.
	botMetadata = "https://login.botframework.com/v1/.well-known/openidconfiguration"
	// keysTTL is how long the keys of the Bot Framework are kept.
	keysTTL = 6 * time.Hour
)

// claims are the claims of an incoming token that are checked.
type claims struct {
	ServiceURL string `json:"serviceurl"`
}

// keyring holds the keys of the Bot Framework with their endorsements
// (the channels a key may sign for).
type keyring struct {
	metadata string
	insecure bool // http allowed (a test system only)
	http     *http.Client

	mu      sync.Mutex
	jwksURL string
	endorse map[string][]string // kid -> channels
	set     *oidc.RemoteKeySet
	loaded  time.Time
}

// load reads the metadata and the keys (again after keysTTL).
func (k *keyring) load(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.set != nil && time.Since(k.loaded) < keysTTL {
		return nil
	}
	var meta struct {
		JWKSURI string `json:"jwks_uri"`
	}
	if err := k.getJSON(ctx, k.metadata, &meta); err != nil {
		return fmt.Errorf("OpenID metadata of the Bot Framework: %w", err)
	}
	var jwks struct {
		Keys []struct {
			Kid          string   `json:"kid"`
			Endorsements []string `json:"endorsements"`
		} `json:"keys"`
	}
	if err := k.getJSON(ctx, meta.JWKSURI, &jwks); err != nil {
		return fmt.Errorf("keys of the Bot Framework: %w", err)
	}
	k.endorse = map[string][]string{}
	for _, x := range jwks.Keys {
		k.endorse[x.Kid] = x.Endorsements
	}
	k.jwksURL = meta.JWKSURI
	k.set = oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), k.http), meta.JWKSURI)
	k.loaded = time.Now()
	return nil
}

func (k *keyring) getJSON(ctx context.Context, u string, v any) error {
	if !strings.HasPrefix(u, "https://") && !(k.insecure && strings.HasPrefix(u, "http://")) {
		return fmt.Errorf("address %q is not https", u)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	res, err := k.http.Do(req) // #nosec G704 -- the metadata address of the Bot Framework (or of the tests)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("answered %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(v)
}

// verify checks the token of an incoming activity and returns its claims.
func (k *keyring) verify(ctx context.Context, appID, authorization, serviceURL string) error {
	raw, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok || raw == "" || appID == "" {
		return errors.New("no token")
	}
	if err := k.load(ctx); err != nil {
		return err
	}
	k.mu.Lock()
	set, endorse := k.set, k.endorse
	k.mu.Unlock()
	v := oidc.NewVerifier(botIssuer, set, &oidc.Config{ClientID: appID, SupportedSigningAlgs: []string{oidc.RS256}})
	tok, err := v.Verify(ctx, raw)
	if err != nil {
		return err
	}
	// the key must be endorsed for Teams
	kid, err := keyID(raw)
	if err != nil || !slices.Contains(endorse[kid], "msteams") {
		return errors.New("the key is not endorsed for Microsoft Teams")
	}
	var c claims
	if err := tok.Claims(&c); err != nil {
		return err
	}
	if c.ServiceURL == "" || strings.TrimRight(c.ServiceURL, "/") != strings.TrimRight(serviceURL, "/") {
		return errors.New("the service URL of the activity is not the one of the token")
	}
	return nil
}

// keyID reads the key id from the header of a JWT.
func keyID(raw string) (string, error) {
	head, _, ok := strings.Cut(raw, ".")
	if !ok {
		return "", errors.New("no JWT")
	}
	b, err := base64.RawURLEncoding.DecodeString(head)
	if err != nil {
		return "", err
	}
	var h struct {
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(b, &h); err != nil || h.Kid == "" {
		return "", errors.New("no key id")
	}
	return h.Kid, nil
}

// tokens gets and keeps the bot's own token for the Bot Connector service.
type tokens struct {
	endpoint string // https://login.microsoftonline.com/<tenant>/oauth2/v2.0/token
	appID    string
	secret   string
	http     *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

// get returns a valid token (a new one shortly before the old one ends).
func (t *tokens) get(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" && time.Until(t.expires) > 5*time.Minute {
		return t.token, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {t.appID}, "client_secret": {t.secret},
		"scope": {"https://api.botframework.com/.default"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := t.http.Do(req) // #nosec G704 -- the token endpoint of Microsoft Entra for the configured tenant
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out) != nil || out.AccessToken == "" {
		return "", permanent{fmt.Errorf("Microsoft Entra refused the bot's app id or secret (%d)", res.StatusCode)}
	}
	t.token, t.expires = out.AccessToken, time.Now().Add(time.Duration(out.ExpiresIn)*time.Second)
	return t.token, nil
}

// permanent marks an error that another attempt would not change.
type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }
