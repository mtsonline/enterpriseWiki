package server_test

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKMedia: an SDK plugin reads a file of the media library for the
// person of a request (the example's line count). Only with the grant
// media.read, only what that person may download; a protected file (view
// only) only when the administration allowed it for the plugin; every
// read is in the audit log.
func TestSDKMedia(t *testing.T) {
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
	for _, granted := range []bool{true, false} {
		t.Run(map[bool]string{true: "on", false: "off"}[granted], func(t *testing.T) {
			var grants []string
			if granted {
				grants = []string{"media.read"}
			}
			e := setupWith(t, func(c *config.Config) {
				c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: grants}}
			})
			t.Cleanup(e.app.Instance.SDK.Stop)
			admin := e.client()
			admin.login("admin", adminPW)
			var open, closed cat
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
			admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
			up := func(category int64, name string, meta map[string]any) int64 {
				t.Helper()
				meta["category_id"] = category
				code, m := admin.uploadMedium(t, "/api/v1/media", meta, name, []byte("first line\nsecond line\nthird line\n"))
				if code != 201 {
					t.Fatalf("upload %s: %d", name, code)
				}
				return m.ID
			}
			free := up(open.ID, "notes.txt", map[string]any{"title": "Notes"})
			viewOnly := up(open.ID, "view.txt", map[string]any{"title": "View only", "download": false})
			hidden := up(closed.ID, "hidden.txt", map[string]any{"title": "Hidden"})
			admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "mara", "password": "Mara-Passw0rd!x", "display_name": "Mara"}, nil, 201)
			mara := e.client()
			mara.login("mara", "Mara-Passw0rd!x")

			lines := func(c *client, id int64) (int, map[string]any) {
				var out map[string]any
				code := c.do("GET", fmt.Sprintf("/api/v1/x/example.hello/media/%d/lines", id), nil, &out)
				return code, out
			}
			reads := func() int {
				var n int
				if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'plugin.media.read'`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			if !granted {
				if code, _ := lines(mara, free); code != 404 || reads() != 0 {
					t.Fatalf("without the grant: %d, %d reads", code, reads())
				}
				return
			}
			code, out := lines(mara, free)
			if code != 200 || out["lines"] != float64(3) || out["first"] != "first line" || out["name"] != "notes.txt" {
				t.Fatalf("a file the person may download: %d %v", code, out)
			}
			if reads() != 1 {
				t.Fatalf("reads audited: %d", reads())
			}
			for name, id := range map[string]int64{"a file the person may not see": hidden, "a file to view only": viewOnly, "no file": 999999} {
				if code, _ := lines(mara, id); code != 404 {
					t.Errorf("%s: %d, want 404", name, code)
				}
			}
			// the administration allows protected files for the plugin
			admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/options", map[string]any{"media_protected": true}, nil, 200)
			if code, _ := lines(mara, viewOnly); code != 200 {
				t.Fatalf("a file to view only, allowed: %d", code)
			}
			if code, _ := lines(mara, hidden); code != 404 {
				t.Fatalf("a file the person may not see, protected files allowed: %d", code)
			}
			if reads() != 2 {
				t.Fatalf("reads audited: %d", reads())
			}
			// a picture scaled down by the wiki, with the same rules
			var buf bytes.Buffer
			if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 400, 200))); err != nil {
				t.Fatal(err)
			}
			code, pic := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": open.ID, "title": "Wide"}, "wide.png", buf.Bytes())
			if code != 201 {
				t.Fatalf("upload the picture: %d", code)
			}
			var size struct {
				Width, Height int
			}
			mara.must("GET", fmt.Sprintf("/api/v1/x/example.hello/media/%d/picture?width=100", pic.ID), nil, &size, 200)
			if size.Width != 100 || size.Height != 50 {
				t.Fatalf("the picture scaled down: %+v", size)
			}
			mara.must("GET", fmt.Sprintf("/api/v1/x/example.hello/media/%d/picture", pic.ID), nil, &size, 200)
			if size.Width != 400 {
				t.Fatalf("the picture itself: %+v", size)
			}
			if code := mara.do("GET", fmt.Sprintf("/api/v1/x/example.hello/media/%d/picture?width=5", pic.ID), nil, nil); code != 400 {
				t.Fatalf("a width below 16: %d", code)
			}
		})
	}
}
