package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestRealPluginConnection: an SDK plugin works with a service for a
// person through the person's connection, against a real OAuth 2.0 server
// (Keycloak, tests/auth/start.sh; plan-sdk-verbindungen-technik.md). The
// person agrees on the wiki's page and signs in at Keycloak; the wiki
// exchanges the code with PKCE and keeps the tokens; the plugin's request
// gets the access in the wiki's proxy (it never holds it); an access about
// to end is renewed; a refused grant marks the connection expired; a
// disconnected connection is revoked at the service. A sign-in is used
// once and only by the person who started it.
func TestRealPluginConnection(t *testing.T) {
	k := newKeycloak(t)
	// the example plugin connects to the realm ewiki-conn (its manifest)
	kc := *k
	kc.realm = "ewiki-conn"
	if st := kcStatus(t, k, "GET", "/admin/realms/ewiki-conn"); st == 200 {
		k.call("DELETE", "/admin/realms/ewiki-conn", nil, nil, 204)
	}
	k.call("POST", "/admin/realms", map[string]any{"realm": "ewiki-conn", "enabled": true}, nil, 201)
	t.Cleanup(func() { k.call("DELETE", "/admin/realms/ewiki-conn", nil, nil, 204) })
	pw := randomHex(t, 12)
	kcUser := kc.user("pia", "pia@example.com", pw)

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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Net: []string{"localhost:8180"}, AllowInternal: true}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	if err := e.app.Config.Update(func(c *config.Config) error { c.Server.BaseURL = e.srv.URL; return nil }); err != nil {
		t.Fatal(err)
	}
	secret := randomHex(t, 16)
	kc.call("POST", kc.admin("/clients"), map[string]any{
		"clientId": "wiki", "protocol": "openid-connect", "publicClient": false, "secret": secret,
		"standardFlowEnabled": true, "redirectUris": []string{e.srv.URL + "/api/v1/plugins/connections/callback"},
		"attributes": map[string]string{"pkce.code.challenge.method": "S256"},
	}, nil, 201)

	admin := e.client()
	admin.login("admin", adminPW)
	for _, u := range []string{"pia", "bert"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": "Pw-" + u + "-Passw0rd!xy", "roles": []int64{}}, nil, 201)
	}
	pia, bert := e.client(), e.client()
	pia.login("pia", "Pw-pia-Passw0rd!xy")
	bert.login("bert", "Pw-bert-Passw0rd!xy")

	// before the administration set up the client, nobody can connect
	if st, _ := pia.send("POST", "/api/v1/x/example.hello/account/connect", nil); st != 409 {
		t.Fatalf("connect without a client: %d", st)
	}
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/connections/account/client", map[string]any{"client_id": "wiki", "client_secret": secret}, nil, 204)
	var conns struct {
		Connections []struct {
			Name, Status, ClientID string
			Saved                  bool `json:"client_secret_saved"`
		} `json:"connections"`
	}
	_, raw := admin.raw("/api/v1/admin/plugins/sdk/example.hello/connections", nil)
	if strings.Contains(raw, secret) {
		t.Fatal("the client secret in an answer")
	}
	if err := json.Unmarshal([]byte(raw), &conns); err != nil || len(conns.Connections) != 4 {
		t.Fatalf("the connections of the plugin: %s", raw)
	}

	// the plugin's request without a connection: it learns why
	account := func(c *client) (int, map[string]any) {
		t.Helper()
		return c.rawJSON("GET", "/api/v1/x/example.hello/account", nil)
	}
	if st, out := account(pia); st != 409 || out["connection"] != "not_connected" {
		t.Fatalf("before connecting: %d %v", st, out)
	}

	connect := func() {
		t.Helper()
		var start struct{ URL string }
		pia.must("POST", "/api/v1/x/example.hello/account/connect", nil, &start, 200)
		state, ok := strings.CutPrefix(start.URL, "/app/connect/")
		if !ok {
			t.Fatalf("start: %q", start.URL)
		}
		var info struct {
			Plugin string   `json:"plugin"`
			Scopes []string `json:"scopes"`
			Hosts  []string `json:"hosts"`
		}
		pia.must("GET", "/api/v1/plugins/connections/consent/"+state, nil, &info, 200)
		if info.Plugin != "example.hello" || len(info.Hosts) != 1 || info.Hosts[0] != "localhost:8180" {
			t.Fatalf("consent page: %+v", info)
		}
		// another person cannot use the sign-in of pia
		if st, _ := bert.send("GET", "/api/v1/plugins/connections/consent/"+state, nil); st != 404 {
			t.Fatalf("a sign-in of someone else: %d", st)
		}
		var agree struct{ URL string }
		pia.must("POST", "/api/v1/plugins/connections/consent/"+state, nil, &agree, 200)
		u, _ := url.Parse(agree.URL)
		if q := u.Query(); q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") != state || q.Get("client_id") != "wiki" {
			t.Fatalf("authorize address: %s", agree.URL)
		}
		page, err := pia.http.Get(agree.URL)
		if err != nil {
			t.Fatal(err)
		}
		res := signInAtKeycloak(t, pia.http, page, "pia", pw)
		res.Body.Close()
		if res.Request.URL.Path != "/app/profile" || res.Request.URL.Query().Get("connected") != "account" {
			t.Fatalf("back in the wiki at %s", res.Request.URL)
		}
		// the sign-in is used once
		replay, err := pia.http.Get(e.srv.URL + "/api/v1/plugins/connections/callback?state=" + state + "&code=x")
		if err != nil {
			t.Fatal(err)
		}
		replay.Body.Close()
		if replay.Request.URL.Query().Get("connected") != "" {
			t.Fatal("a sign-in was used twice")
		}
		if st, _ := pia.send("GET", "/api/v1/plugins/connections/consent/"+state, nil); st != 404 {
			t.Fatalf("a used sign-in is still there: %d", st)
		}
	}
	connect()
	if st, out := account(pia); st != 200 || out["account"] != "pia" {
		t.Fatalf("the plugin's request with pia's connection: %d %v", st, out)
	}
	if st, out := account(bert); st != 409 || out["connection"] != "not_connected" {
		t.Fatalf("bert has no connection of pia: %d %v", st, out)
	}
	// the wiki asked the service itself for the fixed id of pia's account
	// (account_url: the user info, field /sub), never the plugin
	var accountID string
	if err := e.app.DB.QueryRow(context.Background(), `SELECT account FROM plugin_connections WHERE plugin_id = 'example.hello' AND name = 'account'`).Scan(&accountID); err != nil || accountID != kcUser {
		t.Fatalf("the id of pia's account: %q %v, want %q", accountID, err, kcUser)
	}
	if _, raw := pia.raw("/api/v1/me/connections", nil); !strings.Contains(raw, `"status":"connected"`) || strings.Contains(raw, "access") {
		t.Fatalf("the profile: %s", raw)
	}
	realLinkPreviews(t, e, admin, pia, bert)

	// an access about to end is renewed first
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE plugin_connections SET expires_at = now() WHERE name = 'account'`); err != nil {
		t.Fatal(err)
	}
	if st, out := account(pia); st != 200 || out["account"] != "pia" {
		t.Fatalf("after renewing: %d %v", st, out)
	}
	var renewed bool
	if err := e.app.DB.QueryRow(t.Context(), `SELECT expires_at > now() FROM plugin_connections WHERE name = 'account'`).Scan(&renewed); err != nil || !renewed {
		t.Fatalf("the access was renewed: %v %v", renewed, err)
	}

	// the service ends the grant: the connection is expired
	k.call("POST", kc.admin("/users/"+kcUser+"/logout"), nil, nil, 204)
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE plugin_connections SET expires_at = now() WHERE name = 'account'`); err != nil {
		t.Fatal(err)
	}
	if st, out := account(pia); st != 409 || out["connection"] != "expired" {
		t.Fatalf("a refused grant: %d %v", st, out)
	}

	// connected again, then disconnected: the service ends the session
	connect()
	var sessions []any
	k.call("GET", kc.admin("/users/"+kcUser+"/sessions"), nil, &sessions, 200)
	if len(sessions) == 0 {
		t.Fatal("no session at the service after connecting")
	}
	pia.must("DELETE", "/api/v1/me/connections/example.hello/account", nil, nil, 204)
	if err := e.app.RunConnectionRevocations(t.Context()); err != nil {
		t.Fatal(err)
	}
	k.call("GET", kc.admin("/users/"+kcUser+"/sessions"), nil, &sessions, 200)
	if len(sessions) != 0 {
		t.Fatalf("the service still has %d sessions after disconnecting", len(sessions))
	}
	var queued int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM plugin_connection_revocations`).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("revocations left: %d %v", queued, err)
	}
	if st, out := account(pia); st != 409 || out["connection"] != "not_connected" {
		t.Fatalf("after disconnecting: %d %v", st, out)
	}

	// a key: entered by the person, never shown again
	pia.must("PUT", "/api/v1/me/connections/example.hello/service-key/key", map[string]any{"key": "key-of-pia-" + secret}, nil, 204)
	if _, raw := pia.raw("/api/v1/me/connections", nil); strings.Contains(raw, "key-of-pia") || !strings.Contains(raw, `"name":"service-key"`) {
		t.Fatalf("the key in an answer, or not listed: %s", raw)
	}
}

// realLinkPreviews: link previews through pia's connection (plan
// plan-sdk-linkvorschau-technik.md). Only for those allowed: pia sees her
// account, bert (no connection) only the link. Stored for all: fetched
// with pia's connection when she saves, then everyone who may read the page
// sees it with its date, also after bert (without a connection) saves; the
// audit names the publication.
func realLinkPreviews(t *testing.T, e *env, admin, pia, bert *client) {
	t.Helper()
	var room idResp
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Previews"}}, &room, 201)
	for _, u := range []string{"pia", "bert"} {
		var id int64
		if err := e.app.DB.QueryRow(t.Context(), `SELECT id FROM users WHERE username = $1`, u).Scan(&id); err != nil {
			t.Fatal(err)
		}
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", room.ID), map[string]any{"subject_type": "user", "subject_id": id, "preset": "editor"}, nil, 201)
	}
	const viewerURL = "http://localhost:8180/realms/ewiki-conn/account/profile"
	const storedURL = "http://localhost:8180/realms/ewiki-conn/account/settings"
	body := htmlBody(`<div data-macro="link-preview" data-params='{"href":"` + viewerURL + `"}'></div>` +
		`<div data-macro="link-preview" data-params='{"href":"` + storedURL + `","mode":"stored"}'></div>`)
	var page struct {
		ID  int64 `json:"id"`
		Rev int   `json:"rev"`
	}
	pia.must("POST", "/api/v1/elements", map[string]any{"category_id": room.ID, "type": "core.html", "title": "Accounts", "body": body}, &page, 201)
	ask := func(c *client, addr string) map[string]any {
		t.Helper()
		var out struct {
			Preview map[string]any `json:"preview"`
		}
		c.must("GET", fmt.Sprintf("/api/v1/link-previews?element=%d&url=%s", page.ID, url.QueryEscape(addr)), nil, &out, 200)
		return out.Preview
	}
	if p := ask(pia, viewerURL); p == nil || p["title"] != "Account pia" || p["status"] != "active" {
		t.Fatalf("pia's preview with her connection: %v", p)
	}
	if p := ask(bert, viewerURL); p != nil {
		t.Fatalf("bert without a connection sees a preview: %v", p)
	}
	// an address no plugin knows: none
	if p := ask(pia, "https://unknown.example.com/x"); p != nil {
		t.Fatalf("a preview of an unknown address: %v", p)
	}
	// the stored one: shown to bert, from pia's connection, with its date
	shown := func() string {
		t.Helper()
		var v struct {
			HTML string `json:"html"`
		}
		bert.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &v, 200)
		return v.HTML
	}
	if h := shown(); !strings.Contains(h, "Account pia") || !strings.Contains(h, "ew-link-preview-date") || !strings.Contains(h, `data-link-preview="`+viewerURL+`"`) {
		t.Fatalf("the page for bert: %s", h)
	}
	var published int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'link_preview.publish' AND entity_id = $1`, page.ID).Scan(&published); err != nil || published != 1 {
		t.Fatalf("the publication in the audit: %d %v", published, err)
	}
	// bert saves (no connection): the stored preview stays pia's
	bert.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"title": "Accounts", "body": body}, nil, 200)
	if h := shown(); !strings.Contains(h, "Account pia") {
		t.Fatalf("after bert saved: %s", h)
	}
}

// kcStatus asks the admin API and returns only the status.
func kcStatus(t *testing.T, k *keycloak, method, path string) int {
	t.Helper()
	req, _ := http.NewRequest(method, k.base+path, nil)
	req.Header.Set("Authorization", "Bearer "+k.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}
