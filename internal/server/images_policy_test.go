package server_test

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestExternalImagesPolicy (decision of the project owner, 09.12.2026): a
// page shows images only from the wiki and from allowed servers – the
// Content-Security-Policy and the rendered content say the same; images
// of feeds are kept and shown by the wiki; a carousel image of a server
// that is not allowed is left out.
func TestExternalImagesPolicy(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	guest := e.client()
	imgSrc := func() string {
		res, _ := guest.raw("/api/v1/auth/me", nil)
		for _, d := range strings.Split(res.Header.Get("Content-Security-Policy"), ";") {
			if d = strings.TrimSpace(d); strings.HasPrefix(d, "img-src") {
				return d
			}
		}
		return ""
	}
	if got := imgSrc(); got != "img-src 'self' data: blob:" {
		t.Fatalf("default img-src: %q", got)
	}
	var cfg struct {
		Media map[string]any `json:"media"`
	}
	admin.must("GET", "/api/v1/admin/settings", nil, &cfg, 200)
	media := cfg.Media
	if media == nil {
		media = map[string]any{}
	}
	for _, bad := range []string{"http://img.example.com", "https://img.example.com/x", "https://*.example.com", "https://img.example.com; script-src *"} {
		media["image_allow"] = []string{bad}
		admin.must("PUT", "/api/v1/admin/settings", map[string]any{"media": media}, nil, 400)
	}

	// a page with an image of the wiki, of an allowed and of another server
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Pics"}}, &c, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Pics", "lang": "en",
		"body": map[string]any{"format": "markdown", "source": "![own](/api/v1/files/abc) ![ok](https://img.example.com/a.png) ![spy](https://tracker.example.net/p.gif)"}}, &page, 201)
	html := func() string {
		var v struct {
			HTML string `json:"html"`
		}
		guest.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", page.ID), nil, &v, 200)
		return v.HTML
	}
	h := html()
	if strings.Contains(h, `src="https://tracker.example.net`) || strings.Contains(h, `src="https://img.example.com`) || strings.Count(h, `class="ew-ext-img"`) != 2 || !strings.Contains(h, `src="/api/v1/files/abc"`) {
		t.Fatalf("not allowed yet: %s", h)
	}
	media["image_allow"] = []string{"https://img.example.com"}
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"media": media}, nil, 200)
	if got := imgSrc(); got != "img-src 'self' data: blob: https://img.example.com" {
		t.Fatalf("img-src with one server: %q", got)
	}
	h = html()
	if !strings.Contains(h, `src="https://img.example.com/a.png"`) || strings.Contains(h, `src="https://tracker.example.net`) || strings.Count(h, `class="ew-ext-img"`) != 1 {
		t.Fatalf("one server allowed: %s", h)
	}
	media["image_allow_all"] = true
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"media": media}, nil, 200)
	if got := imgSrc(); !strings.HasSuffix(got, " https:") {
		t.Fatalf("img-src with all servers: %q", got)
	}
	if h = html(); strings.Contains(h, "ew-ext-img") {
		t.Fatalf("all servers allowed: %s", h)
	}
	media["image_allow_all"] = false
	media["image_allow"] = []string{}
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"media": media}, nil, 200)

	// a feed with an image: the wiki keeps it and shows it itself
	var pic bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	_ = png.Encode(&pic, img)
	var asked atomic.Int32 // the feed server answers in goroutines of its own
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/pic.png" {
			asked.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pic.Bytes())
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprintf(w, `<rss version="2.0"><channel><item><title>With picture</title><link>https://example.org/x</link><guid>p1</guid><enclosure url="%s/pic.png" type="image/png" length="1"/></item></channel></rss>`, "http://"+r.Host)
	}))
	defer feed.Close()
	if err := e.app.Config.UpdateTrusted(func(x *config.Config) error { x.Feeds.AllowPrivate = true; return nil }); err != nil {
		t.Fatal(err)
	}
	var car struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/x/core.carousel/carousels", map[string]any{"name": "Home", "position": "content-top", "feeds": []string{feed.URL + "/rss"}, "enabled": true, "allow_private": true}, &car, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", car.ID), map[string]any{"title": "Outside", "link": "/search", "image": "https://tracker.example.net/p.png", "image_alt": "A picture"}, nil, 201)
	var shown []struct {
		Slides []struct {
			Kind  string `json:"kind"`
			Title string `json:"title"`
			Image string `json:"image"`
		} `json:"slides"`
	}
	// saving the carousel fetches its feeds in the background: wait for
	// that one fetch (a refresh at the same time could load the image a
	// second time before either kept it)
	var feedImg string
	for i := 0; i < 100 && feedImg == ""; i++ {
		guest.must("GET", "/api/v1/x/core.carousel/shown?lang=en", nil, &shown, 200)
		for _, s := range shown[0].Slides {
			switch s.Title {
			case "With picture":
				feedImg = s.Image
			case "Outside":
				if s.Image != "" {
					t.Fatalf("an image of a server that is not allowed: %q", s.Image)
				}
			}
		}
		if feedImg == "" {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if !strings.HasPrefix(feedImg, "/api/v1/files/") || asked.Load() != 1 {
		t.Fatalf("the feed's image is not kept by the wiki: %q (asked %d times)", feedImg, asked.Load())
	}
	res, body := guest.raw(feedImg, nil)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" || body != pic.String() {
		t.Fatalf("the kept image: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	// fetched again: the kept image is used, not loaded again
	admin.must("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/refresh", car.ID), nil, nil, 204)
	if asked.Load() != 1 {
		t.Fatalf("the image was loaded again: %d", asked.Load())
	}
}
