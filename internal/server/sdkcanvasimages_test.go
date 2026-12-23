package server_test

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKCanvasPictures: the pictures the canvas of a view of way 3 may
// draw (internal/app/sdkcanvasimages.go). Pictures of the package only
// for the view whose manifest names them, as PNG with nosniff; files of
// the media library only with the plugin's grant media.read, only as the
// person may download them, only PNG, JPEG or WebP of at most
// core.plugins.sdk_canvas_px a side, each read in the audit log.
func TestSDKCanvasPictures(t *testing.T) {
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
	marker, err := os.ReadFile("../../sdk/examples/hello/ui/images/marker.png")
	if err != nil {
		t.Fatal(err)
	}
	picture := func(w, h int) []byte {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		img.Set(0, 0, color.RGBA{R: 15, G: 118, B: 110, A: 255})
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	base := "/api/v1/plugins/views/example.hello"
	for _, granted := range []bool{true, false} {
		t.Run(map[bool]string{true: "media.read", false: "without media.read"}[granted], func(t *testing.T) {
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
			admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "cora", "password": "Canvas-Pw-123456", "display_name": "Cora"}, nil, 201)
			cora := e.client()
			cora.login("cora", "Canvas-Pw-123456")
			guest := e.client()

			// a picture of the package: the one the manifest names for the view
			code, body, hdr := cora.fetch(t, base+"/drawing/images/marker")
			if code != 200 || hdr.Get("Content-Type") != "image/png" || hdr.Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(body, marker) {
				t.Fatalf("the picture of the package: %d %q %q", code, hdr.Get("Content-Type"), hdr.Get("X-Content-Type-Options"))
			}
			for name, path := range map[string]string{
				"a picture the manifest does not name": base + "/drawing/images/other",
				"a name of another shape":              base + "/drawing/images/..%2Fdrawing.js",
				"a view without a canvas (way 2)":      base + "/counter/images/marker",
				"a view that does not exist":           base + "/none/images/marker",
				"another plugin":                       "/api/v1/plugins/views/example.notes/drawing/images/marker",
			} {
				if code, _, _ := cora.fetch(t, path); code != 404 {
					t.Errorf("%s: %d, want 404", name, code)
				}
			}
			if code, _, _ := guest.fetch(t, base+"/drawing/images/marker"); code != 401 {
				t.Errorf("without a session: %d, want 401", code)
			}
			// the canvas may be smaller now than the picture
			admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_canvas_px": 256}}, nil, 200)

			// files of the media library
			var open, closed cat
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
			admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
			up := func(category int64, name string, data []byte, meta map[string]any) int64 {
				t.Helper()
				meta["category_id"] = category
				code, m := admin.uploadMedium(t, "/api/v1/media", meta, name, data)
				if code != 201 {
					t.Fatalf("upload %s: %d", name, code)
				}
				return m.ID
			}
			free := up(open.ID, "dot.png", picture(8, 6), map[string]any{"title": "Dot"})
			large := up(open.ID, "large.png", picture(300, 10), map[string]any{"title": "Large"})
			text := up(open.ID, "notes.txt", []byte("not a picture\n"), map[string]any{"title": "Notes"})
			viewOnly := up(open.ID, "view.png", picture(8, 6), map[string]any{"title": "View only", "download": false})
			hidden := up(closed.ID, "hidden.png", picture(8, 6), map[string]any{"title": "Hidden"})
			reads := func() int {
				var n int
				if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'plugin.media.read' AND after->>'view' = 'drawing'`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			media := func(id int64) string { return fmt.Sprintf("%s/drawing/media/%d", base, id) }
			if !granted {
				// the script could send the pixels to its plugin: no file
				// the plugin may not read itself
				if code, _, _ := cora.fetch(t, media(free)); code != 403 || reads() != 0 {
					t.Fatalf("without the grant: %d, %d reads", code, reads())
				}
				return
			}
			code, body, hdr = cora.fetch(t, media(free))
			if code != 200 || hdr.Get("Content-Type") != "image/png" || hdr.Get("Cache-Control") != "private, no-store" {
				t.Fatalf("a picture the person may download: %d %q %q", code, hdr.Get("Content-Type"), hdr.Get("Cache-Control"))
			}
			if img, err := png.Decode(bytes.NewReader(body)); err != nil || img.Bounds().Dx() != 8 {
				t.Fatalf("the picture: %v", err)
			}
			if reads() != 1 {
				t.Fatalf("reads in the audit log: %d", reads())
			}
			for name, c := range map[string]struct {
				path string
				want int
			}{
				"a file the person may not see":        {media(hidden), 404},
				"a file to view only":                  {media(viewOnly), 403},
				"no file":                              {media(999999), 404},
				"not a picture":                        {media(text), 400},
				"larger than the canvas":               {media(large), 400},
				"a view without a canvas":              {fmt.Sprintf("%s/counter/media/%d", base, free), 404},
				"a picture of the package within it":   {base + "/drawing/images/marker", 200},
				"a number that is no number of a file": {base + "/drawing/media/x", 400},
			} {
				if code, _, _ := cora.fetch(t, c.path); code != c.want {
					t.Errorf("%s: %d, want %d", name, code, c.want)
				}
			}
			if code, _, _ := guest.fetch(t, media(free)); code != 401 {
				t.Errorf("without a session: %d, want 401", code)
			}
			if reads() != 1 {
				t.Fatalf("only delivered pictures are in the audit log: %d", reads())
			}
		})
	}
}
