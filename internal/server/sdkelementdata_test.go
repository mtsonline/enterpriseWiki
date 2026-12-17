package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// TestSDKElementData: an SDK plugin (the example notes) keeps a value on
// a page (element_data "review"). The wiki checks it against the schema,
// reads it with the right to view the page and writes it with the right
// to edit it, as the person who asks; a change on an older version is a
// conflict. Reports show only the fields the plugin gives them, and a
// search there does not look into the others. Saving the page keeps the
// value; a copy of the page takes it (portable); an export leaves out the
// number of the reviewer, an import takes the rest; the audit names the
// plugin.
func TestSDKElementData(t *testing.T) {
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
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	var role, rea, edi, out, open idResp
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Note takers", "permissions": []string{"example.notes.use"}}, &role, 201)
	for _, u := range []struct {
		name string
		to   *idResp
	}{{"rea", &rea}, {"edi", &edi}, {"out", &out}} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u.name, "password": "Pw-" + u.name + "-Passw0rd!x", "roles": []int64{role.ID}}, u.to, 201)
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Reviewed"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": rea.ID, "preset": "reader"}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": edi.ID, "preset": "editor"}, nil, 201)
	login := func(name string) *client {
		c := e.client()
		c.login(name, "Pw-"+name+"-Passw0rd!x")
		return c
	}
	reader, editor, outsider := login("rea"), login("edi"), login("out")
	var page idResp
	editor.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Handbook", "body": htmlBody("<p>x</p>")}, &page, 201)
	path := fmt.Sprintf("/api/v1/x/example.notes/pages/%d/review", page.ID)

	type answer struct {
		Review  map[string]any `json:"review"`
		Version int64          `json:"version"`
	}
	value := map[string]any{"state": "open", "reviewer": edi.ID, "approver": rea.ID, "due": "2027-01-15", "remark": "secret-remark-of-the-plugin"}
	// nothing yet; a reader may not write, an outsider sees nothing
	reader.must("GET", path, nil, nil, 404)
	reader.must("PUT", path, map[string]any{"review": value}, nil, 404)
	var a answer
	editor.must("PUT", path, map[string]any{"review": value}, &a, 200)
	if a.Version != 1 || a.Review["state"] != "open" || a.Review["remark"] != "secret-remark-of-the-plugin" {
		t.Fatalf("created: %+v", a)
	}
	reader.must("GET", path, nil, &a, 200)
	if a.Version != 1 || a.Review["due"] != "2027-01-15" {
		t.Fatalf("read: %+v", a)
	}
	outsider.must("GET", path, nil, nil, 404)
	outsider.must("PUT", path, map[string]any{"review": value, "base_version": 1}, nil, 404)
	// the schema of the key: an unknown state, a field it does not have
	editor.must("PUT", path, map[string]any{"review": map[string]any{"state": "maybe"}, "base_version": 1}, nil, 400)
	editor.must("PUT", path, map[string]any{"review": map[string]any{"state": "open", "extra": 1}, "base_version": 1}, nil, 400)
	editor.must("PUT", path, map[string]any{"review": map[string]any{"state": "open", "remark": "ab"}, "base_version": 1}, nil, 400) // minLength: only the schema says so
	// created twice, or changed on an old version: a conflict
	editor.must("PUT", path, map[string]any{"review": value}, nil, 409)
	value["state"] = "reviewed"
	editor.must("PUT", path, map[string]any{"review": value, "base_version": 1}, &a, 200)
	if a.Version != 2 {
		t.Fatalf("changed: %+v", a)
	}
	editor.must("PUT", path, map[string]any{"review": value, "base_version": 1}, nil, 409)

	// a report: the fields with a column, not the remark; a search does
	// not look into it
	var rep struct {
		Kind struct {
			Fields []struct {
				Key string `json:"key"`
			} `json:"fields"`
		} `json:"kind"`
		Items []struct {
			ElementID int64          `json:"element_id"`
			Data      map[string]any `json:"data"`
		} `json:"items"`
		People map[string]string `json:"people"`
	}
	reader.must("GET", "/api/v1/data/example.notes.review", nil, &rep, 200)
	if len(rep.Items) != 1 || rep.Items[0].ElementID != page.ID || rep.Items[0].Data["state"] != "reviewed" || rep.Items[0].Data["due"] != "2027-01-15" ||
		rep.Items[0].Data["reviewer"] != float64(edi.ID) || rep.Items[0].Data["remark"] != nil || rep.Items[0].Data["approver"] != nil {
		t.Fatalf("the report: %+v", rep.Items)
	}
	for _, f := range rep.Kind.Fields {
		if f.Key == "remark" {
			t.Fatalf("the report names the plugin's own field: %+v", rep.Kind.Fields)
		}
	}
	reader.must("GET", "/api/v1/data/example.notes.review?q=secret-remark", nil, &rep, 200)
	if len(rep.Items) != 0 {
		t.Fatalf("a search found the plugin's own field: %+v", rep.Items)
	}
	// a person only in a field without a column (the approver, rea) is
	// counted in rea's overview and in the copy, like the reviewer column
	var mine struct {
		Kinds []struct {
			Key     string `json:"key"`
			Entries *int64 `json:"entries"`
		} `json:"kinds"`
	}
	reader.must("GET", "/api/v1/me/privacy", nil, &mine, 200)
	counted := false
	for _, k := range mine.Kinds {
		counted = counted || (k.Key == "core.content" && k.Entries != nil && *k.Entries == 1)
	}
	if !counted {
		t.Fatalf("rea as approver in the overview: %+v", mine.Kinds)
	}
	outsider.must("GET", "/api/v1/data/example.notes.review", nil, &rep, 200)
	if len(rep.Items) != 0 {
		t.Fatalf("an outsider sees the value in a report: %+v", rep.Items)
	}

	// saving the page keeps the value
	editor.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"title": "Handbook", "body": htmlBody("<p>y</p>")}, nil, 200)
	reader.must("GET", path, nil, &a, 200)
	if a.Version != 2 || a.Review["state"] != "reviewed" {
		t.Fatalf("after saving the page: %+v", a)
	}

	// a copy takes it, from version 1
	var cp idResp
	editor.must("POST", fmt.Sprintf("/api/v1/elements/%d/duplicate", page.ID), map[string]any{}, &cp, 201)
	editor.must("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d/review", cp.ID), nil, &a, 200)
	if a.Version != 1 || a.Review["remark"] != "secret-remark-of-the-plugin" || a.Review["reviewer"] != float64(edi.ID) {
		t.Fatalf("the copy: %+v", a)
	}

	// an export leaves out the reviewer's number; an import takes the rest
	st, pkg, _ := admin.fetch(t, fmt.Sprintf("/api/v1/categories/%d/export", open.ID))
	if st != 200 || !bytes.Contains(pkg, []byte(`"plugin_data"`)) || !bytes.Contains(pkg, []byte("secret-remark-of-the-plugin")) ||
		bytes.Contains(pkg, []byte(`"reviewer"`)) {
		t.Fatalf("the export: %d %s", st, pkg)
	}
	st, body := admin.postRaw("/api/v1/categories/import", pkg)
	if st != 201 {
		t.Fatalf("the import: %d %s", st, body)
	}
	var imported []struct {
		Data   json.RawMessage
		Person *int64
	}
	rows, err := e.app.DB.Query(ctx, `SELECT d.data, d.person FROM element_data d JOIN elements x ON x.id = d.element_id
		WHERE d.kind = 'example.notes.review' AND x.category_id <> $1`, open.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var x struct {
			Data   json.RawMessage
			Person *int64
		}
		if err := rows.Scan(&x.Data, &x.Person); err != nil {
			t.Fatal(err)
		}
		imported = append(imported, x)
	}
	rows.Close()
	if len(imported) != 2 || imported[0].Person != nil || !strings.Contains(string(imported[0].Data), "secret-remark") {
		t.Fatalf("imported values (the page and its copy): %+v", imported)
	}

	// removed; the audit names the person and the plugin
	reader.must("DELETE", path, nil, nil, 404)
	editor.must("DELETE", path, nil, nil, 204)
	reader.must("GET", path, nil, nil, 404)
	var log struct {
		Entries []struct {
			Action string `json:"action"`
			Actor  string `json:"actor"`
			Via    string `json:"via"`
		} `json:"entries"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/audit/search?entity_type=element&entity_id=%d", page.ID), nil, &log, 200)
	seen := map[string]bool{}
	for _, x := range log.Entries {
		if strings.HasPrefix(x.Action, "plugin.element_data.") {
			if x.Actor != "edi@local" || x.Via != "plugin:example.notes" {
				t.Fatalf("audit entry: %+v", x)
			}
			seen[x.Action] = true
		}
	}
	if !seen["plugin.element_data.put"] || !seen["plugin.element_data.delete"] {
		t.Fatalf("audit entries: %+v", log.Entries)
	}
}
