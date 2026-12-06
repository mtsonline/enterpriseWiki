package keys

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/tlsutil"
)

// The driver "openbao": keys in the Transit engine of OpenBao (or Vault).
// A hybrid key of the wiki is two Transit keys, one of type ed25519 and
// one of type mldsa-65; they are made there, are not exportable and sign
// there. The wiki keeps their names (column handle) and the public keys.
//
// Transit signs ML-DSA only with the empty context (OpenBao 2.7), so its
// keys use the algorithm HybridSigV2 (hybrid.go). Every signature is
// checked against the public keys before it is used, so a server that
// answers wrongly never puts a broken seal on evidence.
//
// Safety of the connection: https with the trust list "key store OpenBao"
// (http only to the machine itself), no redirects (the token would follow
// them), answers of at most 1 MiB, a time limit on every call. The token
// lives in memory only; with a token file it is read again when the
// server refuses it, with AppRole the wiki signs in again.

// DriverOpenBao is the name of the driver of OpenBao.
const DriverOpenBao = "openbao"

// TrustOpenBao is the trust list of the servers of OpenBao.
const TrustOpenBao = "core.keys.openbao"

const (
	openBaoTimeout   = 15 * time.Second
	openBaoMaxAnswer = 1 << 20
)

// openBaoHandle names the two Transit keys of one hybrid key.
type openBaoHandle struct {
	Ed25519 string `json:"ed25519"`
	MLDSA   string `json:"ml_dsa_65"`
}

type OpenBaoDriver struct {
	cfg   func() config.OpenBao
	trust func(ctx context.Context) (*x509.CertPool, error)

	mu      sync.Mutex
	token   string
	expires time.Time // zero: no known end (token file)
}

// NewOpenBaoDriver returns the driver of OpenBao. cfg gives the connection
// (secrets.openbao in config.yaml), trust the certificates the server is
// checked against (nil: those of the system).
func NewOpenBaoDriver(cfg func() config.OpenBao, trust func(ctx context.Context) (*x509.CertPool, error)) *OpenBaoDriver {
	return &OpenBaoDriver{cfg: cfg, trust: trust}
}

// CheckTrust reports whether the server is reached and its certificate is
// valid under pool (nil: the certificates of the system); used before a
// change of the trust list takes effect, so a change never cuts the wiki
// off from the keys it signs with.
func (d *OpenBaoDriver) CheckTrust(ctx context.Context, pool *x509.CertPool) error {
	_, err := d.send(ctx, http.MethodGet, "sys/health", "", nil, nil, func(context.Context) (*x509.CertPool, error) { return pool, nil })
	if err != nil {
		return apperr.Conflict("OpenBao would not be trusted with this list, so the change is refused: %s", err.Error())
	}
	return nil
}

func (d *OpenBaoDriver) Name() string { return DriverOpenBao }
func (d *OpenBaoDriver) Algorithm(context.Context) (string, error) {
	return HybridSigV2, nil
}
func (d *OpenBaoDriver) Kept() string { return StoreOpenBao }
func (d *OpenBaoDriver) Drop(int64)   {}

func (d *OpenBaoDriver) Forget() {
	d.mu.Lock()
	d.token, d.expires = "", time.Time{}
	d.mu.Unlock()
}

// Create makes the two Transit keys of k. Their names carry a random part,
// so two wikis on one server never share a key; if the transaction of k
// is rolled back, the keys stay unused in Transit (nothing is lost).
func (d *OpenBaoDriver) Create(ctx context.Context, tx pgx.Tx, k *Stored) ([]byte, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	prefix := d.cfg().KeyPrefix
	if prefix == "" {
		prefix = "ewiki"
	}
	base := prefix + "-" + strconv.FormatInt(k.ID, 10) + "-" + hex.EncodeToString(random)
	h := openBaoHandle{Ed25519: base + "-ed25519", MLDSA: base + "-mldsa65"}
	ed, err := d.makeKey(ctx, h.Ed25519, "ed25519", 32)
	if err != nil {
		return nil, err
	}
	ml, err := d.makeKey(ctx, h.MLDSA, "mldsa-65", 1952)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE keys SET handle=$2 WHERE id=$1`, k.ID, string(raw)); err != nil {
		return nil, err
	}
	return append(ed, ml...), nil
}

// makeKey creates the Transit key name of type typ and returns its public
// key, which must have size bytes. A name that exists already is refused:
// Transit would hand out the existing key.
func (d *OpenBaoDriver) makeKey(ctx context.Context, name, typ string, size int) ([]byte, error) {
	if _, err := d.readKey(ctx, name, typ); err == nil {
		return nil, fmt.Errorf("openbao: the key %s exists already", name)
	} else if !errors.Is(err, errOpenBaoNotFound) {
		return nil, err
	}
	if err := d.call(ctx, http.MethodPost, "keys/"+name, map[string]any{"type": typ, "exportable": false, "allow_plaintext_backup": false}, nil); err != nil {
		return nil, err
	}
	pub, err := d.readKey(ctx, name, typ)
	if err != nil {
		return nil, err
	}
	if len(pub) != size {
		return nil, fmt.Errorf("openbao: the public key of %s has %d bytes, not %d", name, len(pub), size)
	}
	return pub, nil
}

var errOpenBaoNotFound = errors.New("openbao: not found")

// readKey returns the public key of version 1 of the Transit key name,
// after checking its type and that it cannot be exported.
func (d *OpenBaoDriver) readKey(ctx context.Context, name, typ string) ([]byte, error) {
	var out struct {
		Data struct {
			Type          string `json:"type"`
			Exportable    bool   `json:"exportable"`
			LatestVersion int    `json:"latest_version"`
			Keys          map[string]struct {
				PublicKey string `json:"public_key"`
			} `json:"keys"`
		} `json:"data"`
	}
	if err := d.call(ctx, http.MethodGet, "keys/"+name, nil, &out); err != nil {
		return nil, err
	}
	if out.Data.Type != typ || out.Data.Exportable || out.Data.LatestVersion != 1 {
		return nil, fmt.Errorf("openbao: the key %s is of type %q (version %d, exportable %v), not a fresh %s key", name, out.Data.Type, out.Data.LatestVersion, out.Data.Exportable, typ)
	}
	return base64.StdEncoding.DecodeString(out.Data.Keys["1"].PublicKey)
}

func (d *OpenBaoDriver) Signer(ctx context.Context, _ db.Querier, k *Stored) (HybridSigner, error) {
	var h openBaoHandle
	if err := json.Unmarshal([]byte(k.Handle), &h); err != nil || h.Ed25519 == "" || h.MLDSA == "" {
		return nil, fmt.Errorf("keys: %s has no names in OpenBao", k.Ref())
	}
	return &openBaoSigner{d: d, ctx: ctx, h: h, alg: k.Algorithm, public: k.Public}, nil
}

type openBaoSigner struct {
	d      *OpenBaoDriver
	ctx    context.Context
	h      openBaoHandle
	alg    string
	public []byte
}

func (s *openBaoSigner) SignParts(p HybridParts) (HybridSignature, error) {
	if p.MLContext != "" {
		return HybridSignature{}, errors.New("openbao: Transit signs ML-DSA only with the empty context")
	}
	ed, err := s.d.sign(s.ctx, s.h.Ed25519, p.Ed25519)
	if err != nil {
		return HybridSignature{}, err
	}
	ml, err := s.d.sign(s.ctx, s.h.MLDSA, p.MLDSA)
	if err != nil {
		return HybridSignature{}, err
	}
	sig := HybridSignature{Ed25519: ed, MLDSA: ml}
	if !verifyParts(s.public, p, sig) {
		return HybridSignature{}, errors.New("openbao: the server gave a signature that does not verify")
	}
	return sig, nil
}

// sign signs msg with version 1 of the Transit key name.
func (d *OpenBaoDriver) sign(ctx context.Context, name string, msg []byte) ([]byte, error) {
	var out struct {
		Data struct {
			Signature string `json:"signature"`
		} `json:"data"`
	}
	if err := d.call(ctx, http.MethodPost, "sign/"+name, map[string]any{"input": base64.StdEncoding.EncodeToString(msg), "key_version": 1}, &out); err != nil {
		return nil, err
	}
	rest, ok := strings.CutPrefix(out.Data.Signature, "vault:v1:")
	if !ok {
		return nil, fmt.Errorf("openbao: a signature of %s in an unknown form", name)
	}
	return base64.StdEncoding.DecodeString(rest)
}

// call sends a request to the Transit engine (path below its mount) and
// decodes the answer into out (nil: none expected). A refused token is
// replaced once (token file read again, AppRole signed in again).
func (d *OpenBaoDriver) call(ctx context.Context, method, path string, body, out any) error {
	c := d.cfg()
	mount := c.Mount
	if mount == "" {
		mount = "transit"
	}
	for try := 0; ; try++ {
		token, err := d.currentToken(ctx)
		if err != nil {
			return err
		}
		status, err := d.do(ctx, method, mount+"/"+path, token, body, out)
		if status == http.StatusForbidden && try == 0 {
			d.Forget()
			continue
		}
		return err
	}
}

// currentToken returns the token, signing in when there is none or it
// ends within a minute.
func (d *OpenBaoDriver) currentToken(ctx context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.token != "" && (d.expires.IsZero() || time.Until(d.expires) > time.Minute) {
		return d.token, nil
	}
	c := d.cfg()
	if c.TokenFile != "" {
		raw, err := os.ReadFile(c.TokenFile) // #nosec G304 -- path from config.yaml
		if err != nil {
			return "", fmt.Errorf("openbao: token file: %w", err)
		}
		d.token, d.expires = strings.TrimSpace(string(raw)), time.Time{}
		if d.token == "" {
			return "", errors.New("openbao: the token file is empty")
		}
		return d.token, nil
	}
	env := c.SecretIDEnv
	if env == "" {
		env = "EWIKI_OPENBAO_SECRET_ID"
	}
	authMount := c.AuthMount
	if authMount == "" {
		authMount = "approle"
	}
	var out struct {
		Auth struct {
			ClientToken   string `json:"client_token"`
			LeaseDuration int64  `json:"lease_duration"`
		} `json:"auth"`
	}
	if _, err := d.do(ctx, http.MethodPost, "auth/"+authMount+"/login", "", map[string]string{"role_id": c.RoleID, "secret_id": os.Getenv(env)}, &out); err != nil {
		return "", fmt.Errorf("openbao: sign-in with AppRole: %w", err)
	}
	if out.Auth.ClientToken == "" {
		return "", errors.New("openbao: sign-in with AppRole gave no token")
	}
	d.token = out.Auth.ClientToken
	d.expires = time.Time{}
	if out.Auth.LeaseDuration > 0 {
		d.expires = time.Now().Add(time.Duration(out.Auth.LeaseDuration) * time.Second)
	}
	return d.token, nil
}

// do sends one request to /v1/path and returns the status. Answers other
// than 2xx become errors with the messages of the server.
func (d *OpenBaoDriver) do(ctx context.Context, method, path, token string, body, out any) (int, error) {
	return d.send(ctx, method, path, token, body, out, d.trust)
}

// send is do with the certificates to check the server against.
func (d *OpenBaoDriver) send(ctx context.Context, method, path, token string, body, out any, trust func(context.Context) (*x509.CertPool, error)) (int, error) {
	c := d.cfg()
	base, err := url.Parse(c.Address)
	if err != nil || base.Host == "" {
		return 0, errors.New("openbao: no address set (secrets.openbao.address)")
	}
	if base.Scheme != "https" && !(base.Scheme == "http" && config.IsLoopbackHost(base.Hostname())) {
		return 0, errors.New("openbao: the address must use https (http only to the machine itself)")
	}
	client, err := openBaoClient(ctx, base, trust)
	if err != nil {
		return 0, err
	}
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(ctx, openBaoTimeout)
	defer cancel()
	// path: the mount and names checked in config.yaml and names the wiki
	// made; never "..", so a request stays below /v1
	if strings.Contains(path, "..") {
		return 0, fmt.Errorf("openbao: bad path %q", path)
	}
	req, err := http.NewRequestWithContext(ctx, method, base.JoinPath("v1", path).String(), rd) // #nosec G125 -- path checked above
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	if c.Namespace != "" {
		req.Header.Set("X-Vault-Namespace", c.Namespace)
	}
	resp, err := client.Do(req) // #nosec G704 -- the address of the key store from config.yaml
	if err != nil {
		return 0, fmt.Errorf("openbao: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, openBaoMaxAnswer+1))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("openbao: %w", err)
	}
	if len(raw) > openBaoMaxAnswer {
		return resp.StatusCode, errors.New("openbao: the answer is too long")
	}
	if resp.StatusCode == http.StatusNotFound {
		return resp.StatusCode, errOpenBaoNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Errors []string `json:"errors"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := strings.Join(e.Errors, "; ")
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return resp.StatusCode, fmt.Errorf("openbao: %s %s: %d %s", method, path, resp.StatusCode, msg)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("openbao: %s %s: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

// openBaoClient returns an HTTP client for the server: certificates
// checked against trust, no redirects.
func openBaoClient(ctx context.Context, base *url.URL, trust func(context.Context) (*x509.CertPool, error)) (*http.Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // the key store is reached directly, never through a proxy
	if base.Scheme == "https" {
		pool, err := trust(ctx)
		if err != nil {
			return nil, err
		}
		tr.TLSClientConfig = tlsutil.ClientPool(base.Hostname(), pool, false)
	}
	return &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}
