package server_test

import (
	"fmt"
	"slices"
	"testing"
)

// filesPage is the answer of GET /api/v1/media/files.
type filesPage struct {
	Files []struct {
		Hash   string `json:"hash"`
		Name   string `json:"name"`
		Places []struct {
			Kind string `json:"kind"`
			ID   int64  `json:"id"`
			URL  string `json:"url"`
			File string `json:"file"`
		} `json:"places"`
	} `json:"files"`
	More bool `json:"more"`
}

// places returns, per file name, the kinds of its places.
func (p filesPage) places() map[string][]string {
	out := map[string][]string{}
	for _, f := range p.Files {
		for _, pl := range f.Places {
			out[f.Name] = append(out[f.Name], pl.Kind)
		}
		slices.Sort(out[f.Name])
	}
	return out
}

// TestMediaLibraryAllFiles: the media library lists the files of every
// source, each once with the places the caller may see (decision of the
// project owner of 26.12.2026), and forgets places that are gone.
func TestMediaLibraryAllFiles(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var open, hidden, bob struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open files"}, "guest_visible": true}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed files"}}, &hidden, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": "Bob-Passw0rd!x", "display_name": "Bob Baum"}, &bob, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": bob.ID, "permissions": 1}, nil, 201)
	bc := e.client()
	bc.login("bob", "Bob-Passw0rd!x")
	guest := e.client()

	_, pdf := admin.upload(t, "report.pdf", MinimalPDF("report"))
	_, png := admin.upload(t, "closed.png", testPNG(8, 8))
	_, txt := admin.upload(t, "draft.txt", []byte("only in a draft"))
	if c, _ := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": open.ID, "title": "Logo"}, "logo.png", testPNG(6, 6)); c != 201 {
		t.Fatalf("medium: %d", c)
	}
	var att, page, shared struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.attachment", "title": "Report",
		"body": map[string]any{"file": map[string]string{"hash": pdf.Hash, "name": pdf.Name}}}, &att, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": hidden.ID, "type": "core.html", "lang": "en", "title": "Closed page",
		"body": htmlBody(fmt.Sprintf(`<p><img src="/api/v1/files/%s" alt="Closed"></p>`, png.Hash))}, &page, 201)
	// the same picture also on a page in the open category: one file, two places
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "lang": "en", "title": "Open page",
		"body": htmlBody(fmt.Sprintf(`<p><img src="/api/v1/files/%s" alt="Shared"></p>`, png.Hash))}, &shared, 201)
	var draft struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": open.ID, "type": "core.attachment", "title": "Draft file",
		"body": map[string]any{"file": map[string]any{"hash": txt.Hash, "name": txt.Name}}}, &draft, 201)

	list := func(c *client, query string) filesPage {
		t.Helper()
		var p filesPage
		c.must("GET", "/api/v1/media/files"+query, nil, &p, 200)
		return p
	}
	got := list(admin, "").places()
	want := map[string][]string{"report.pdf": {"attachment"}, "closed.png": {"page", "page"}, "draft.txt": {"draft"}, "logo.png": {"media"}}
	for name, kinds := range want {
		if !slices.Equal(got[name], kinds) {
			t.Fatalf("admin: %s has %v, want %v (all: %v)", name, got[name], kinds, got)
		}
	}

	// bob may view the open category only: no closed page, no draft
	got = list(bc, "").places()
	if !slices.Equal(got["closed.png"], []string{"page"}) || got["draft.txt"] != nil || got["report.pdf"] == nil || got["logo.png"] == nil {
		t.Fatalf("bob: %v", got)
	}
	for _, f := range list(bc, "").Files {
		for _, pl := range f.Places {
			if pl.ID == page.ID {
				t.Fatalf("bob sees the closed page as a place: %+v", pl)
			}
		}
	}
	// with the right to edit, the draft too
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": bob.ID, "permissions": 3}, nil, 201)
	if got = list(bc, "").places(); !slices.Equal(got["draft.txt"], []string{"draft"}) {
		t.Fatalf("bob with edit: %v", got)
	}
	// guests: only what is public, never drafts
	if got = list(guest, "").places(); got["draft.txt"] != nil || !slices.Equal(got["closed.png"], []string{"page"}) {
		t.Fatalf("guest: %v", got)
	}

	// bob's own draft, then bob may only view again: its file is hidden
	_, own := bc.upload(t, "own.png", testPNG(3, 3))
	var bobDraft struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": bob.ID, "permissions": 5}, nil, 201)
	bc.must("POST", "/api/v1/drafts", map[string]any{"category_id": open.ID, "type": "core.html", "lang": "en", "title": "Bob's page",
		"body": htmlBody(fmt.Sprintf(`<p><img src="/api/v1/files/%s" alt="Bob"></p>`, own.Hash))}, &bobDraft, 201)
	if got = list(bc, "").places(); !slices.Equal(got["own.png"], []string{"draft"}) {
		t.Fatalf("bob's own draft: %v", got)
	}
	// the rules of the category replaced: bob may only view
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"rules": []map[string]any{{"subject_type": "user", "subject_id": bob.ID, "permissions": 1}}}, nil, 200)
	if got = list(bc, "").places(); got["own.png"] != nil || got["draft.txt"] != nil {
		t.Fatalf("bob without the right to edit sees drafts: %v", got)
	}
	// a file of the media library in the closed category: not for bob
	if c, _ := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": hidden.ID, "title": "Secret"}, "secret.png", testPNG(7, 7)); c != 201 {
		t.Fatalf("closed medium: %d", c)
	}
	if got = list(bc, "").places(); got["secret.png"] != nil {
		t.Fatalf("bob sees a medium of a closed category: %v", got)
	}
	if got = list(admin, "").places(); !slices.Equal(got["secret.png"], []string{"media"}) {
		t.Fatalf("admin misses the closed medium: %v", got)
	}

	// filters
	if got = list(admin, "?source=attachment&source=draft").places(); len(got) != 2 || got["report.pdf"] == nil || got["draft.txt"] == nil {
		t.Fatalf("source filter: %v", got)
	}
	if got = list(admin, "?type=image&q=closed").places(); len(got) != 1 || got["closed.png"] == nil {
		t.Fatalf("type and search: %v", got)
	}
	if got = list(admin, fmt.Sprintf("?category=%d", hidden.ID)).places(); len(got) != 2 || !slices.Equal(got["closed.png"], []string{"page"}) || got["secret.png"] == nil {
		t.Fatalf("category filter: %v", got)
	}
	if code := admin.do("GET", "/api/v1/media/files?type=nonsense", nil, nil); code != 400 {
		t.Fatalf("unknown type: %d", code)
	}

	// a draft that no longer shows a picture: the picture leaves with it
	_, drafted := admin.upload(t, "drafted.png", testPNG(5, 5))
	var pdraft struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": open.ID, "type": "core.html", "lang": "en", "title": "Draft page",
		"body": htmlBody(fmt.Sprintf(`<p><img src="/api/v1/files/%s" alt="Drafted"></p>`, drafted.Hash))}, &pdraft, 201)
	if got = list(admin, "").places(); !slices.Equal(got["drafted.png"], []string{"draft"}) {
		t.Fatalf("picture of a draft: %v", got)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/drafts/%d", pdraft.ID), map[string]any{"title": "Draft page", "body": htmlBody(`<p>no picture</p>`)}, nil, 200)
	if got = list(admin, "").places(); got["drafted.png"] != nil {
		t.Fatalf("a draft keeps a picture it no longer shows: %v", got)
	}

	// places that are gone: the draft is discarded, the attachment is in the trash
	admin.must("DELETE", fmt.Sprintf("/api/v1/drafts/%d", draft.ID), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", att.ID), nil, nil, 204)
	got = list(admin, "").places()
	if got["draft.txt"] != nil || got["report.pdf"] != nil {
		t.Fatalf("places that are gone are still listed: %v", got)
	}
	// a new version without the picture: older versions still show it (history)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", shared.ID), map[string]any{"lang": "en", "title": "Open page",
		"body": htmlBody(`<p>no picture</p>`)}, nil, 200)
	if got = list(bc, "").places(); !slices.Equal(got["closed.png"], []string{"page"}) {
		t.Fatalf("history: %v", got)
	}
	// the newest place first: a file stored long ago comes first when it is
	// put into the media library now (the same content as closed.png)
	if c, _ := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": open.ID, "title": "Again"}, "again.png", testPNG(8, 8)); c != 201 {
		t.Fatalf("medium again: %d", c)
	}
	if first := list(admin, "").Files[0]; first.Hash != png.Hash {
		t.Fatalf("the file with the newest place is not first: %+v", first)
	}

	// templates: their files for who may change them
	_, tpl := admin.upload(t, "template.png", testPNG(9, 9))
	admin.must("POST", "/api/v1/templates", map[string]any{"name": "With a picture", "type": "core.html", "global": true,
		"body": htmlBody(fmt.Sprintf(`<p><img src="/api/v1/files/%s" alt="Template"></p>`, tpl.Hash))}, nil, 201)
	if got = list(admin, "?source=template").places(); !slices.Equal(got["template.png"], []string{"template"}) {
		t.Fatalf("admin misses the file of a global template: %v", got)
	}
	if got = list(bc, "?source=template").places(); got["template.png"] != nil {
		t.Fatalf("bob sees the file of a template he may not change: %v", got)
	}
	if c, _, _ := bc.fetch(t, "/api/v1/files/"+tpl.Hash); c != 404 {
		t.Fatalf("bob gets the picture of a template he may not change: %d", c)
	}
	_, mine := bc.upload(t, "mine.png", testPNG(10, 10))
	bc.must("POST", "/api/v1/templates", map[string]any{"name": "Mine", "type": "core.html",
		"body": htmlBody(fmt.Sprintf(`<p><img src="/api/v1/files/%s" alt="Mine"></p>`, mine.Hash))}, nil, 201)
	if got = list(bc, "?source=template").places(); !slices.Equal(got["mine.png"], []string{"template"}) {
		t.Fatalf("bob misses the file of his own template: %v", got)
	}
}
