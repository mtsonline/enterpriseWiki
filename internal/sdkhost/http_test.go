//go:build linux

package sdkhost

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/metadata"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

func person(name string) *pluginv1.Principal {
	return &pluginv1.Principal{Kind: pluginv1.Principal_KIND_PERSON, Person: &pluginv1.PersonRef{Id: 7, Username: name}}
}

// TestForwardHTTP: a checked request reaches the example plugin's
// http.Handler with the person and the call token; the answer comes back
// with the host's security headers.
func TestForwardHTTP(t *testing.T) {
	bin, sum := helloPlugin(t)
	p, err := Start(Spec{Sandbox: sandbox(), ID: "example.hello", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"), Limits: fast()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	waitState(t, p, StateRunning)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/x/example.hello/greeting", nil)
	if err := p.ForwardHTTP(rec, req, Call{RequestID: "r1", Principal: person("ada"), Path: "greeting", MaxBody: 1024, MaxResponse: 1024}); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"hello":"ada"}` {
		t.Fatalf("answer: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("headers: %v", rec.Header())
	}
	// an unknown route of the plugin: its own 404
	rec = httptest.NewRecorder()
	if err := p.ForwardHTTP(rec, httptest.NewRequest("GET", "/x", nil), Call{Path: "nothing", MaxBody: 1, MaxResponse: 1024}); err != nil || rec.Code != 404 {
		t.Fatalf("unknown route: %v %d", err, rec.Code)
	}
}

// TestForwardHTTPRules: what reaches the plugin and what comes back is
// limited by the contract; a plugin that breaks it gets no answer through.
func TestForwardHTTPRules(t *testing.T) {
	bin, sum := badPlugin(t, "http")
	lim := fast()
	lim.CallTimeout = 500 * time.Millisecond
	p, err := Start(Spec{Sandbox: sandbox(), ID: "test.bad", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"), Limits: lim}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	waitState(t, p, StateRunning)
	call := func(path, body string, max int64, hdr map[string]string) (*httptest.ResponseRecorder, error) {
		req := httptest.NewRequest("POST", "/api/v1/x/test.bad/"+path+"?q=1", strings.NewReader(body))
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		err := p.ForwardHTTP(rec, req, Call{Principal: person("bob"), Path: path, MaxBody: max, MaxResponse: 100 << 10})
		return rec, err
	}

	// only harmless headers and the body reach the plugin
	rec, err := call("echo", "hello", 100, map[string]string{"Cookie": "session=secret", "Authorization": "Bearer secret",
		"X-Forwarded-For": "10.0.0.1", "Accept": "application/json", "Content-Type": "text/plain"})
	if err != nil {
		t.Fatal(err)
	}
	var echo struct {
		Headers map[string]string `json:"headers"`
		Body    string            `json:"body"`
		Token   bool              `json:"token"`
		User    string            `json:"user"`
		Query   string            `json:"query"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &echo); err != nil {
		t.Fatal(err)
	}
	if echo.Body != "hello" || !echo.Token || echo.User != "bob" || echo.Query != "q=1" || len(echo.Headers) != 2 ||
		echo.Headers["Accept"] != "application/json" || strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "10.0.0.1") {
		t.Fatalf("what reached the plugin: %s", rec.Body)
	}
	// a body over the limit is refused before the plugin answers
	if _, err := call("echo", strings.Repeat("x", 101), 100, nil); !IsTooLarge(err) {
		t.Fatalf("too large: %v", err)
	}
	// headers outside the list are dropped
	rec, err = call("setcookie", "", 100, nil)
	if err != nil || rec.Code != 200 || rec.Header().Get("Set-Cookie") != "" {
		t.Fatalf("Set-Cookie: %v %d %v", err, rec.Code, rec.Header())
	}
	// answers that break the contract do not get through
	for path, want := range map[string]string{"location": "Location", "nohead": "no valid head"} {
		rec, err := call(path, "", 100, nil)
		if err == nil || !strings.Contains(err.Error(), want) || AnswerStarted(err) || rec.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%s: %v %v", path, err, rec.Header())
		}
	}
	// an answer over the limit is cut
	if _, err := call("big", "", 100, nil); err == nil || !AnswerStarted(err) || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("big answer: %v", err)
	}
	// a call that takes too long ends with the time per call
	start := time.Now()
	if _, err := call("slow", "", 100, nil); err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("slow: %v after %s", err, time.Since(start))
	}
	// the plugin is still running after all that
	if st := p.Status(); st.State != StateRunning || st.Crashes != 0 {
		t.Fatalf("after the calls: %+v", st)
	}
}

// TestCallToken: a call token stands for the person only while its request
// runs; an unknown token is an error, never the plugin account.
func TestCallToken(t *testing.T) {
	p := &Plugin{spec: Spec{Limits: fast()}}
	p.spec.Limits.CallTokenTTL = time.Minute
	tok, withdraw, err := p.newCallToken(Call{Principal: person("cy"), Site: "main"})
	if err != nil {
		t.Fatal(err)
	}
	in := func(v ...string) context.Context {
		md := metadata.MD{}
		for _, x := range v {
			md.Append(CallTokenHeader, x)
		}
		return metadata.NewIncomingContext(context.Background(), md)
	}
	if pr, site, ok, err := p.CallerOf(in(tok)); err != nil || !ok || pr.GetPerson().GetUsername() != "cy" || site != "main" {
		t.Fatalf("valid token: %v %v %v", pr, ok, err)
	}
	if _, _, ok, err := p.CallerOf(in()); err != nil || ok {
		t.Fatal("no token is not the plugin account")
	}
	if _, _, _, err := p.CallerOf(in("forged")); err == nil {
		t.Fatal("an unknown token was taken")
	}
	if _, _, _, err := p.CallerOf(in(tok, tok)); err == nil {
		t.Fatal("two tokens were taken")
	}
	withdraw()
	if _, _, _, err := p.CallerOf(in(tok)); err == nil {
		t.Fatal("a token outlived its request")
	}
	p.spec.Limits.CallTokenTTL = -time.Second
	old, _, _ := p.newCallToken(Call{Principal: person("cy")})
	if _, _, _, err := p.CallerOf(in(old)); err == nil {
		t.Fatal("an expired token was taken")
	}
}
