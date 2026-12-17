package server_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKChat: a chat service of an SDK plugin (the example's chat). Its
// message arrives at the inbound endpoint hook; the plugin asks for the
// person of the chat account. The wiki names one only for an account a
// person connected (the id the wiki itself got from the service), only
// when exactly one active person has it, and only when the person lets
// the plugin act in chat (their choice, or the administration's trust and
// no "no" of the person). Then the plugin may read for the person, never
// change anything. Outside an inbound endpoint it gets nothing.
func TestSDKChat(t *testing.T) {
	ctx := context.Background()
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"content.read", "content.write"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	const secret = "hook-s3cret-example"
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"example.hello": map[string]any{"hook_secret": secret}}}, nil, 200)
	ids := map[string]int64{}
	for _, n := range []string{"pia", "bo", "cy"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Pw-" + n + "-Passw0rd!xy", "display_name": n}, nil, 201)
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username = $1`, n).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[n] = id
	}
	// the connections as the wiki keeps them after a sign-in at the service
	// (the account id comes from account_url, see TestRealPluginConnection)
	connect := func(who, account string) {
		t.Helper()
		if _, err := e.app.DB.Exec(ctx, `INSERT INTO plugin_connections (plugin_id, name, user_id, account, access) VALUES ('example.hello', 'account', $1, $2, '\x00')`,
			ids[who], account); err != nil {
			t.Fatal(err)
		}
	}
	connect("pia", "sub-pia")
	connect("bo", "sub-shared")
	connect("cy", "sub-shared")
	var team cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &team, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", team.ID), map[string]any{"subject_type": "authenticated", "permissions": 15}, nil, 201)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": team.ID, "type": "core.html", "title": "Holidays", "body": map[string]any{"format": "html", "source": "<p>x</p>"}}, &page, 201)

	type answer struct {
		Chat       string `json:"chat"`
		ChatPerson string `json:"chat_person"`
		Read       string `json:"read"`
		Write      string `json:"write"`
	}
	n := 0
	message := func(account string) answer {
		t.Helper()
		n++
		body, _ := json.Marshal(map[string]any{"text": fmt.Sprintf("message %d", n), "chat_account": account, "page": strconv.FormatInt(page.ID, 10)})
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(ts + "."))
		m.Write(body)
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/example.hello/hook", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Hello-Timestamp", ts)
		req.Header.Set("X-Hello-Signature", hex.EncodeToString(m.Sum(nil)))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		var a answer
		if res.StatusCode != 200 || json.Unmarshal(data, &a) != nil {
			t.Fatalf("hook: %d %s", res.StatusCode, data)
		}
		return a
	}
	// the person did not allow it: nobody
	if a := message("sub-pia"); a.Chat != "NotFound" {
		t.Fatalf("without the person's choice: %+v", a)
	}
	pia := e.client()
	pia.login("pia", "Pw-pia-Passw0rd!xy")
	var mine struct {
		Plugins []struct {
			Plugin string `json:"plugin"`
			Way    string `json:"way"`
			Act    bool   `json:"act"`
		} `json:"plugins"`
	}
	pia.must("GET", "/api/v1/me/acting", nil, &mine, 200)
	if len(mine.Plugins) != 1 || mine.Plugins[0].Way != "chat" || mine.Plugins[0].Act {
		t.Fatalf("pia's plugins: %+v", mine.Plugins)
	}
	pia.must("PUT", "/api/v1/me/acting/example.hello/chat", map[string]any{"act": true}, nil, 204)
	// allowed: the plugin reads for pia, and may change nothing (pia herself
	// may move the page to the trash)
	if a := message("sub-pia"); a.Chat != "OK" || a.ChatPerson != "pia" || a.Read != "Holidays" || a.Write == "OK" || a.Write == "" {
		t.Fatalf("pia in chat: %+v", a)
	}
	var trashed bool
	if err := e.app.DB.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM elements WHERE id = $1`, page.ID).Scan(&trashed); err != nil || trashed {
		t.Fatalf("the page went to the trash through the chat: %v %v", trashed, err)
	}
	if a := message("sub-nobody"); a.Chat != "NotFound" {
		t.Fatalf("an unknown account: %+v", a)
	}
	// trust of the administration: on for those who did not choose, never
	// against a person's "no"
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/options", map[string]any{"chat_trust": true}, nil, 200)
	// an account two people connected (both would let the plugin act):
	// nobody is meant for sure
	if a := message("sub-shared"); a.Chat != "NotFound" {
		t.Fatalf("a shared account: %+v", a)
	}
	if _, err := e.app.DB.Exec(ctx, `DELETE FROM plugin_connections WHERE user_id = $1`, ids["cy"]); err != nil {
		t.Fatal(err)
	}
	if a := message("sub-shared"); a.Chat != "OK" || a.ChatPerson != "bo" {
		t.Fatalf("bo with the trust: %+v", a)
	}
	pia.must("PUT", "/api/v1/me/acting/example.hello/chat", map[string]any{"act": false}, nil, 204)
	if a := message("sub-pia"); a.Chat != "NotFound" {
		t.Fatalf("pia said no: %+v", a)
	}
	// a disabled account: nobody
	if _, err := e.app.DB.Exec(ctx, `UPDATE users SET disabled = true WHERE id = $1`, ids["bo"]); err != nil {
		t.Fatal(err)
	}
	if a := message("sub-shared"); a.Chat != "NotFound" {
		t.Fatalf("a disabled account: %+v", a)
	}
	// outside a message of the chat the plugin learns nothing, not even for
	// the person of the call
	var lookup struct {
		Chat string `json:"chat"`
	}
	pia.must("GET", "/api/v1/x/example.hello/chat-accounts/sub-pia", nil, &lookup, 200)
	if lookup.Chat != "PermissionDenied" {
		t.Fatalf("a lookup in a call of a person: %q", lookup.Chat)
	}
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'plugin.chat.act'`).Scan(&audited); err != nil || audited != 2 {
		t.Fatalf("resolutions audited: %d %v", audited, err)
	}
}
