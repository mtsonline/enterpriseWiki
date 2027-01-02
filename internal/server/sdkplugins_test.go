//go:build linux

package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// TestSDKPluginCalls: requests to the SDK example plugin of the
// development mode pass only through the host's checks. The person comes
// along; the plugin's own permission, the schema of the body and the
// limits of an API key are checked by the host, so a refused request
// never reaches the plugin.
func TestSDKPluginCalls(t *testing.T) {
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
	// not started: like a command of the CLI, the first request starts
	// the plugin in this process
	cctx := identity.With(context.Background(), identity.CLI())
	plainUser, err := e.app.Auth.CreateLocalUserUnchecked(cctx, auth.NewUser{Username: "plain", Password: "Plain-Passw0rd!", DisplayName: "Plain"})
	if err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	admin.login("admin", adminPW)
	plain := e.client()
	plain.login("plain", "Plain-Passw0rd!")
	guest := e.client()

	// signed in: the plugin greets the person the host told it about
	var hello map[string]string
	plain.must("GET", "/api/v1/x/example.hello/greeting", nil, &hello, 200)
	if hello["hello"] != "plain" {
		t.Fatalf("greeting: %v", hello)
	}
	guest.must("GET", "/api/v1/x/example.hello/greeting", nil, nil, 401)
	// unknown actions and plugins: the host answers, not the plugin
	admin.must("GET", "/api/v1/x/example.hello/nothing", nil, nil, 404)
	admin.must("POST", "/api/v1/x/example.hello/greeting", nil, nil, 404)
	admin.must("GET", "/api/v1/x/example.other/greeting", nil, nil, 404)
	admin.must("GET", "/api/v1/x/example.hello/greeting?x=1", nil, nil, 400)

	// the plugin's own permission: administrators have it, others not
	var echo map[string]string
	admin.must("POST", "/api/v1/x/example.hello/echo", map[string]string{"text": "hi"}, &echo, 200)
	if echo["text"] != "hi" || echo["by"] != "admin" {
		t.Fatalf("echo: %v", echo)
	}
	plain.must("POST", "/api/v1/x/example.hello/echo", map[string]string{"text": "hi"}, nil, 403)
	// the body is checked against the schema of the manifest
	admin.must("POST", "/api/v1/x/example.hello/echo", map[string]string{"text": ""}, nil, 400)
	admin.must("POST", "/api/v1/x/example.hello/echo", map[string]any{"text": "hi", "more": 1}, nil, 400)
	admin.must("POST", "/api/v1/x/example.hello/echo", nil, nil, 400)

	// the other methods
	var note map[string]string
	admin.must("PUT", "/api/v1/x/example.hello/note", map[string]string{"text": "a"}, &note, 200)
	admin.must("PATCH", "/api/v1/x/example.hello/note", map[string]string{"text": "b"}, &note, 200)
	if note["note"] != "ab" {
		t.Fatalf("note: %v", note)
	}
	admin.must("DELETE", "/api/v1/x/example.hello/note", nil, nil, 204)
	plain.must("DELETE", "/api/v1/x/example.hello/note", nil, nil, 403)

	// an API key of the administrator without allow_admin: exactly its
	// limits hold, also for the plugin's permission
	var key struct {
		Token string `json:"token"`
	}
	admin.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "k", "permissions": 15, "expires_at": time.Now().Add(time.Hour)}, &key, 201)
	kc := e.client()
	kc.token, kc.csrf = key.Token, false
	kc.must("POST", "/api/v1/x/example.hello/echo", map[string]string{"text": "hi"}, nil, 403)

	// a critical action (safety.recent_sign_in): a fresh browser sign-in,
	// never an API key, even one with allow_admin that has the permission
	admin.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "k2", "permissions": 15, "allow_admin": true, "expires_at": time.Now().Add(time.Hour)}, &key, 201)
	ka := e.client()
	ka.token, ka.csrf = key.Token, false
	ka.must("POST", "/api/v1/x/example.hello/echo", map[string]string{"text": "hi"}, nil, 200)
	ka.must("POST", "/api/v1/x/example.hello/forget", nil, nil, 403)
	admin.must("POST", "/api/v1/x/example.hello/forget", nil, nil, 204)
	// a key limited to reading (with allow_admin, so only that limit
	// counts) reads, but changes nothing (security review R1)
	admin.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "k3", "permissions": 1, "allow_admin": true, "expires_at": time.Now().Add(time.Hour)}, &key, 201)
	kr := e.client()
	kr.token, kr.csrf = key.Token, false
	kr.must("GET", "/api/v1/x/example.hello/greeting", nil, nil, 200)
	kr.must("POST", "/api/v1/x/example.hello/echo", map[string]string{"text": "hi"}, nil, 403)
	kr.must("PUT", "/api/v1/x/example.hello/note", map[string]string{"text": "a"}, nil, 403)

	// every call that may change something is audited: declared
	// (safety.changes) or by its method; reading calls are not
	audited := func() int {
		var n int
		if err := e.app.DB.QueryRow(cctx, `SELECT count(*) FROM audit_log WHERE action='plugin.call' AND after->>'plugin'='example.hello'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := audited()
	admin.must("POST", "/api/v1/x/example.hello/echo", map[string]string{"text": "hi"}, nil, 200) // POST, nothing declared
	admin.must("PUT", "/api/v1/x/example.hello/note", map[string]string{"text": "a"}, nil, 200)   // declared
	admin.must("GET", "/api/v1/x/example.hello/greeting", nil, nil, 200)
	if got := audited() - before; got != 2 {
		t.Fatalf("audited calls: %d, want 2", got)
	}

	// settings: checked against the schema of the manifest and by the
	// plugin before they are saved, secrets masked, the plugin reads them
	// and is told about the change
	settings := func(v map[string]any) int {
		return admin.do("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"example.hello": v}}, nil)
	}
	if c := settings(map[string]any{"greeting": "Servus", "api_token": "tok-123456"}); c != 200 {
		t.Fatalf("save settings: %d", c)
	}
	for _, bad := range []map[string]any{{"greeting": 5}, {"unknown": "x"}, {"greeting": "<b>hi</b>"}} {
		if c := settings(bad); c != 400 {
			t.Fatalf("invalid settings %v saved: %d", bad, c)
		}
	}
	var view struct {
		Config struct {
			PluginSettings map[string]map[string]any `json:"plugin_settings"`
		} `json:"config"`
	}
	admin.must("GET", "/api/v1/admin/settings", nil, &view, 200)
	if got := view.Config.PluginSettings["example.hello"]; got["greeting"] != "Servus" || got["api_token"] != "********" {
		t.Fatalf("stored settings: %v", got)
	}
	// the masked secret keeps its value
	if c := settings(map[string]any{"greeting": "Hallo", "api_token": "********"}); c != 200 {
		t.Fatalf("save with a masked secret: %d", c)
	}
	if v := e.app.Config.Get().Settings["example.hello"]["api_token"]; v != "tok-123456" {
		t.Fatalf("secret after saving it masked: %v", v)
	}
	var greet map[string]any
	plain.must("GET", "/api/v1/x/example.hello/greeting", nil, &greet, 200)
	if greet["greeting"] != "Hallo" || greet["settings_changes"] == nil {
		t.Fatalf("the plugin does not see its settings: %v", greet)
	}

	// a permission on a category: checked by the host on the category of
	// the request; what the person cannot see is 404; the plugin asks the
	// host about another permission on the same category
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Summaries"}}, &c, 201)
	summary := fmt.Sprintf("/api/v1/x/example.hello/categories/%d/summary", c.ID)
	var sum map[string]any
	admin.must("GET", summary, nil, &sum, 200)
	if sum["may_edit"] != true {
		t.Fatalf("admin summary: %v", sum)
	}
	plain.must("GET", summary, nil, nil, 404)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": plainUser.ID, "permissions": 1}, nil, 201)
	plain.must("GET", summary, nil, nil, 403) // sees the category, lacks the permission
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": plainUser.ID, "permissions": 1,
		"actions": []string{"example.hello.summary"}}, nil, 201)
	plain.must("GET", summary, nil, &sum, 200)
	if sum["may_edit"] != false {
		t.Fatalf("a reader may edit, says the host: %v", sum)
	}
	admin.must("GET", "/api/v1/x/example.hello/categories/abc/summary", nil, nil, 400)
	admin.must("GET", fmt.Sprintf("%s?category=%d", summary, c.ID), nil, nil, 400) // no query: the action declares none

	// on an element: what the person cannot see is 404 like every element
	var el, hidden elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Seen", "body": htmlBody("<p>x</p>")}, &el, 201)
	var other cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Hidden"}}, &other, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": other.ID, "type": "core.html", "title": "Hidden", "body": htmlBody("<p>x</p>")}, &hidden, 201)
	elSummary := func(id int64) string { return fmt.Sprintf("/api/v1/x/example.hello/elements/%d/summary", id) }
	admin.must("GET", elSummary(el.ID), nil, &sum, 200)
	if sum["may_edit"] != true {
		t.Fatalf("admin element summary: %v", sum)
	}
	plain.must("GET", elSummary(el.ID), nil, &sum, 200)
	if sum["may_edit"] != false {
		t.Fatalf("a reader may edit the element, says the host: %v", sum)
	}
	plain.must("GET", elSummary(hidden.ID), nil, nil, 404)
	var seen cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Seen only"}}, &seen, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", seen.ID), map[string]any{"subject_type": "user", "subject_id": plainUser.ID, "permissions": 1}, nil, 201)
	var seenEl elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": seen.ID, "type": "core.html", "title": "Seen only", "body": htmlBody("<p>x</p>")}, &seenEl, 201)
	plain.must("GET", elSummary(seenEl.ID), nil, nil, 403) // sees the element, lacks the permission
	plain.must("GET", elSummary(999999999), nil, nil, 404)

	// the list shows it running, confined
	var list struct {
		Plugins []struct {
			ID     string `json:"id"`
			Status struct {
				State   string `json:"state"`
				Sandbox string `json:"sandbox"`
			} `json:"status"`
		} `json:"plugins"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk", nil, &list, 200)
	if len(list.Plugins) != 1 || list.Plugins[0].Status.State != "running" || list.Plugins[0].Status.Sandbox == "off" {
		t.Fatalf("list: %+v", list)
	}
}

// TestSDKPluginDatabase: the example plugin with its own database keeps
// its notes in its own schema (made by the wiki, its migration run before
// the start), through the wiki's socket; the notes outlive the process.
// The plugin's role reaches nothing of the wiki.
func TestSDKPluginDatabase(t *testing.T) {
	program := filepath.Join(t.TempDir(), "notes")
	build := exec.Command("go", "build", "-o", program, "./examples/notes")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/notes/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"audit.write", "notify.send", "mail.send", "content.read", "users.read", "emails.read"}}}
	})
	cctx := identity.With(context.Background(), identity.CLI())
	// the plugin's role belongs to the whole database server: dropped at
	// the end, once the plugin has stopped
	t.Cleanup(func() {
		e.app.Instance.SDK.Stop()
		if err := db.ResetForTests(context.Background(), e.app.Instance.Shared); err != nil {
			t.Error(err)
		}
	})
	plainUser, err := e.app.Auth.CreateLocalUserUnchecked(cctx, auth.NewUser{Username: "plain", Password: "Plain-Passw0rd!", DisplayName: "Plain"})
	if err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	admin.login("admin", adminPW)
	plain := e.client()
	plain.login("plain", "Plain-Passw0rd!")

	var made struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/x/example.notes/notes", map[string]string{"text": "kept"}, &made, 201)
	plain.must("POST", "/api/v1/x/example.notes/notes", map[string]string{"text": "x"}, nil, 403)
	admin.must("POST", "/api/v1/x/example.notes/notes", map[string]string{"text": ""}, nil, 400)

	// the plugin's role and database
	var role string
	if err := e.app.Instance.Shared.QueryRow(cctx, `SELECT role_name FROM sdk_plugin_db WHERE plugin_id = 'example.notes'`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	// in its own database: role, database and schema share the name
	pcfg, err := pgx.ParseConfig(e.app.Config.Get().Database.URL)
	if err != nil {
		t.Fatal(err)
	}
	pcfg.Database = role
	pdb, err := pgx.ConnectConfig(cctx, pcfg)
	if err != nil {
		t.Fatal(err)
	}
	var text, author, owner string
	err = pdb.QueryRow(cctx, fmt.Sprintf(`SELECT text, author, (SELECT tableowner FROM pg_tables WHERE schemaname = '%s' AND tablename = 'notes')
		FROM %s.notes WHERE id = $1`, role, role), made.ID).Scan(&text, &author, &owner)
	_ = pdb.Close(cctx)
	if err != nil {
		t.Fatal(err)
	}
	if text != "kept" || author != "admin" || owner != role {
		t.Fatalf("stored %q by %q, owner %q", text, author, owner)
	}
	var reach bool
	if err := e.app.Instance.Shared.QueryRow(cctx, `SELECT has_table_privilege($1, 'public.users', 'SELECT') OR has_table_privilege($1, 'public.sdk_plugin_db', 'SELECT')`, role).Scan(&reach); err != nil || reach {
		t.Fatalf("the plugin's role reaches the wiki's tables: %v %v", reach, err)
	}

	// a new process finds the notes
	var pid int
	for _, p := range e.app.Instance.SDK.List() {
		if p.ID == "example.notes" && p.Status != nil {
			pid = p.Status.PID
			if !p.Database {
				t.Fatal("the administration does not show the database")
			}
		}
	}
	if pid == 0 {
		t.Fatal("the plugin does not run")
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	// running again in a new process (5xx answers would fail the test)
	deadline := time.Now().Add(30 * time.Second)
	for running := false; !running; {
		for _, p := range e.app.Instance.SDK.List() {
			running = running || (p.ID == "example.notes" && p.Status != nil && p.Status.State == "running" && p.Status.PID != pid)
		}
		if time.Now().After(deadline) {
			t.Fatal("the plugin did not come back")
		}
		time.Sleep(50 * time.Millisecond)
	}
	var list struct {
		Notes []struct {
			ID   int64  `json:"id"`
			Text string `json:"text"`
		} `json:"notes"`
	}
	admin.must("GET", "/api/v1/x/example.notes/notes", nil, &list, 200)
	if len(list.Notes) != 1 || list.Notes[0].Text != "kept" {
		t.Fatalf("after the restart: %+v", list)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/x/example.notes/notes/%d", made.ID), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("/api/v1/x/example.notes/notes/%d", made.ID), nil, nil, 404)

	// the audit entries came through the plugin's outbox, written in the
	// same transaction as the note, taken over exactly once by the wiki
	deadline = time.Now().Add(20 * time.Second)
	for {
		var adds, deletes int
		if err := e.app.DB.QueryRow(cctx, `SELECT count(*) FILTER (WHERE action = 'example.notes.note.add'), count(*) FILTER (WHERE action = 'example.notes.note.delete')
			FROM audit_log WHERE after->>'plugin' = 'example.notes' AND via = 'plugin' AND entity_id = $1`, made.ID).Scan(&adds, &deletes); err != nil {
			t.Fatal(err)
		}
		if adds == 1 && deletes == 1 {
			break
		}
		if adds > 1 || deletes > 1 || time.Now().After(deadline) {
			t.Fatalf("audit entries of the outbox: %d added, %d deleted", adds, deletes)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// they name the plugin's own account, never a person
	var asPerson, asPlugin int
	if err := e.app.DB.QueryRow(cctx, `SELECT count(*) FILTER (WHERE u.kind IS DISTINCT FROM 'plugin'),
		count(*) FILTER (WHERE u.kind = 'plugin' AND u.subject = 'example.notes' AND a.actor = 'example.notes@plugin')
		FROM audit_log a LEFT JOIN users u ON u.id = a.user_id WHERE a.action LIKE 'example.notes.%'`).Scan(&asPerson, &asPlugin); err != nil || asPerson != 0 || asPlugin != 2 {
		t.Fatalf("outbox entries: %d as a person, %d as the plugin's account, %v", asPerson, asPlugin, err)
	}

	// an administrator looks after failed entries: here the two done audit
	// entries, set to failed as after a long outage
	pdb, err = pgx.ConnectConfig(cctx, pcfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pdb.Close(context.Background()) }()
	if _, err := pdb.Exec(cctx, `UPDATE ewiki_outbox.entries SET state = 'failed', last_error = 'the site was away' WHERE kind = 'audit'`); err != nil {
		t.Fatal(err)
	}
	type view struct {
		Open, Failed int
		Entries      []struct {
			UID   string `json:"uid"`
			Error string `json:"error"`
		} `json:"entries"`
	}
	var v view
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.notes/outbox", nil, &v, 200)
	if v.Failed != 2 || len(v.Entries) != 2 || v.Entries[0].Error != "the site was away" {
		t.Fatalf("failed entries %+v", v)
	}
	plain.must("GET", "/api/v1/admin/plugins/sdk/example.notes/outbox", nil, nil, 403)
	plain.must("POST", "/api/v1/admin/plugins/sdk/example.notes/outbox/"+v.Entries[0].UID+"/retry", nil, nil, 403)
	plain.must("DELETE", "/api/v1/admin/plugins/sdk/example.notes/outbox/"+v.Entries[0].UID, nil, nil, 403)
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.notes/outbox?state=done", nil, nil, 400)
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.none/outbox", nil, nil, 404)
	admin.must("POST", "/api/v1/admin/plugins/sdk/example.notes/outbox/not-a-uid/retry", nil, nil, 404)

	// tried again: the wiki took it over before, so it is not written twice
	admin.must("POST", "/api/v1/admin/plugins/sdk/example.notes/outbox/"+v.Entries[0].UID+"/retry", nil, nil, 200)
	admin.must("POST", "/api/v1/admin/plugins/sdk/example.notes/outbox/"+v.Entries[0].UID+"/retry", nil, nil, 404)
	deadline = time.Now().Add(20 * time.Second)
	for {
		admin.must("GET", "/api/v1/admin/plugins/sdk/example.notes/outbox?state=open", nil, &v, 200)
		if v.Open == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the retried entry was not taken over: %+v", v)
		}
		time.Sleep(100 * time.Millisecond)
	}
	var total int
	if err := e.app.DB.QueryRow(cctx, `SELECT count(*) FROM audit_log WHERE after->>'plugin' = 'example.notes' AND via = 'plugin'`).Scan(&total); err != nil || total != 2 {
		t.Fatalf("audit entries after the retry: %d %v", total, err)
	}

	// discarded: gone from the outbox, its content kept in the audit log
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.notes/outbox", nil, &v, 200)
	if v.Failed != 1 || len(v.Entries) != 1 {
		t.Fatalf("left %+v", v)
	}
	admin.must("DELETE", "/api/v1/admin/plugins/sdk/example.notes/outbox/"+v.Entries[0].UID, nil, nil, 204)
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.notes/outbox", nil, &v, 200)
	if v.Failed != 0 {
		t.Fatalf("after discarding %+v", v)
	}

	// a note for someone notifies that person through the outbox: the
	// plugin's kind from its manifest, the plugin's account as sender
	admin.must("POST", "/api/v1/x/example.notes/notes", map[string]any{"text": "Read this", "for": []int64{plainUser.ID}}, nil, 201)
	inbox := func(title string) int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(cctx, `SELECT count(*) FROM notifications WHERE user_id = $1 AND kind = 'example.notes.for_you' AND title = $2
			AND actor_id = (SELECT id FROM users WHERE kind = 'plugin' AND subject = 'example.notes')`,
			plainUser.ID, title).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %s", what)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	waitFor("the notification of the note", func() bool { return inbox("A note for you") == 1 })
	var prefs struct {
		Kinds []string                     `json:"kinds"`
		Texts map[string]map[string]string `json:"texts"`
	}
	plain.must("GET", "/api/v1/me/notifications", nil, &prefs, 200)
	if !slices.Contains(prefs.Kinds, "example.notes.for_you") || prefs.Texts["example.notes.for_you"]["de"] != "Eine Notiz des Beispiel-Plugins für Sie" {
		t.Fatalf("the plugin's kind in the profile: %+v", prefs)
	}

	// about an object of the wiki: only to people who may see it
	var open, shut struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Shut"}}, &shut, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	closed(t, admin, shut.ID)
	if _, err := pdb.Exec(cctx, `SET ROLE `+pgx.Identifier{role}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		title string
		id    int64
	}{{"About the open one", open.ID}, {"About the shut one", shut.ID}} {
		if _, err := pdb.Exec(cctx, `SELECT ewiki_outbox.notify('main', 'example.notes.for_you', ARRAY[$1::bigint], NULL, jsonb_build_object('en', $2::text), '{"en": ""}', NULL, 'category', $3)`,
			plainUser.ID, c.title, c.id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pdb.Exec(cctx, `RESET ROLE`); err != nil {
		t.Fatal(err)
	}
	waitFor("both entries taken over", func() bool {
		var open int
		if err := pdb.QueryRow(cctx, `SELECT count(*) FROM ewiki_outbox.entries WHERE state <> 'done'`).Scan(&open); err != nil {
			t.Fatal(err)
		}
		return open == 0
	})
	if inbox("About the open one") != 1 || inbox("About the shut one") != 0 {
		t.Fatalf("notifications about categories: open %d, shut %d", inbox("About the open one"), inbox("About the shut one"))
	}

	// more recipients than allowed: the entry fails at once, nobody is
	// notified, and an administrator sees why
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_notify_recipients": 1}}, nil, 200)
	var me struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	admin.must("GET", "/api/v1/auth/me", nil, &me, 200)
	admin.must("POST", "/api/v1/x/example.notes/notes", map[string]any{"text": "Too many", "for": []int64{plainUser.ID, me.User.ID}}, nil, 201)
	waitFor("the entry with too many recipients to fail", func() bool {
		admin.must("GET", "/api/v1/admin/plugins/sdk/example.notes/outbox", nil, &v, 200)
		return v.Failed == 1
	})
	if !strings.Contains(v.Entries[0].Error, "core.plugins.sdk_notify_recipients") || inbox("A note for you") != 1 {
		t.Fatalf("too many recipients: %+v, %d in the inbox", v, inbox("A note for you"))
	}
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_notify_recipients": nil}}, nil, 200)

	// by e-mail: one message per person of the wiki, through the wiki's queue
	c := &capture{}
	e.app.Mail.SetTransport(c)
	var mailed struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "mailed", "password": "Passw0rd!Passw0rd", "display_name": "Mailed",
		"email": "mailed@example.com"}, &mailed, 201)
	admin.must("POST", "/api/v1/x/example.notes/notes", map[string]any{"text": "By mail", "for": []int64{mailed.ID}, "mail": true}, nil, 201)
	waitFor("the e-mail of the note", func() bool {
		e.flushMail(t)
		return c.find("mailed@example.com", "Subject: A note for you")
	})
	if !c.find("mailed@example.com", "By mail") {
		t.Fatalf("the text of the note: %+v", c.msgs)
	}

	// other addresses, HTML and attachments only after the administrator
	// allowed them for the plugin
	extra := map[string]any{"text": "Outside", "for": []int64{mailed.ID}, "mail": true, "mail_to": []string{"guest@example.org"}}
	admin.must("POST", "/api/v1/x/example.notes/notes", extra, nil, 403)
	admin.must("POST", "/api/v1/x/example.notes/notes", map[string]any{"text": "Styled", "for": []int64{mailed.ID}, "mail": true, "mail_html": true}, nil, 403)
	admin.must("POST", "/api/v1/x/example.notes/notes", map[string]any{"text": "Filed", "for": []int64{mailed.ID}, "mail": true, "mail_attach": true}, nil, 403)
	plain.must("PUT", "/api/v1/admin/plugins/sdk/example.notes/options", map[string]bool{"mail_external": true}, nil, 403)
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.none/options", map[string]bool{"mail_external": true}, nil, 404)
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.notes/options", map[string]bool{"mail_external": true, "mail_html": true, "mail_attachments": true}, nil, 200)
	var opts map[string]bool
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.notes/options", nil, &opts, 200)
	if !opts["mail_external"] || !opts["mail_html"] || !opts["mail_attachments"] {
		t.Fatalf("options %v", opts)
	}
	extra["mail_html"], extra["mail_attach"], extra["mail_picture"] = true, true, true
	admin.must("POST", "/api/v1/x/example.notes/notes", extra, nil, 201)
	waitFor("the e-mail to the other address", func() bool {
		e.flushMail(t)
		return c.find("guest@example.org", "Content-Disposition: attachment; filename=note.txt")
	})
	if !c.find("guest@example.org", "<b>A note:</b> Outside") || c.find("guest@example.org", "mailed@example.com") {
		t.Fatalf("the e-mail to the other address: %+v", c.msgs)
	}
	// the picture: a part of the message, shown in the HTML, nothing loaded
	// from elsewhere; the queue keeps each file once, the message its hash
	if !c.find("guest@example.org", "Content-ID: <dot@notes.example.com>") || !c.find("guest@example.org", `src="cid:dot@notes.example.com"`) {
		t.Fatalf("the picture of the e-mail: %d messages", c.count())
	}
	// the preview text: hidden at the start of the HTML part
	if !c.find("guest@example.org", `aria-hidden="true">A note for you</div>`) {
		t.Fatalf("the preview text of the e-mail: %d messages", c.count())
	}
	var byHash, blobs int
	if err := e.app.DB.QueryRow(cctx, `SELECT count(*) FILTER (WHERE a ? 'hash' AND NOT a ? 'data'), (SELECT count(*) FROM mail_blobs)
		FROM mail_outbox o, jsonb_array_elements(o.attachments) a WHERE o.source = 'example.notes'`).Scan(&byHash, &blobs); err != nil || byHash == 0 || blobs < 2 {
		t.Fatalf("the files of the queue: %d by hash, %d kept: %v", byHash, blobs, err)
	}
	var optLogged int
	if err := e.app.DB.QueryRow(cctx, `SELECT count(*) FROM audit_log WHERE action = 'plugin.sdk.options' AND after->>'plugin' = 'example.notes'`).Scan(&optLogged); err != nil || optLogged != 1 {
		t.Fatalf("audit of the options: %d %v", optLogged, err)
	}
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.notes/options", map[string]bool{}, nil, 200)

	// events: the plugin counts each change of a page exactly once
	// (core.element.*), delivered over its stream and acknowledged
	var page struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Counted", "body": htmlBody("<p>One</p>")}, &page, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"lang": "en", "title": "Counted", "body": htmlBody("<p>Two</p>"), "base_rev": 1}, nil, 200)
	var counted struct {
		Changes   int    `json:"changes"`
		LastEvent string `json:"last_event"`
	}
	waitFor("the plugin to count the changes", func() bool {
		admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/changes/%d", page.ID), nil, &counted, 200)
		return counted.Changes >= 2
	})
	if counted.Changes != 2 || counted.LastEvent != "core.element.updated" {
		t.Fatalf("counted %+v", counted)
	}
	waitFor("the events to be acknowledged", func() bool {
		var left int
		if err := e.app.Instance.Shared.QueryRow(cctx, `SELECT count(*) FROM sdk_events WHERE plugin_id = 'example.notes'`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		return left == 0
	})

	// a plugin that cannot handle events: after the attempts the event is
	// failed and waits for an administrator, who delivers it again or
	// discards it
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.event_max_attempts": 1}}, nil, 200)
	admin.must("PUT", "/api/v1/x/example.notes/changes/paused", map[string]any{"paused": true}, nil, 204)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"lang": "en", "title": "Counted", "body": htmlBody("<p>Three</p>"), "base_rev": 2}, nil, 200)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"lang": "en", "title": "Counted", "body": htmlBody("<p>Four</p>"), "base_rev": 3}, nil, 200)
	type eventsView struct {
		Open, Failed int
		Entries      []struct {
			ID    int64  `json:"id"`
			Type  string `json:"type"`
			Error string `json:"error"`
		} `json:"entries"`
	}
	var ev eventsView
	waitFor("the first event to fail", func() bool {
		admin.must("GET", "/api/v1/admin/plugins/sdk/example.notes/events", nil, &ev, 200)
		return ev.Failed >= 1
	})
	if ev.Entries[0].Error != "counting is paused" {
		t.Fatalf("failed events %+v", ev)
	}
	plain.must("GET", "/api/v1/admin/plugins/sdk/example.notes/events", nil, nil, 403)
	plain.must("POST", fmt.Sprintf("/api/v1/admin/plugins/sdk/example.notes/events/%d/retry", ev.Entries[0].ID), nil, nil, 403)
	admin.must("POST", fmt.Sprintf("/api/v1/admin/plugins/sdk/example.other/events/%d/retry", ev.Entries[0].ID), nil, nil, 404)
	admin.must("POST", "/api/v1/admin/plugins/sdk/example.notes/events/x/retry", nil, nil, 404)
	// both fail (the second waited for the first: the same page)
	waitFor("both events to fail", func() bool {
		admin.must("GET", "/api/v1/admin/plugins/sdk/example.notes/events", nil, &ev, 200)
		return ev.Failed == 2
	})
	admin.must("PUT", "/api/v1/x/example.notes/changes/paused", map[string]any{"paused": false}, nil, 204)
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.event_max_attempts": nil}}, nil, 200)
	newer, older := ev.Entries[0], ev.Entries[1]
	admin.must("POST", fmt.Sprintf("/api/v1/admin/plugins/sdk/example.notes/events/%d/retry", older.ID), nil, nil, 204)
	admin.must("POST", fmt.Sprintf("/api/v1/admin/plugins/sdk/example.notes/events/%d/retry", older.ID), nil, nil, 404)
	waitFor("the retried event to be counted", func() bool {
		admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/changes/%d", page.ID), nil, &counted, 200)
		return counted.Changes == 3
	})
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/plugins/sdk/example.notes/events/%d", newer.ID), nil, nil, 204)
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.notes/events", nil, &ev, 200)
	if ev.Failed != 0 || ev.Open != 0 {
		t.Fatalf("after retry and discard %+v", ev)
	}
	var logged int
	if err := e.app.DB.QueryRow(cctx, `SELECT count(*) FROM audit_log WHERE action IN ('plugin.events.retry', 'plugin.events.discard') AND after->>'plugin' = 'example.notes'`).Scan(&logged); err != nil || logged != 2 {
		t.Fatalf("audit of the administrator: %d %v", logged, err)
	}
	var kept, retried int
	if err := e.app.DB.QueryRow(cctx, `SELECT count(*) FILTER (WHERE action = 'plugin.outbox.discard' AND after->'body'->>'action' LIKE 'example.notes.note.%'),
		count(*) FILTER (WHERE action = 'plugin.outbox.retry') FROM audit_log WHERE after->>'plugin' = 'example.notes' AND user_id IS NOT NULL`).Scan(&kept, &retried); err != nil || kept != 1 || retried != 1 {
		t.Fatalf("audit of the administrator: %d discarded, %d retried, %v", kept, retried, err)
	}
}
