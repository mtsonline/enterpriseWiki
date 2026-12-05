package server_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestCarouselPrivateFeedsNeedBothStages: feeds on internal addresses need
// feeds.allow_private in config.yaml (first stage) and the setting of the
// carousel (second stage, a setting of each carousel). The setting alone,
// which an administrator can switch in the interface, never reaches the
// internal network; it can only be switched on while config.yaml allows
// internal addresses, also through the element API.
func TestCarouselPrivateFeedsNeedBothStages(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var hits atomic.Int64 // requests that reached the internal feed
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, `<rss version="2.0"><channel><item><title>Intranet news</title><link>https://example.org/n</link><guid>n1</guid></item></channel></rss>`)
	}))
	defer feed.Close()
	var c struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/x/core.carousel/carousels", map[string]any{"name": "Intranet", "position": "content-top", "enabled": true,
		"feed_items": 5, "feeds": []string{feed.URL + "/rss"}}, &c, 201)
	setConfig := func(allow bool) {
		t.Helper()
		if err := e.app.Config.UpdateTrusted(func(x *config.Config) error { x.Feeds.AllowPrivate = allow; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	body := func(on bool) map[string]any {
		return map[string]any{"name": "Intranet", "position": "content-top", "enabled": true, "feed_items": 5, "feeds": []string{feed.URL + "/rss"}, "allow_private": on}
	}
	setSetting := func(on bool) int {
		t.Helper()
		return admin.do("PUT", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d", c.ID), body(on), nil)
	}
	type state struct {
		Feeds []struct {
			FetchedAt string `json:"fetched_at"`
			Error     string `json:"error"`
			Items     int    `json:"items"`
		} `json:"feeds"`
	}
	fetchedAt := func() string {
		var s state
		admin.must("GET", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", c.ID), nil, &s, 200)
		if len(s.Feeds) == 0 {
			return ""
		}
		return s.Feeds[0].FetchedAt
	}
	// (the fetch after creating it)
	for deadline := time.Now().Add(15 * time.Second); fetchedAt() == ""; {
		if time.Now().After(deadline) {
			t.Fatal("the fetch after creating did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// the setting can only be switched on while the configuration allows
	// internal addresses; a setting that is on stays when they are blocked.
	// Saving a carousel fetches its feeds in the background: wait for that
	// fetch (the feed state changes) before the configuration changes.
	stage := func(cfg, setting bool) {
		t.Helper()
		setConfig(true)
		before := fetchedAt()
		if code := setSetting(setting); code != 200 {
			t.Fatalf("setting %v: %d", setting, code)
		}
		for deadline := time.Now().Add(15 * time.Second); fetchedAt() == before; {
			if time.Now().After(deadline) {
				t.Fatal("the fetch after saving did not finish")
			}
			time.Sleep(20 * time.Millisecond)
		}
		setConfig(cfg)
	}
	refresh := func() (int, state) {
		t.Helper()
		code := admin.do("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/refresh", c.ID), nil, nil)
		var s state
		admin.must("GET", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", c.ID), nil, &s, 200)
		if len(s.Feeds) != 1 {
			t.Fatalf("feed state: %+v", s)
		}
		return code, s
	}
	for _, tc := range []struct {
		name         string
		cfg, setting bool
	}{{"setting only", false, true}, {"configuration only", true, false}, {"neither", false, false}} {
		stage(tc.cfg, tc.setting)
		n := hits.Load()
		code, s := refresh()
		if code != 400 || hits.Load() != n {
			t.Fatalf("%s: internal feed fetched (status %d, %d requests, %+v)", tc.name, code, hits.Load()-n, s)
		}
		if !strings.Contains(s.Feeds[0].Error, "feeds.allow_private") || !strings.Contains(s.Feeds[0].Error, "carousel settings") {
			t.Fatalf("%s: the error does not name both switches: %q", tc.name, s.Feeds[0].Error)
		}
	}
	stage(true, true)
	if code, s := refresh(); code != 204 || s.Feeds[0].Items != 1 || s.Feeds[0].Error != "" {
		t.Fatalf("both stages: status %d, %+v", code, s)
	}

	// the switch itself: refused while config.yaml blocks internal
	// addresses, unless it is on already; switching off always works
	setConfig(false)
	if code := setSetting(true); code != 200 {
		t.Fatalf("keeping the setting on while blocked: %d", code)
	}
	if code := setSetting(false); code != 200 {
		t.Fatalf("switching off while blocked: %d", code)
	}
	code, refused := admin.rawJSON("PUT", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d", c.ID), body(true))
	errObj, _ := refused["error"].(map[string]any)
	msg, _ := errObj["message"].(string)
	if code != 400 || !strings.Contains(msg, "feeds.allow_private") {
		t.Fatalf("switching on while config.yaml blocks: %d %q", code, msg)
	}
	var cur struct {
		AllowPrivate bool `json:"allow_private"`
	}
	var list []struct {
		ID           int64 `json:"id"`
		AllowPrivate bool  `json:"allow_private"`
	}
	admin.must("GET", "/api/v1/x/core.carousel/carousels", nil, &list, 200)
	for _, x := range list {
		if x.ID == c.ID {
			cur.AllowPrivate = x.AllowPrivate
		}
	}
	if cur.AllowPrivate {
		t.Fatal("the refused setting was saved")
	}
	// the same through the element API (the guard of the type)
	if code := admin.do("PUT", fmt.Sprintf("/api/v1/elements/%d", c.ID), map[string]any{"lang": "en", "title": "Intranet",
		"body": map[string]any{"position": "content-top", "audience": "all", "max_slides": 10, "feed_items": 5, "enabled": true, "allow_private": true}}, nil); code != 400 {
		t.Fatalf("switching on through the element API while config.yaml blocks: %d", code)
	}
	// a second carousel cannot have it on from the start either
	if code := admin.do("POST", "/api/v1/x/core.carousel/carousels", map[string]any{"name": "Other", "enabled": true, "allow_private": true}, nil); code != 400 {
		t.Fatalf("a new carousel with internal feeds while config.yaml blocks: %d", code)
	}
}
