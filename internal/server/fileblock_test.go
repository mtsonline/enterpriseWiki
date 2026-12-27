package server_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// TestFileBlock: the block "file" shows a file of the text with its name,
// kind and size; it is downloaded by whoever may see the page or the draft
// that shows it, never by others, and not from a strictly confidential
// page without the right to manage there (decision of the project owner of
// 26.12.2026).
func TestFileBlock(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var open, closed, bob struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open files"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed files"}}, &closed, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": "Bob-Passw0rd!x", "display_name": "Bob Baum"}, &bob, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": bob.ID, "permissions": 1}, nil, 201)
	bc := e.client()
	bc.login("bob", "Bob-Passw0rd!x")

	_, report := admin.upload(t, "report.pdf", MinimalPDF("block report"))
	_, secret := admin.upload(t, "secret.pdf", MinimalPDF("block secret"))
	_, drafted := admin.upload(t, "drafted.txt", []byte("only in a draft"))
	block := func(hash, name string) map[string]any {
		return map[string]any{"format": "markdown", "source": fmt.Sprintf("Here:\n\n::file{file=%s name=%q}\n", hash, name)}
	}
	var page struct {
		ID   int64  `json:"id"`
		HTML string `json:"html"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "lang": "en", "title": "With a file",
		"body": block(report.Hash, "Quarterly <report>")}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "lang": "en", "title": "Closed",
		"body": block(secret.Hash, "")}, nil, 201)
	var draft struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": open.ID, "type": "core.html", "lang": "en", "title": "Draft with a file",
		"body": block(drafted.Hash, "")}, &draft, 201)

	var view struct {
		HTML string `json:"html"`
	}
	bc.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &view, 200)
	if !strings.Contains(view.HTML, fmt.Sprintf(`href="/api/v1/files/%s/download"`, report.Hash)) || !strings.Contains(view.HTML, "Quarterly &lt;report&gt;") ||
		!strings.Contains(view.HTML, "PDF") || strings.Contains(view.HTML, "<report>") {
		t.Fatalf("the block: %s", view.HTML)
	}
	get := func(c *client, hash string) int {
		t.Helper()
		code, body, hdr := c.fetch(t, "/api/v1/files/"+hash+"/download")
		if code == 200 && (!strings.HasPrefix(hdr.Get("Content-Disposition"), "attachment") || hdr.Get("X-Content-Type-Options") != "nosniff" || len(body) == 0) {
			t.Fatalf("download of %s: %v", hash, hdr)
		}
		return code
	}
	// bob sees the open page: its file; not the closed one, not the draft
	if c := get(bc, report.Hash); c != 200 {
		t.Fatalf("bob downloads the file of a page he sees: %d", c)
	}
	if c := get(bc, secret.Hash); c != 404 {
		t.Fatalf("bob downloads the file of a closed page: %d", c)
	}
	if c := get(bc, drafted.Hash); c != 404 {
		t.Fatalf("bob downloads the file of a draft he may not see: %d", c)
	}
	// with the right to edit, the draft and its file
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": bob.ID, "permissions": 3}, nil, 201)
	if c := get(bc, drafted.Hash); c != 200 {
		t.Fatalf("bob with the right to edit cannot download the file of the draft: %d", c)
	}
	code, body, _ := bc.fetch(t, "/api/v1/files/"+drafted.Hash+"/download")
	if code != 200 || !bytes.Equal(body, []byte("only in a draft")) {
		t.Fatalf("content: %d %q", code, body)
	}
	// guests: nothing
	if c := get(e.client(), report.Hash); c != 404 {
		t.Fatalf("a guest downloads: %d", c)
	}
	// strictly confidential: no download without the right to manage
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d", open.ID), map[string]any{"classification": 3}, nil, 200)
	if c := get(bc, report.Hash); c != 403 {
		t.Fatalf("bob downloads from a strictly confidential page: %d", c)
	}
	if c := get(admin, report.Hash); c != 200 {
		t.Fatalf("the administrator cannot download from a strictly confidential page: %d", c)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d", open.ID), map[string]any{"classification": 0}, nil, 200)
	// a hash that is no file
	if c := get(bc, strings.Repeat("a", 64)); c != 404 {
		t.Fatalf("unknown file: %d", c)
	}
	// the media library names the place with the address of the download
	var lib filesPage
	bc.must("GET", "/api/v1/media/files?q=report", nil, &lib, 200)
	if len(lib.Files) != 1 || len(lib.Files[0].Places) != 1 || lib.Files[0].Places[0].File != "/api/v1/files/"+report.Hash+"/download" {
		t.Fatalf("media library: %+v", lib)
	}
}
