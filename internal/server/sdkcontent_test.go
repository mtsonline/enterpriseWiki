package server_test

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// TestSDKContent: an SDK plugin (the example notes) reads pages and
// categories through the Content service with exactly the rights of the
// person who asks: a page or category they may not view answers like one
// that does not exist, lists hold only what they may view, and the
// subcategories only when asked for.
func TestSDKContent(t *testing.T) {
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest,
			Grants: []string{"audit.write", "notify.send", "mail.send", "content.read", "users.read"}}}
	})
	t.Cleanup(func() {
		e.app.Instance.SDK.Stop()
		if err := db.ResetForTests(context.Background(), e.app.Instance.Shared); err != nil {
			t.Error(err)
		}
	})
	admin := e.client()
	admin.login("admin", adminPW)
	var role, alice, open, sub, closed, page, deep, secret idResp
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Note takers", "permissions": []string{"example.notes.use"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "alice", "password": "Pw-alice-Passw0rd!x", "roles": []int64{role.ID}}, &alice, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Sub"}, "parent_id": open.ID}, &sub, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": alice.ID, "preset": "reader"}, nil, 201)
	// properties: one for every reader, one only for a role she lacks
	var controllers idResp
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Controllers"}, &controllers, 201)
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": open.ID, "key": "budget", "type": "integer", "labels": map[string]string{"en": "Budget"}}, nil, 201)
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": open.ID, "key": "secret", "type": "text", "labels": map[string]string{"en": "Secret"},
		"view_subjects": []map[string]any{{"type": "role", "id": controllers.ID}}}, nil, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "lang": "en", "title": "Plan", "body": htmlBody("<p>The plan</p>"),
		"fields": map[string]any{"core.properties": map[string]any{"values": map[string]any{"budget": 300, "secret": "Hidden value"}}}}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": sub.ID, "type": "core.html", "lang": "en", "title": "Detail", "body": htmlBody("<p>x</p>")}, &deep, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "lang": "en", "title": "Secret", "body": htmlBody("<p>x</p>")}, &secret, 201)
	user := e.client()
	user.login("alice", "Pw-alice-Passw0rd!x")
	// what the API shows her: the plugin must show no more
	user.must("GET", fmt.Sprintf("/api/v1/categories/%d", closed.ID), nil, nil, 404)
	user.must("GET", fmt.Sprintf("/api/v1/elements/%d", secret.ID), nil, nil, 404)

	var one struct {
		ID       int64             `json:"id"`
		Title    string            `json:"title"`
		Type     string            `json:"type"`
		Category int64             `json:"category"`
		Path     string            `json:"path"`
		HTML     string            `json:"html"`
		Language string            `json:"language"`
		Versions map[string]string `json:"versions"`
		Props    map[string]any    `json:"properties"`
	}
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", page.ID), nil, &one, 200)
	// the properties as the page shows them to her: not the one of a role she lacks
	if fmt.Sprint(one.Props) != "map[budget:300]" {
		t.Fatalf("the properties she may see: %+v", one.Props)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", alice.ID), map[string]any{"roles": []int64{role.ID, controllers.ID}}, nil, 200)
	one.Props = nil
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", page.ID), nil, &one, 200)
	if fmt.Sprint(one.Props) != "map[budget:300 secret:Hidden value]" {
		t.Fatalf("the properties with the role: %+v", one.Props)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", alice.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	if one.ID != page.ID || one.Title != "Plan" || one.Type != "core.html" || one.Category != open.ID || one.Path == "" {
		t.Fatalf("the page: %+v", one)
	}
	if !strings.Contains(one.HTML, "The plan") || one.Language != "en" || fmt.Sprint(one.Versions) != "map[en:original]" {
		t.Fatalf("the page's content: %+v", one)
	}
	// in a language: the translation, or the original language when there
	// is none; a language the wiki does not have is refused
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"lang": "de", "title": "Der Plan", "body": htmlBody("<p>Der Plan im Einzelnen</p>")}, nil, 200)
	one.Versions = nil
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d?lang=de", page.ID), nil, &one, 200)
	if one.Title != "Der Plan" || one.Language != "de" || !strings.Contains(one.HTML, "im Einzelnen") || fmt.Sprint(one.Versions) != "map[de:current en:original]" {
		t.Fatalf("the page in German: %+v", one)
	}
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d?lang=fr", page.ID), nil, &one, 200)
	if one.Title != "Plan" || one.Language != "en" {
		t.Fatalf("the page without a French version: %+v", one)
	}
	for _, lang := range []string{"it", "de;x", strings.Repeat("a", 36)} {
		if st := user.do("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d?lang=%s", page.ID, url.QueryEscape(lang)), nil, nil); st != 400 {
			t.Fatalf("the page in %q: %d", lang, st)
		}
	}
	// a page she may not view, and one that does not exist, answer alike
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", secret.ID), nil, nil, 404)
	user.must("GET", "/api/v1/x/example.notes/pages/999999", nil, nil, 404)

	type list struct {
		Pages []struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Summary string `json:"summary"`
		} `json:"pages"`
		Next string `json:"next"`
	}
	titles := func(l list) []string {
		out := []string{}
		for _, p := range l.Pages {
			out = append(out, p.Title)
		}
		return out
	}
	var l list
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages", open.ID), nil, &l, 200)
	if got := titles(l); len(got) != 1 || got[0] != "Plan" || l.Next != "" {
		t.Fatalf("the pages of the category: %+v", l)
	}
	if l.Pages[0].Summary != "The plan" {
		t.Fatalf("the beginning of the text of a page in a list: %+v", l)
	}
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?sub=true", open.ID), nil, &l, 200)
	if got := titles(l); len(got) != 2 {
		t.Fatalf("with the subcategories: %+v", l)
	}
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?sub=true&type=content.blog", open.ID), nil, &l, 200)
	if len(l.Pages) != 0 {
		t.Fatalf("only pages of the type: %+v", l)
	}
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?sub=true&type=core.html", open.ID), nil, &l, 200)
	if len(l.Pages) != 2 {
		t.Fatalf("pages of the type: %+v", l)
	}
	// only what changed after a moment, the newest change first
	var plan struct {
		UpdatedAt time.Time `json:"updated_at"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &plan, 200)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", deep.ID), map[string]any{"lang": "en", "title": "Detail", "body": htmlBody("<p>changed</p>")}, nil, 200)
	since := func(at time.Time) []string {
		t.Helper()
		user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?sub=true&since=%s", open.ID, url.QueryEscape(at.UTC().Format(time.RFC3339Nano))), nil, &l, 200)
		return titles(l)
	}
	if got := since(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)); fmt.Sprint(got) != "[Detail Plan]" {
		t.Fatalf("changed since long ago: %v", got)
	}
	if got := since(plan.UpdatedAt); fmt.Sprint(got) != "[Detail]" {
		t.Fatalf("changed after the plan: %v", got)
	}
	if got := since(time.Now().Add(time.Hour)); len(got) != 0 {
		t.Fatalf("changed in the future: %v", got)
	}
	// a category she may not view is not there
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages", closed.ID), nil, nil, 404)
	// the administrator sees it
	admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages", closed.ID), nil, &l, 200)
	if got := titles(l); len(got) != 1 || got[0] != "Secret" {
		t.Fatalf("the administrator's list: %+v", l)
	}
	// pages one by one: the cursor leads through the list without gaps
	for i := range 21 {
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "lang": "en",
			"title": fmt.Sprintf("More %02d", i), "body": htmlBody("<p>x</p>")}, nil, 201)
	}
	seen := map[string]bool{}
	cursor := ""
	for range 5 {
		admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?cursor=%s", closed.ID, cursor), nil, &l, 200)
		for _, p := range l.Pages {
			if seen[p.ID] {
				t.Fatalf("page %s twice", p.ID)
			}
			seen[p.ID] = true
		}
		if cursor = l.Next; cursor == "" {
			break
		}
	}
	if len(seen) != 22 || cursor != "" {
		t.Fatalf("all pages through the cursor: %d, next %q", len(seen), cursor)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?cursor=0", closed.ID), nil, nil, 400)
}

// TestSDKContentWrite: an SDK plugin (the example notes) creates, changes
// and trashes pages through the Content service with exactly the rights
// of the person who asks. A repeated key returns the page created first;
// a change on an older revision is a conflict, so nothing is overwritten;
// the audit log names the person as the actor and the plugin as the way.
func TestSDKContentWrite(t *testing.T) {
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest,
			Grants: []string{"audit.write", "notify.send", "mail.send", "content.read", "content.write", "users.read"}}}
	})
	t.Cleanup(func() {
		e.app.Instance.SDK.Stop()
		if err := db.ResetForTests(context.Background(), e.app.Instance.Shared); err != nil {
			t.Error(err)
		}
	})
	admin := e.client()
	admin.login("admin", adminPW)
	var role, rea, edi, open idResp
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Note takers", "permissions": []string{"example.notes.use"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rea", "password": "Pw-rea-Passw0rd!x", "roles": []int64{role.ID}}, &rea, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "edi", "password": "Pw-edi-Passw0rd!x", "roles": []int64{role.ID}}, &edi, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": rea.ID, "preset": "reader"}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": edi.ID, "preset": "editor"}, nil, 201)
	reader, editor := e.client(), e.client()
	reader.login("rea", "Pw-rea-Passw0rd!x")
	editor.login("edi", "Pw-edi-Passw0rd!x")

	type page struct {
		ID       int64 `json:"id"`
		Revision int64 `json:"revision"`
	}
	add := map[string]any{"category": open.ID, "title": "From a note", "text": "First <b>text</b>", "key": "note-1"}
	// a reader may not create pages, through the plugin neither
	reader.must("POST", "/api/v1/x/example.notes/pages", add, nil, 404)
	var p, again page
	editor.must("POST", "/api/v1/x/example.notes/pages", add, &p, 201)
	if p.ID == 0 || p.Revision != 1 {
		t.Fatalf("created: %+v", p)
	}
	// the same key again: the page created first, not a second one
	editor.must("POST", "/api/v1/x/example.notes/pages", add, &again, 201)
	if again.ID != p.ID {
		t.Fatalf("a repetition made a second page: %d and %d", p.ID, again.ID)
	}
	var shown struct {
		HTML string `json:"html"`
	}
	editor.must("GET", fmt.Sprintf("/api/v1/elements/%d", p.ID), nil, &shown, 200)
	if !strings.Contains(shown.HTML, "First &lt;b&gt;text&lt;/b&gt;") {
		t.Fatalf("the page's content: %q", shown.HTML)
	}
	// a change on the current revision, then one on the old: a conflict
	var changed page
	editor.must("PUT", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", p.ID), map[string]any{"base": 1, "text": "Second"}, &changed, 200)
	if changed.Revision != 2 {
		t.Fatalf("changed: %+v", changed)
	}
	editor.must("PUT", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", p.ID), map[string]any{"base": 1, "text": "Lost"}, nil, 409)
	editor.must("GET", fmt.Sprintf("/api/v1/elements/%d", p.ID), nil, &shown, 200)
	if !strings.Contains(shown.HTML, "Second") || strings.Contains(shown.HTML, "Lost") {
		t.Fatalf("an older revision overwrote the page: %q", shown.HTML)
	}
	// a reader may neither change nor trash it
	reader.must("PUT", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", p.ID), map[string]any{"base": 2, "text": "Mine"}, nil, 404)
	reader.must("DELETE", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", p.ID), nil, nil, 404)

	// the audit log: the person acted, through the plugin
	var log struct {
		Entries []struct {
			Action string `json:"action"`
			Actor  string `json:"actor"`
			Via    string `json:"via"`
		} `json:"entries"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/audit/search?entity_type=element&entity_id=%d", p.ID), nil, &log, 200)
	created := false
	for _, x := range log.Entries {
		if x.Action == "element.create" {
			created = true
			if x.Actor != "edi@local" || x.Via != "plugin:example.notes" {
				t.Fatalf("audit entry of the creation: %+v", x)
			}
		}
	}
	if !created {
		t.Fatalf("no audit entry of the creation: %+v", log)
	}

	// to the trash: gone for the plugin and the API, kept in the trash
	editor.must("DELETE", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", p.ID), nil, nil, 204)
	editor.must("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", p.ID), nil, nil, 404)
	var n int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM elements WHERE id=$1 AND deleted_at IS NOT NULL`, p.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the page is not in the trash: %d %v", n, err)
	}
	// the key of a trashed page does not make a new one
	editor.must("POST", "/api/v1/x/example.notes/pages", add, nil, 404)
}
