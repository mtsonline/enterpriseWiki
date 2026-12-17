package server_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKInbound: an inbound endpoint of an SDK plugin (the example's
// hook). Another system calls it without a session or CSRF header; only a
// request signed with the secret from the settings, with a fresh
// timestamp and not seen before, reaches the plugin, as KIND_SYSTEM and
// without cookies or Authorization. Every refusal is audited with its
// reason; a request the plugin refuses may come again.
func TestSDKInbound(t *testing.T) {
	program := filepath.Join(t.TempDir(), "hello")
	build := exec.Command("go", "build", "-o", program, "./examples/hello")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)

	const secret = "hook-s3cret-example"
	type answer struct {
		Text    string   `json:"text"`
		Event   string   `json:"event"`
		Caller  string   `json:"caller"`
		System  string   `json:"system"`
		Headers []string `json:"headers"`
	}
	sign := func(key, ts string, body []byte) string {
		m := hmac.New(sha256.New, []byte(key))
		m.Write([]byte(ts + "."))
		m.Write(body)
		return hex.EncodeToString(m.Sum(nil))
	}
	// send posts like another system: no session, no CSRF header; a
	// planted cookie and Authorization never count and never arrive
	send := func(body []byte, ts, sig string) (int, answer) {
		t.Helper()
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/example.hello/hook", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Hello-Timestamp", ts)
		req.Header.Set("X-Hello-Signature", sig)
		req.Header.Set("X-Hello-Event", "greeting")
		req.Header.Set("X-Other", "not passed")
		req.Header.Set("Cookie", "ewiki_session=planted")
		req.Header.Set("Authorization", "Bearer planted")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		var a answer
		if res.StatusCode == 200 {
			if err := json.Unmarshal(data, &a); err != nil {
				t.Fatalf("answer %s: %v", data, err)
			}
		}
		return res.StatusCode, a
	}
	refusals := func(reason string) int {
		var n int
		if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'plugin.inbound.refused' AND after->>'reason' = $1`, reason).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	now := func() string { return strconv.FormatInt(time.Now().Unix(), 10) }
	body := []byte(`{"text":"hello from outside"}`)

	// without a secret in the settings nothing passes
	ts := now()
	if code, _ := send(body, ts, sign("", ts, body)); code != 401 || refusals("no_secret") != 1 {
		t.Fatalf("without a secret: %d", code)
	}
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"example.hello": map[string]any{"hook_secret": secret}}}, nil, 200)

	ts = now()
	sig := sign(secret, ts, body)
	code, a := send(body, ts, sig)
	if code != 200 || a.Text != "hello from outside" || a.Event != "greeting" || a.Caller != "KIND_SYSTEM" || a.System != "example.hello.hook" {
		t.Fatalf("a signed request: %d %+v", code, a)
	}
	for _, h := range []string{"Cookie", "Authorization", "X-Other", "X-Hello-Signature"} {
		if slices.Contains(a.Headers, h) {
			t.Errorf("the header %s reached the plugin: %v", h, a.Headers)
		}
	}
	var accepted int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'plugin.inbound' AND after->>'action' = 'example.hello.hook'`).Scan(&accepted); err != nil || accepted != 1 {
		t.Fatalf("accepted requests audited: %d %v", accepted, err)
	}

	// the same request again: a replay
	if code, _ := send(body, ts, sig); code != 401 || refusals("replay") != 1 {
		t.Fatalf("a replay: %d", code)
	}
	// another secret, a changed body, an old timestamp
	ts = now()
	if code, _ := send(body, ts, sign("other", ts, body)); code != 401 {
		t.Fatalf("another secret: %d", code)
	}
	if code, _ := send([]byte(`{"text":"changed"}`), ts, sign(secret, ts, body)); code != 401 || refusals("wrong_signature") != 2 {
		t.Fatalf("a changed body: %d", code)
	}
	old := strconv.FormatInt(time.Now().Add(-10*time.Minute).Unix(), 10)
	if code, _ := send(body, old, sign(secret, old, body)); code != 401 || refusals("old_timestamp") != 1 {
		t.Fatalf("an old timestamp: %d", code)
	}

	// a signed request the schema refuses does not count as seen: the
	// other system may send it again and gets the same answer
	bad := []byte(`{"text":""}`)
	ts = now()
	for range 2 {
		if code, _ := send(bad, ts, sign(secret, ts, bad)); code != 400 {
			t.Fatalf("a signed request against the schema: %d", code)
		}
	}

	// the rate per endpoint
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_inbound_per_minute": 1}}, nil, 200)
	limited := 0
	for i := range 3 {
		b := []byte(`{"text":"n` + strconv.Itoa(i) + `"}`)
		ts := now()
		if code, _ := send(b, ts, sign(secret, ts, b)); code == 429 {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("the rate of the endpoint is not limited")
	}

	// the administration sees the address to enter and what came lately
	var list struct {
		Endpoints []struct {
			Action       string     `json:"action"`
			URL          string     `json:"url"`
			Verification string     `json:"verification"`
			OKAt         *time.Time `json:"ok_at"`
			Refused      int        `json:"refused"`
			Reason       string     `json:"reason"`
		} `json:"endpoints"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/inbound", nil, &list, 200)
	if len(list.Endpoints) != 1 {
		t.Fatalf("endpoints: %+v", list.Endpoints)
	}
	if ep := list.Endpoints[0]; ep.Action != "example.hello.hook" || !strings.HasSuffix(ep.URL, "/api/v1/x/example.hello/hook") ||
		ep.Verification != "hmac_sha256" || ep.OKAt == nil || ep.Refused != 5 || ep.Reason != "old_timestamp" {
		t.Fatalf("the endpoint: %+v", ep)
	}
}
