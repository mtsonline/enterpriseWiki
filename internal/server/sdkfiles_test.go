package server_test

import (
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKFiles: an SDK plugin keeps files in its own file area (files@1)
// through the example's greeting actions: store, read, list, replace,
// delete. Only with the grants files.read and files.write; every file is
// checked as an upload (the example's scanner refuses its test marker);
// the limits of the area hold; a link of Files.FileLink serves the file
// only to the person and only while the content is the same; the
// administration sees the area; the job sdk.files.gc removes contents no
// path points to. Deleting the plugin's data: TestSDKDeleteData.
func TestSDKFiles(t *testing.T) {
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

	t.Run("off", func(t *testing.T) {
		e := setupWith(t, func(c *config.Config) {
			c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
		})
		t.Cleanup(e.app.Instance.SDK.Stop)
		admin := e.client()
		admin.login("admin", adminPW)
		if code := admin.do("PUT", "/api/v1/x/example.hello/files/morning", map[string]any{"text": "Good morning"}, nil); code != 403 {
			t.Fatalf("storing without files.write: %d", code)
		}
		var n int
		if err := e.app.Instance.Shared.QueryRow(t.Context(), `SELECT count(*) FROM sdk_plugin_files`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("files without the grant: %d %v", n, err)
		}
	})

	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"files.read", "files.write", "files.inspect"}}}
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits["core.plugins.sdk_area_files"] = 3
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	type file struct {
		Path        string `json:"path"`
		Size        int64  `json:"size"`
		SHA256      string `json:"sha256"`
		ContentType string `json:"content_type"`
		Text        string `json:"text"`
	}
	var f file
	admin.must("PUT", "/api/v1/x/example.hello/files/morning", map[string]any{"text": "Good morning"}, &f, 200)
	if f.Path != "greetings/morning.txt" || f.Size != 12 || len(f.SHA256) != 64 || !strings.HasPrefix(f.ContentType, "text/plain") {
		t.Fatalf("stored: %+v", f)
	}
	admin.must("GET", "/api/v1/x/example.hello/files/morning", nil, &f, 200)
	if f.Text != "Good morning" {
		t.Fatalf("read: %+v", f)
	}
	// replacing keeps one file at the path
	admin.must("PUT", "/api/v1/x/example.hello/files/morning", map[string]any{"text": "Good morning, all"}, nil, 200)
	admin.must("PUT", "/api/v1/x/example.hello/files/evening", map[string]any{"text": "Good evening"}, nil, 200)
	var list struct {
		Files []file `json:"files"`
	}
	admin.must("GET", "/api/v1/x/example.hello/files", nil, &list, 200)
	if len(list.Files) != 2 || list.Files[0].Path != "greetings/evening.txt" || list.Files[1].Size != 17 {
		t.Fatalf("list: %+v", list)
	}
	// every file is checked as an upload: the scanner refuses its marker
	if code := admin.do("PUT", "/api/v1/x/example.hello/files/bad", map[string]any{"text": "x EXAMPLE-MALWARE-MARKER x"}, nil); code != 400 {
		t.Fatalf("a file the scanner refuses: %d", code)
	}
	// the limit of files in the area (3): the third is taken, a fourth not
	admin.must("PUT", "/api/v1/x/example.hello/files/noon", map[string]any{"text": "Good noon"}, nil, 200)
	if code := admin.do("PUT", "/api/v1/x/example.hello/files/night", map[string]any{"text": "Good night"}, nil); code != 400 {
		t.Fatalf("a file beyond the limit: %d", code)
	}
	admin.must("DELETE", "/api/v1/x/example.hello/files/noon", nil, nil, 204)
	admin.must("DELETE", "/api/v1/x/example.hello/files/noon", nil, nil, 404)
	admin.must("GET", "/api/v1/x/example.hello/files/noon", nil, nil, 404)

	// a link for the browser of the person who asked, only for them
	var link struct {
		URL string `json:"url"`
	}
	admin.must("GET", "/api/v1/x/example.hello/files/morning/link", nil, &link, 200)
	if !strings.HasPrefix(link.URL, "/api/v1/plugins/files/example.hello/") {
		t.Fatalf("link: %q", link.URL)
	}
	get := func(c *client, url string) (int, string, http.Header) {
		t.Helper()
		code, b, hd := c.fetch(t, url)
		return code, string(b), hd
	}
	code, body, hd := get(admin, link.URL)
	if code != 200 || body != "Good morning, all" || hd.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(hd.Get("Content-Disposition"), "attachment") {
		t.Fatalf("the link: %d %q %v", code, body, hd)
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "mara", "password": "Mara-Passw0rd!x", "display_name": "Mara"}, nil, 201)
	mara := e.client()
	mara.login("mara", "Mara-Passw0rd!x")
	if code, _, _ := get(mara, link.URL); code != 404 {
		t.Fatalf("the link for another person: %d", code)
	}
	if code, _, _ := get(e.client(), link.URL); code != 401 {
		t.Fatalf("the link without a session: %d", code)
	}
	// the link belongs to the plugin that made it
	other := strings.Replace(link.URL, "/example.hello/", "/example.notes/", 1)
	if code, _, _ := get(admin, other); code != 404 {
		t.Fatalf("the link under another plugin: %d", code)
	}
	// a changed content ends the link
	admin.must("PUT", "/api/v1/x/example.hello/files/morning", map[string]any{"text": "Morning, changed"}, nil, 200)
	if code, _, _ := get(admin, link.URL); code != 404 {
		t.Fatalf("the link after a change: %d", code)
	}

	// the administration sees the area
	var area struct {
		Files      int64 `json:"files"`
		Bytes      int64 `json:"bytes"`
		LimitFiles int64 `json:"limit_files"`
		List       []struct {
			Path string `json:"path"`
		} `json:"list"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/files", nil, &area, 200)
	if area.Files != 2 || area.Bytes != 16+12 || area.LimitFiles != 3 || len(area.List) != 2 {
		t.Fatalf("area: %+v", area)
	}
	if code := mara.do("GET", "/api/v1/admin/plugins/sdk/example.hello/files", nil, nil); code != 403 {
		t.Fatalf("the area for a person: %d", code)
	}

	// a day later the job removes the contents no path points to (the
	// replaced and the deleted ones); the others stay readable
	if _, err := e.app.Instance.Shared.Exec(t.Context(), `UPDATE sdk_file_blobs SET created_at = now() - interval '2 days'`); err != nil {
		t.Fatal(err)
	}
	n, err := e.app.Instance.GCSDKFiles(t.Context())
	if err != nil || n != 3 { // "Good morning", "Good morning, all", "Good noon"
		t.Fatalf("removed contents: %d, %v", n, err)
	}
	admin.must("GET", "/api/v1/x/example.hello/files/morning", nil, &f, 200)
	if f.Text != "Morning, changed" {
		t.Fatalf("read after the job: %+v", f)
	}
	var blobs int
	if err := e.app.Instance.Shared.QueryRow(t.Context(), `SELECT count(*) FROM sdk_file_blobs`).Scan(&blobs); err != nil || blobs != 2 {
		t.Fatalf("contents kept: %d %v", blobs, err)
	}
}
