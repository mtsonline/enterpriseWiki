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
	"path"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKChatConfirm: in chat the example plugin may only read for the
// person; for moving a page to the trash it asks the wiki
// (RequestConfirmation) and gets an address. Only the person sees the
// request there; nothing happens before they confirm. Confirmed, the wiki
// carries it out with the person's rights; refused or expired, nothing
// happens. Without the grant chat.request the plugin cannot ask.
func TestSDKChatConfirm(t *testing.T) {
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
	type answer struct {
		Chat       string `json:"chat"`
		Confirm    string `json:"confirm"`
		ConfirmURL string `json:"confirm_url"`
	}
	run := func(t *testing.T, grants []string, check func(e *env, admin, pia *client, message func() answer, page int64)) {
		e := setupWith(t, func(c *config.Config) {
			c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: grants}}
		})
		t.Cleanup(e.app.Instance.SDK.Stop)
		admin := e.client()
		admin.login("admin", adminPW)
		const secret = "hook-s3cret-example"
		admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"example.hello": map[string]any{"hook_secret": secret}}}, nil, 200)
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "pia", "password": "Pw-pia-Passw0rd!xy", "display_name": "Pia"}, nil, 201)
		var uid int64
		if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username = 'pia'`).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := e.app.DB.Exec(ctx, `INSERT INTO plugin_connections (plugin_id, name, user_id, account, access) VALUES ('example.hello', 'account', $1, 'sub-pia', '\x00')`, uid); err != nil {
			t.Fatal(err)
		}
		var team cat
		admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &team, 201)
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", team.ID), map[string]any{"subject_type": "authenticated", "permissions": 15}, nil, 201)
		var page elem
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": team.ID, "type": "core.html", "title": "Holidays", "body": map[string]any{"format": "html", "source": "<p>x</p>"}}, &page, 201)
		pia := e.client()
		pia.login("pia", "Pw-pia-Passw0rd!xy")
		pia.must("PUT", "/api/v1/me/acting/example.hello/chat", map[string]any{"act": true}, nil, 204)
		n := 0
		message := func() answer {
			t.Helper()
			// each message its own (the endpoint refuses a replay)
			n++
			body, _ := json.Marshal(map[string]any{"text": fmt.Sprintf("trash it %d", n), "chat_account": "sub-pia", "page": strconv.FormatInt(page.ID, 10)})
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
		check(e, admin, pia, message, page.ID)
	}

	// without the grant (a short name: the directory of the sockets is short)
	t.Run("n", func(t *testing.T) {
		run(t, []string{"content.read", "content.write"}, func(_ *env, _, _ *client, message func() answer, _ int64) {
			if a := message(); a.Chat != "OK" || a.Confirm != "PermissionDenied" {
				t.Fatalf("asked without chat.request: %+v", a)
			}
		})
	})

	run(t, []string{"content.read", "content.write", "chat.request"}, func(e *env, admin, pia *client, message func() answer, page int64) {
		trashed := func() bool {
			t.Helper()
			var v bool
			if err := e.app.DB.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM elements WHERE id = $1`, page).Scan(&v); err != nil {
				t.Fatal(err)
			}
			return v
		}
		a := message()
		if a.Confirm != "OK" || path.Dir(path.Clean(a.ConfirmURL)) == "" {
			t.Fatalf("asked: %+v", a)
		}
		code := path.Base(a.ConfirmURL)
		if trashed() {
			t.Fatal("the page went to the trash before the person confirmed")
		}
		// only the person sees it, and only by its code
		admin.must("GET", "/api/v1/me/confirmations/"+code, nil, nil, 404)
		pia.must("GET", "/api/v1/me/confirmations/x"+code, nil, nil, 404)
		var c struct {
			Action        string            `json:"action"`
			Method        string            `json:"method"`
			Path          string            `json:"path"`
			Summary       string            `json:"summary"`
			ActionSummary map[string]string `json:"action_summary"`
		}
		pia.must("GET", "/api/v1/me/confirmations/"+code, nil, &c, 200)
		if c.Action != "core.elements.delete" || c.Method != "DELETE" || c.Path != fmt.Sprintf("/api/v1/elements/%d", page) || c.ActionSummary["en"] == "" || c.Summary == "" {
			t.Fatalf("the request: %+v", c)
		}
		var open struct {
			Confirmations []json.RawMessage `json:"confirmations"`
		}
		pia.must("GET", "/api/v1/me/confirmations", nil, &open, 200)
		if len(open.Confirmations) != 1 {
			t.Fatalf("open requests: %d", len(open.Confirmations))
		}
		admin.must("POST", "/api/v1/me/confirmations/"+code+"/confirm", nil, nil, 404)
		// never through a key, not even one of the person that may edit
		var key struct {
			Token string `json:"token"`
		}
		pia.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "write", "permissions": 3}, &key, 201)
		kc := e.client()
		kc.token, kc.csrf = key.Token, false
		for _, way := range []string{"confirm", "refuse"} {
			if got := kc.do("POST", "/api/v1/me/confirmations/"+code+"/"+way, nil, nil); got != 403 {
				t.Errorf("%s with an API key: %d, want 403", way, got)
			}
		}
		var done struct {
			OK     bool `json:"ok"`
			Status int  `json:"status"`
		}
		pia.must("POST", "/api/v1/me/confirmations/"+code+"/confirm", nil, &done, 200)
		if !done.OK || !trashed() {
			t.Fatalf("confirmed: %+v, trashed %v", done, trashed())
		}
		pia.must("POST", "/api/v1/me/confirmations/"+code+"/confirm", nil, nil, 404)
		var audited int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('plugin.chat.request', 'plugin.chat.confirm', 'element.trash')`).Scan(&audited); err != nil || audited != 3 {
			t.Fatalf("audited: %d %v", audited, err)
		}

		// refused: nothing happens
		admin.must("POST", fmt.Sprintf("/api/v1/trash/element/%d/restore", page), nil, nil, 204)
		code = path.Base(message().ConfirmURL)
		pia.must("POST", "/api/v1/me/confirmations/"+code+"/refuse", nil, nil, 204)
		pia.must("POST", "/api/v1/me/confirmations/"+code+"/confirm", nil, nil, 404)
		if trashed() {
			t.Fatal("a refused change happened")
		}

		// expired: nothing happens
		code = path.Base(message().ConfirmURL)
		if _, err := e.app.DB.Exec(ctx, `UPDATE chat_confirmations SET expires_at = now() - interval '1 second' WHERE status = 'pending'`); err != nil {
			t.Fatal(err)
		}
		if err := e.app.Workers.RunOnce(ctx, "chat.confirmations.expire"); err != nil {
			t.Fatal(err)
		}
		pia.must("POST", "/api/v1/me/confirmations/"+code+"/confirm", nil, nil, 404)
		var st string
		if err := e.app.DB.QueryRow(ctx, `SELECT status FROM chat_confirmations ORDER BY id DESC LIMIT 1`).Scan(&st); err != nil || st != "expired" || trashed() {
			t.Fatalf("expired: %q %v", st, err)
		}
	})
}
