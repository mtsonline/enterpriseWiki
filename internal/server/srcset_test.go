package server_test

import (
	"bytes"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"strings"
	"testing"
)

// TestImageSizes: an image of the media library in a page gets its width
// and height and is offered in the widths of media.image_widths below its
// own width; each size is delivered scaled; the setting is checked and can
// switch it off.
func TestImageSizes(t *testing.T) {
	if os.Getenv("EWIKI_TEST_DATABASE_URL") == "" {
		t.Skip("needs EWIKI_TEST_DATABASE_URL")
	}
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var cat struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Pictures"}}, &cat, 201)
	code, m := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": cat.ID, "alt": "Wide"}, "wide.png", testPNG(1200, 300))
	if code != 201 {
		t.Fatalf("upload: %d", code)
	}
	src := fmt.Sprintf(`<p><img src="/api/v1/media/%d/view" alt="Wide"></p>`, m.ID)
	var el struct {
		ID   int64  `json:"id"`
		HTML string `json:"html"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "Wide picture", "body": htmlBody(src)}, &el, 201)
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, &el, 200)
	want := fmt.Sprintf(`width="1200" height="300" srcset="/api/v1/media/%[1]d/view?w=480 480w, /api/v1/media/%[1]d/view?w=960 960w, /api/v1/media/%[1]d/view 1200w" sizes="(max-width: 1200px) 100vw, 1200px"`, m.ID)
	if !strings.Contains(el.HTML, want) {
		t.Fatalf("no sizes: %s", el.HTML)
	}
	// each size is the image scaled to that width
	c, body, _ := admin.fetch(t, fmt.Sprintf("/api/v1/media/%d/view?w=480", m.ID))
	if c != 200 {
		t.Fatalf("size 480: %d", c)
	}
	if img, _, err := image.Decode(bytes.NewReader(body)); err != nil || img.Bounds().Dx() != 480 {
		t.Fatalf("size 480: %v", err)
	}
	// checked: rising, from 160 to 4000, at most 6; 0 alone switches off
	for _, bad := range [][]int{{100}, {960, 480}, {480, 4100}, {200, 300, 400, 500, 600, 700, 800}, {0, 480}} {
		admin.must("PUT", "/api/v1/admin/settings", map[string]any{"media": map[string]any{"image_widths": bad}}, nil, 400)
	}
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"media": map[string]any{"image_widths": []int{600}}}, nil, 200)
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, &el, 200)
	if !strings.Contains(el.HTML, fmt.Sprintf(`srcset="/api/v1/media/%[1]d/view?w=600 600w, /api/v1/media/%[1]d/view 1200w"`, m.ID)) {
		t.Fatalf("own widths: %s", el.HTML)
	}
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"media": map[string]any{"image_widths": []int{0}}}, nil, 200)
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, &el, 200)
	if strings.Contains(el.HTML, "srcset") {
		t.Fatalf("switched off: %s", el.HTML)
	}
}
