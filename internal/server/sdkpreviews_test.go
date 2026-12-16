package server_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"image/png"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// gz packs text with gzip (the file type the example plugin previews).
func gz(t *testing.T, text string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := io.WriteString(w, text); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestSDKPreviews: with the confirmed grant files.inspect a plugin makes
// the preview picture and search text of a file type the wiki does not
// show itself, in the job files.previews after the upload. The picture is
// made anew by the wiki and shown only with the rights of the file, with
// the viewer's name in confidential content; the text is found only by
// who may see the file. A broken answer is refused and tried again, at
// most 5 times. Without the grant nothing is queued.
func TestSDKPreviews(t *testing.T) {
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
	ctx := context.Background()

	t.Run("nogrant", func(t *testing.T) {
		e := setupWith(t, func(c *config.Config) {
			c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
		})
		t.Cleanup(e.app.Instance.SDK.Stop)
		admin := e.client()
		admin.login("admin", adminPW)
		if code, f := admin.upload(t, "a.gz", gz(t, "no grant")); code != 201 || f.Mime != "application/x-gzip" {
			t.Fatalf("upload: %d %+v", code, f)
		}
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM file_previews`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("queued without the grant: %d %v", n, err)
		}
	})

	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"files.inspect"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	guest := e.client()
	state := func(hash string) (status, msg string, attempts int) {
		t.Helper()
		if err := e.app.DB.QueryRow(ctx, `SELECT status, error, attempts FROM file_previews WHERE hash = $1`, hash).Scan(&status, &msg, &attempts); err != nil {
			t.Fatal(err)
		}
		return
	}
	run := func() {
		t.Helper()
		admin.must("POST", "/api/v1/admin/jobs/files.previews/run", nil, nil, 204)
	}

	// a category guests may read and one they may not
	var open, closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open archives"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed archives"}}, &closed, 201)

	code, f := admin.upload(t, "words.gz", gz(t, "quokka archive words"))
	if code != 201 || f.Mime != "application/x-gzip" {
		t.Fatalf("upload: %d %+v", code, f)
	}
	if st, _, _ := state(f.Hash); st != "pending" {
		t.Fatalf("queued with the file: %s", st)
	}
	_, other := admin.upload(t, "hidden.gz", gz(t, "wombat archive words"))
	var shown, hidden elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.attachment", "title": "Archive",
		"body": map[string]any{"file": map[string]string{"hash": f.Hash, "name": f.Name}}}, &shown, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.attachment", "title": "Hidden archive",
		"body": map[string]any{"file": map[string]string{"hash": other.Hash, "name": other.Name}}}, &hidden, 201)
	// before the plugin answered: no preview, no text
	guest.must("GET", "/api/v1/files/"+f.Hash+"/preview-info", nil, nil, 404)
	run()
	if st, msg, _ := state(f.Hash); st != "done" {
		t.Fatalf("made: %s %s", st, msg)
	}

	// the picture: PNG made by the wiki, with the rights of the file
	var info struct {
		Plugin string `json:"plugin"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
		Src    string `json:"src"`
	}
	guest.must("GET", "/api/v1/files/"+f.Hash+"/preview-info", nil, &info, 200)
	if info.Plugin != "example.hello" || info.Width != 256 || info.Height != 128 || info.Src != "/api/v1/files/"+f.Hash+"/preview" {
		t.Fatalf("info: %+v", info)
	}
	res, err := guest.http.Get(e.srv.URL + info.Src)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("picture: %d %v", res.StatusCode, res.Header)
	}
	if img, err := png.Decode(bytes.NewReader(plain)); err != nil || img.Bounds().Dx() != 256 {
		t.Fatalf("not a picture: %v", err)
	}
	guest.must("GET", "/api/v1/files/"+other.Hash+"/preview-info", nil, nil, 404)
	if res, _ := guest.http.Get(e.srv.URL + "/api/v1/files/" + other.Hash + "/preview"); res.StatusCode != 404 {
		t.Fatalf("the preview of a file the guest may not see: %d", res.StatusCode)
	}
	guest.must("GET", "/api/v1/files/not-a-hash/preview-info", nil, nil, 404)

	// the text: in the search, only for who may see the file
	search := func(c *client, q string) []int64 {
		t.Helper()
		var sr struct {
			Elements []struct {
				ElementID int64 `json:"element_id"`
			} `json:"elements"`
		}
		c.must("GET", "/api/v1/search?q="+q, nil, &sr, 200)
		var ids []int64
		for _, h := range sr.Elements {
			ids = append(ids, h.ElementID)
		}
		return ids
	}
	if ids := search(admin, "quokka"); len(ids) != 1 || ids[0] != shown.ID {
		t.Fatalf("the text of the plugin in the search: %v", ids)
	}
	if ids := search(guest, "wombat"); len(ids) != 0 {
		t.Fatalf("a guest finds a file in a closed category: %v", ids)
	}
	if ids := search(admin, "wombat"); len(ids) != 1 || ids[0] != hidden.ID {
		t.Fatalf("the text of the hidden file for the administration: %v", ids)
	}
	// a new version of the page takes the text from the store itself
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", shown.ID), map[string]any{"title": "Archive again",
		"body": map[string]any{"file": map[string]string{"hash": f.Hash, "name": f.Name}, "description": "again"}}, nil, 200)
	if ids := search(admin, "quokka"); len(ids) != 1 {
		t.Fatalf("the text after saving again: %v", ids)
	}
	var body string
	if err := e.app.DB.QueryRow(ctx, `SELECT body_text FROM search_docs WHERE element_id = $1`, shown.ID).Scan(&body); err != nil ||
		strings.Count(body, "quokka") != 1 {
		t.Fatalf("the text once in the index: %q %v", body, err)
	}

	// confidential: the picture with the viewer's name, not the plain one
	// (for a reader; who uploaded the file sees it as it is, as images)
	var reader struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "archivereader", "password": "Archive-Reader-Pw-1234", "display_name": "Reader"}, &reader, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", closed.ID), map[string]any{"subject_type": "user", "subject_id": reader.ID, "permissions": 1}, nil, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d", closed.ID), map[string]any{"classification": 2}, nil, 200)
	rc := e.client()
	rc.login("archivereader", "Archive-Reader-Pw-1234")
	res, err = rc.http.Get(e.srv.URL + "/api/v1/files/" + other.Hash + "/preview")
	if err != nil {
		t.Fatal(err)
	}
	marked, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	var stored []byte
	if err := e.app.DB.QueryRow(ctx, `SELECT picture FROM file_previews WHERE hash = $1`, other.Hash).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || bytes.Equal(marked, stored) || res.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("confidential preview without the mark: %d", res.StatusCode)
	}

	// a broken answer: refused, tried again, at most 5 times
	_, broken := admin.upload(t, "broken.gz", gz(t, "EXAMPLE-PREVIEW-BROKEN"))
	for i := 1; i <= 5; i++ {
		run()
		st, msg, attempts := state(broken.Hash)
		if attempts != i || !strings.Contains(msg, "cannot be read") {
			t.Fatalf("try %d: %s %q %d", i, st, msg, attempts)
		}
		if i < 5 && st != "pending" || i == 5 && st != "failed" {
			t.Fatalf("try %d: %s", i, st)
		}
		if _, err := e.app.DB.Exec(ctx, `UPDATE file_previews SET next_at = now() WHERE hash = $1`, broken.Hash); err != nil {
			t.Fatal(err)
		}
	}
	admin.must("GET", "/api/v1/files/"+broken.Hash+"/preview-info", nil, nil, 404)
	// a failing plugin: tried again later, with its reason
	_, failing := admin.upload(t, "failing.gz", gz(t, "EXAMPLE-PREVIEW-FAIL"))
	run()
	if st, msg, _ := state(failing.Hash); st != "pending" || !strings.Contains(msg, "fails on purpose") {
		t.Fatalf("a failing plugin: %s %q", st, msg)
	}
	// the counts for the administration
	var counts struct {
		Done   int `json:"done"`
		Failed int `json:"failed"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/previews", nil, &counts, 200)
	if counts.Done != 2 || counts.Failed != 1 {
		t.Fatalf("counts: %+v", counts)
	}
	guest.must("GET", "/api/v1/admin/plugins/sdk/example.hello/previews", nil, nil, 401)

	// the file goes: its preview goes with it
	if _, err := e.app.DB.Exec(ctx, `DELETE FROM files WHERE hash = $1`, failing.Hash); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM file_previews WHERE hash = $1`, failing.Hash).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the preview stays without its file: %d %v", n, err)
	}
}
