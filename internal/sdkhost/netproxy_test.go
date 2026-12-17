//go:build linux

package sdkhost

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// proxyClient is what the SDK's Host.HTTPClient builds, with a given
// token and trusted certificates.
func proxyClient(socket, token string, tlsConf *tls.Config) *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "ewiki-proxy", User: url.UserPassword("plugin", token)}),
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
		TLSClientConfig: tlsConf,
	}}
}

// TestNetProxy: the proxy lets a plugin reach only confirmed targets, with
// the token of the run; internal addresses only when allowed, also not
// through a name that points there.
func TestNetProxy(t *testing.T) {
	var sawAuth string
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Proxy-Authorization")
		if r.Method == http.MethodPost {
			// the length of the body as it arrived
			n, _ := io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, strconv.FormatInt(n, 10))
			return
		}
		_, _ = io.WriteString(w, "plain")
	}))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "secure")
	}))
	defer secure.Close()
	plainHost := strings.TrimPrefix(plain.URL, "http://")
	secureHost := strings.TrimPrefix(secure.URL, "https://")
	trust := secure.Client().Transport.(*http.Transport).TLSClientConfig

	start := func(policy Net) (string, func()) {
		socket := filepath.Join(t.TempDir(), "net.sock")
		p, err := startNetProxy(socket, 0o600, "test.bad", "run-token", policy, slog.New(slog.DiscardHandler), nil)
		if err != nil {
			t.Fatal(err)
		}
		return socket, p.close
	}
	get := func(socket, token, u string) (int, string) {
		t.Helper()
		res, err := proxyClient(socket, token, trust).Get(u)
		if err != nil {
			// a refused CONNECT comes back as an error naming the status
			for _, code := range []int{403, 407, 502} {
				if strings.Contains(err.Error(), http.StatusText(code)) {
					return code, ""
				}
			}
			t.Fatalf("%s: %v", u, err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}

	socket, stop := start(Net{Targets: []string{plainHost, secureHost}, AllowInternal: true})
	if code, body := get(socket, "run-token", plain.URL); code != 200 || body != "plain" {
		t.Fatalf("plain HTTP: %d %q", code, body)
	}
	if sawAuth != "" {
		t.Fatal("the proxy passed its token on to the target")
	}
	// security review N8: a body larger than the limit of the head arrives whole
	res, err := proxyClient(socket, "run-token", trust).Post(plain.URL, "application/octet-stream", strings.NewReader(strings.Repeat("x", 200<<10)))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if string(got) != strconv.Itoa(200<<10) {
		t.Fatalf("a body of 200 KB arrived with %s bytes", got)
	}
	if code, body := get(socket, "run-token", secure.URL); code != 200 || body != "secure" {
		t.Fatalf("HTTPS through the tunnel: %d %q", code, body)
	}
	if code, _ := get(socket, "wrong", plain.URL); code != 407 {
		t.Fatalf("wrong token: %d", code)
	}
	if code, _ := get(socket, "wrong", secure.URL); code != 407 {
		t.Fatalf("wrong token, tunnel: %d", code)
	}
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("an unconfirmed target was reached") }))
	defer other.Close()
	if code, _ := get(socket, "run-token", other.URL); code != 403 {
		t.Fatalf("unconfirmed target: %d", code)
	}
	stop()

	// confirmed, but internal and not allowed
	socket, stop = start(Net{Targets: []string{plainHost, secureHost}})
	if code, _ := get(socket, "run-token", plain.URL); code != 403 {
		t.Fatalf("internal address: %d", code)
	}
	if code, _ := get(socket, "run-token", secure.URL); code != 403 {
		t.Fatalf("internal address, tunnel: %d", code)
	}
	stop()
}

// TestNetProxyName: a confirmed name that resolves to an internal address
// is refused (no way into the wiki's network through DNS).
func TestNetProxyName(t *testing.T) {
	p := &netProxy{policy: Net{Targets: []string{"api.example.com"}}, log: slog.New(slog.DiscardHandler),
		resolve: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("10.1.2.3")}, nil },
		dial: func(context.Context, string, string) (net.Conn, error) {
			t.Error("dialled an internal address")
			return nil, net.ErrClosed
		}}
	if _, err := p.connect(context.Background(), "api.example.com:443"); err == nil {
		t.Fatal("a name pointing inside was let through")
	}
	if _, err := p.connect(context.Background(), "api.example.com:8443"); err == nil {
		t.Fatal("another port of a confirmed host was let through")
	}
	for _, bad := range []string{"", "a b:443", "x@api.example.com:443", "api.example.com:0", "api.example.com:99999"} {
		if _, _, err := splitTarget(bad, "443"); err == nil {
			t.Errorf("%q passed as a target", bad)
		}
	}
}

// TestNetProxyFromPlugin: a real plugin in its sandbox reaches a confirmed
// target through Host.HTTPClient, and nothing else.
func TestNetProxyFromPlugin(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello plugin") }))
	defer target.Close()
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer other.Close()
	bin, sum := badPlugin(t, "http")
	p, err := Start(Spec{Sandbox: sandbox(), ID: "test.bad", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"),
		Limits: fast(), Net: Net{Targets: []string{strings.TrimPrefix(target.URL, "http://")}, AllowInternal: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	waitState(t, p, StateRunning)
	fetch := func(u string) map[string]string {
		rec := httptest.NewRecorder()
		if err := p.ForwardHTTP(rec, httptest.NewRequest("GET", "/x?url="+url.QueryEscape(u), nil), Call{Path: "fetch", MaxBody: 1, MaxResponse: 1 << 16}); err != nil {
			t.Fatal(err)
		}
		var out map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %s", u, rec.Body)
		}
		return out
	}
	if out := fetch(target.URL); out["status"] != "200" || out["body"] != "hello plugin" {
		t.Fatalf("confirmed target: %v", out)
	}
	if out := fetch(other.URL); out["status"] != "403" {
		t.Fatalf("unconfirmed target: %v", out)
	}
}

// TestNetProxyConnection: a request with a connection goes in absolute
// form over the socket; the wiki speaks TLS with the service, adds the
// credential (replacing what the plugin sent), removes its own headers,
// and refuses a target that is not confirmed or a connection without a
// credential, saying why.
func TestNetProxyConnection(t *testing.T) {
	var got http.Header
	var gotHost string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, gotHost = r.Header.Clone(), r.Host
		_, _ = io.WriteString(w, "service")
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	var asked []string
	credential := func(_ context.Context, tok, name string, instance bool, h, port string) (*Credential, error) {
		asked = append(asked, fmt.Sprintf("%s|%s|%v|%s:%s", tok, name, instance, h, port))
		switch name {
		case "crm":
			return &Credential{Header: "Authorization", Value: "Bearer secret-of-the-person", Roots: roots}, nil
		case "gone":
			return nil, ErrConnectionExpired
		case "elsewhere":
			return nil, ErrNotAllowedHere
		}
		return nil, ErrNotConnected
	}
	socket := filepath.Join(t.TempDir(), "net.sock")
	p, err := startNetProxy(socket, 0o600, "test.crm", "run-token", Net{Targets: []string{host, "example.com:80"}, AllowInternal: true}, slog.New(slog.DiscardHandler), credential)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	send := func(target, connection string, extra http.Header) *http.Response {
		t.Helper()
		c, err := net.Dial("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		req.Header = extra
		if req.Header == nil {
			req.Header = http.Header{}
		}
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("plugin:run-token")))
		req.Header.Set("Ewiki-Connection", connection)
		req.Header.Set("Ewiki-Call", "call-token")
		if err := req.WriteProxy(c); err != nil {
			t.Fatal(err)
		}
		res, err := http.ReadResponse(bufio.NewReader(c), req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := send(srv.URL+"/me", "crm", http.Header{"Authorization": {"Bearer made-up-by-the-plugin"}, "X-Ok": {"1"}})
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || string(body) != "service" {
		t.Fatalf("with a connection: %d %q", res.StatusCode, body)
	}
	if got.Get("Authorization") != "Bearer secret-of-the-person" || len(got.Values("Authorization")) != 1 || got.Get("X-Ok") != "1" {
		t.Fatalf("the credential of the wiki replaces the plugin's: %v", got)
	}
	for k := range got {
		if l := strings.ToLower(k); strings.HasPrefix(l, "ewiki-") || strings.HasPrefix(l, "proxy-") {
			t.Fatalf("the header %s reached the service", k)
		}
	}
	if gotHost != host {
		t.Fatalf("host %q", gotHost)
	}
	if want := "call-token|crm|false|127.0.0.1:" + strings.Split(host, ":")[1]; len(asked) != 1 || asked[0] != want {
		t.Fatalf("asked %v, want %s", asked, want)
	}
	// no credential: the reason for the plugin, nothing sent
	got = nil
	for name, want := range map[string]string{"none": "not_connected", "gone": "expired", "elsewhere": "refused"} {
		res := send(srv.URL+"/me", name, nil)
		if res.StatusCode/100 != 4 || res.Header.Get("Ewiki-Connection-Status") != want || got != nil {
			t.Fatalf("%s: %d %q", name, res.StatusCode, res.Header.Get("Ewiki-Connection-Status"))
		}
	}
	// a target that is not confirmed: refused before any credential
	asked = nil
	if res := send("https://127.0.0.2:9/x", "crm", nil); res.StatusCode != 403 || len(asked) != 0 {
		t.Fatalf("unconfirmed target: %d %v", res.StatusCode, asked)
	}
	// a certificate the wiki does not trust: no credential sent
	roots = x509.NewCertPool()
	if res := send(srv.URL+"/me", "crm", nil); res.StatusCode != 502 || got != nil {
		t.Fatalf("untrusted certificate: %d", res.StatusCode)
	}
	// plain http only where internal addresses are allowed, to this
	// computer: not to another confirmed target, and no credential is looked for
	asked = nil
	if res := send("http://example.com/x", "crm", nil); res.StatusCode != 403 || len(asked) != 0 {
		t.Fatalf("plain http elsewhere: %d %v", res.StatusCode, asked)
	}
}
