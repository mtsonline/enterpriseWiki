package server_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestCarousel covers carousels at positions, own slides, news published
// with the publish option, visibility of news and external feeds.
func TestCarousel(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, `<rss version="2.0"><channel><item><title>External item</title><link>https://example.org/x</link><guid>x1</guid><pubDate>Mon, 02 Nov 2026 10:00:00 +0100</pubDate></item></channel></rss>`)
	}))
	defer feed.Close()
	type car struct {
		ID int64 `json:"id"`
	}
	var c car
	// feeds on internal addresses are blocked until allowed
	admin.must("POST", "/api/v1/x/core.carousel/carousels", map[string]any{"name": "Home", "position": "content-top", "feeds": []string{feed.URL + "/rss"}, "enabled": true}, &c, 201)
	if code := admin.do("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/refresh", c.ID), nil, nil); code < 400 {
		t.Fatalf("internal feed fetched without allow_private: %d", code)
	}
	// both stages: config.yaml and the carousel setting (see TestCarouselPrivateFeedsNeedBothStages)
	if err := e.app.Config.UpdateTrusted(func(x *config.Config) error { x.Feeds.AllowPrivate = true; return nil }); err != nil {
		t.Fatal(err)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d", c.ID), map[string]any{"name": "Home", "position": "content-top", "feeds": []string{feed.URL + "/rss"}, "enabled": true, "allow_private": true}, nil, 200)
	admin.must("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/refresh", c.ID), nil, nil, 204)
	admin.must("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", c.ID), map[string]any{"title": "Welcome", "text": "Hello", "link": "/search"}, nil, 201)
	if code := admin.do("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", c.ID), map[string]any{"title": "Bad", "link": "javascript:alert(1)"}, nil); code != 400 {
		t.Fatalf("unsafe link accepted: %d", code)
	}
	if code := admin.do("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", c.ID), map[string]any{"title": "No alt", "image": "/api/v1/files/abc"}, nil); code != 400 {
		t.Fatalf("image without alternative text accepted: %d", code)
	}
	// news: a draft published with the option "as news"; in a category guests cannot see
	var secret cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Internal"}}, &secret, 201)
	var d struct{ ID int64 }
	admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": secret.ID, "type": "core.html", "title": "Big news", "body": htmlBody("<p>The new building opens on Monday.</p>")}, &d, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/drafts/%d/publish", d.ID), map[string]any{"options": map[string]any{"core.carousel": map[string]any{"carousels": []int64{c.ID}}}}, nil, 200)
	type shown []struct {
		Slides []struct {
			Kind  string `json:"kind"`
			Title string `json:"title"`
			Text  string `json:"text"`
			Link  string `json:"link"`
		} `json:"slides"`
	}
	var s shown
	admin.must("GET", "/api/v1/x/core.carousel/shown?lang=en", nil, &s, 200)
	kinds := []string{}
	for _, x := range s[0].Slides {
		kinds = append(kinds, x.Kind+":"+x.Title)
	}
	if strings.Join(kinds, ",") != "news:Big news,manual:Welcome,feed:External item" {
		t.Fatalf("slides: %v", kinds)
	}
	if !strings.Contains(s[0].Slides[0].Text, "new building") || !strings.HasPrefix(s[0].Slides[0].Link, "/") || strings.HasPrefix(s[0].Slides[0].Link, "/e/") {
		t.Fatalf("news slide: %+v", s[0].Slides[0])
	}
	guest := e.client()
	guest.must("GET", "/api/v1/x/core.carousel/shown?lang=en", nil, &s, 200)
	for _, x := range s[0].Slides {
		if x.Kind == "news" {
			t.Fatal("guest sees news of an internal page")
		}
	}
	// audience: only signed-in users
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d", c.ID), map[string]any{"name": "Home", "position": "content-top", "audience": "users", "feeds": []string{feed.URL + "/rss"}, "enabled": true}, nil, 200)
	guest.must("GET", "/api/v1/x/core.carousel/shown", nil, &s, 200)
	if len(s) != 0 {
		t.Fatalf("guest sees a carousel for users: %+v", s)
	}
	// no fixed position: only where it is placed; an invalid position is refused
	var free struct {
		ID       int64  `json:"id"`
		Position string `json:"position"`
	}
	admin.must("POST", "/api/v1/x/core.carousel/carousels", map[string]any{"name": "Placed only", "position": "", "enabled": true}, &free, 201)
	if free.Position != "" {
		t.Fatalf("placed-only carousel got position %q", free.Position)
	}
	if code := admin.do("POST", "/api/v1/x/core.carousel/carousels", map[string]any{"name": "Bad", "position": "Top Bar"}, nil); code != 400 {
		t.Fatalf("invalid position: %d", code)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d", free.ID), nil, nil, 204)
	// permissions
	pw := "Passw0rd!Passw0rd"
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "car", "password": pw, "display_name": "Car", "roles": []int64{}}, nil, 201)
	u := e.client()
	u.login("car", pw)
	if code := u.do("POST", "/api/v1/x/core.carousel/carousels", map[string]any{"name": "X", "position": "sidebar"}, nil); code != 403 {
		t.Fatalf("carousel created without permission: %d", code)
	}
	var targets []any
	u.must("GET", "/api/v1/x/core.carousel/targets", nil, &targets, 200)
	if len(targets) != 0 {
		t.Fatalf("targets without permission: %+v", targets)
	}
}

// TestCarouselElements: carousels are elements of the type core.carousel
// (decision of the project owner, 01.12.2026). A new carousel lies in the
// category Website with the rule that everybody may view it; a carousel
// of a closed category is shown only to who may view it, and news can be
// published only to carousels one may view; its slides are changed only
// with core.carousel.manage and the permission to edit the element; the
// trash keeps slides and placements; one language.
func TestCarouselElements(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	guest := e.client()
	type car struct {
		ID         int64 `json:"id"`
		CategoryID int64 `json:"category_id"`
	}
	var site, board car
	admin.must("POST", "/api/v1/x/core.carousel/carousels", map[string]any{"name": "Home", "position": "content-top", "enabled": true}, &site, 201)
	if site.CategoryID != 0 {
		t.Fatalf("a new carousel lies in the category Website: %+v", site)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", site.ID), map[string]any{"title": "Welcome", "text": "Hello"}, nil, 201)
	var closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board"}}, &closed, 201)
	admin.must("POST", "/api/v1/x/core.carousel/carousels", map[string]any{"name": "Board", "category_id": closed.ID, "position": "content-top", "enabled": true}, &board, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", board.ID), map[string]any{"title": "Minutes", "text": "Secret"}, nil, 201)
	shown := func(c *client) map[int64]bool {
		t.Helper()
		var list []car
		c.must("GET", "/api/v1/x/core.carousel/shown", nil, &list, 200)
		m := map[int64]bool{}
		for _, x := range list {
			m[x.ID] = true
		}
		return m
	}
	if s := shown(guest); !s[site.ID] || s[board.ID] {
		t.Fatalf("a guest sees %v (site %d, closed %d)", s, site.ID, board.ID)
	}

	// cara manages carousels (the permission) and edits only the one of the
	// Website (a rule on the element)
	var role, cara struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Carousels", "permissions": []string{"core.carousel.manage", "core.carousel.publish"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "cara", "password": "Cara-Passw0rd!xy", "roles": []int64{role.ID}}, &cara, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", site.ID), map[string]any{"subject_type": "user", "subject_id": cara.ID, "permissions": 1 | 2}, nil, 201)
	cc := e.client()
	cc.login("cara", "Cara-Passw0rd!xy")
	cc.must("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", site.ID), map[string]any{"title": "From cara"}, nil, 201)
	for _, path := range []string{"slides", "refresh"} {
		method := "POST"
		var body any = map[string]any{"title": "Intruder"}
		if path == "refresh" {
			body = nil
		}
		if c := cc.do(method, fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/%s", board.ID, path), body, nil); c != 403 && c != 404 {
			t.Fatalf("cara %s on the closed carousel: %d", path, c)
		}
	}
	if c := cc.do("GET", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", board.ID), nil, nil); c != 403 && c != 404 {
		t.Fatalf("cara reads the slides of the closed carousel: %d", c)
	}
	var mine []car
	cc.must("GET", "/api/v1/x/core.carousel/carousels", nil, &mine, 200)
	cc.must("GET", "/api/v1/x/core.carousel/targets", nil, &mine, 200)
	for _, x := range mine {
		if x.ID == board.ID {
			t.Fatalf("cara is offered the closed carousel: %+v", mine)
		}
	}
	// news to a carousel cara may not view: nothing is added
	var page elem
	// (a category of her own: rules of the Website would let her view
	// everything, the closed carousel too)
	var news elem
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "News"}}, &news, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", news.ID), map[string]any{"subject_type": "user", "subject_id": cara.ID, "permissions": 1 | 2 | 4}, nil, 201)
	var d struct{ ID int64 }
	cc.must("POST", "/api/v1/drafts", map[string]any{"category_id": news.ID, "type": "core.html", "title": "Cara news", "body": htmlBody("<p>x</p>")}, &d, 201)
	cc.must("POST", fmt.Sprintf("/api/v1/drafts/%d/publish", d.ID), map[string]any{"options": map[string]any{"core.carousel": map[string]any{"carousels": []int64{board.ID, site.ID}}}}, &page, 200)
	var n int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM plugin_carousel_slides WHERE kind='news' AND carousel_element_id=$1`, board.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("news published to a carousel cara may not view: %d %v", n, err)
	}
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM plugin_carousel_slides WHERE kind='news' AND carousel_element_id=$1`, site.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("news in the carousel of the Website: %d %v", n, err)
	}
	// cara may view the closed carousel now, but not edit it: its slides stay closed to her
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", board.ID), map[string]any{"subject_type": "user", "subject_id": cara.ID, "permissions": 1}, nil, 201)
	if c := cc.do("POST", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/slides", board.ID), map[string]any{"title": "Intruder"}, nil); c != 403 {
		t.Fatalf("cara adds a slide to a carousel she may only view: %d", c)
	}
	if c := cc.do("PUT", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d/order", board.ID), map[string]any{"slides": []int64{}}, nil); c != 403 {
		t.Fatalf("cara orders the slides of a carousel she may only view: %d", c)
	}
	// someone with the permission of the element but not core.carousel.manage
	var ed struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "edc", "password": "Edc-Passw0rd!xyz"}, &ed, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", site.ID), map[string]any{"subject_type": "user", "subject_id": ed.ID, "permissions": 1 | 2}, nil, 201)
	ec := e.client()
	ec.login("edc", "Edc-Passw0rd!xyz")
	if c := ec.do("PUT", fmt.Sprintf("/api/v1/elements/%d", site.ID), map[string]any{"lang": "en", "title": "Mine",
		"body": map[string]any{"position": "content-top", "audience": "all", "max_slides": 10, "feed_items": 5, "enabled": true}}, nil); c != 403 {
		t.Fatalf("a carousel changed without core.carousel.manage: %d", c)
	}
	// one language
	if c := admin.do("PUT", fmt.Sprintf("/api/v1/elements/%d", site.ID), map[string]any{"lang": "de", "title": "Start",
		"body": map[string]any{"position": "content-top", "audience": "all", "max_slides": 10, "feed_items": 5, "enabled": true}}, nil); c != 400 {
		t.Fatalf("a translation of a carousel: %d", c)
	}

	// the trash keeps slides and placements; restoring brings them back
	admin.must("PUT", "/api/v1/placements/site?template=theme.wiki", map[string]any{"placements": []map[string]any{
		{"block": fmt.Sprintf("core.carousel/%d", site.ID), "position": "footer", "sort": 1}}}, nil, 200)
	admin.must("DELETE", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d", site.ID), nil, nil, 204)
	if shown(guest)[site.ID] {
		t.Fatal("a carousel in the trash is shown")
	}
	admin.must("POST", fmt.Sprintf("/api/v1/trash/element/%d/restore", site.ID), nil, nil, 204)
	if !shown(guest)[site.ID] {
		t.Fatal("the restored carousel is not shown")
	}
	if err := e.app.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM plugin_carousel_slides WHERE carousel_element_id=$1) + (SELECT count(*) FROM placements WHERE block=$2)`,
		site.ID, fmt.Sprintf("core.carousel/%d", site.ID)).Scan(&n); err != nil || n != 4 {
		t.Fatalf("slides and placement of the restored carousel: %d %v", n, err)
	}
	// deleted for good: slides and placements go with it
	admin.must("DELETE", fmt.Sprintf("/api/v1/x/core.carousel/carousels/%d", site.ID), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("/api/v1/trash/element/%d", site.ID), nil, nil, 204)
	if err := e.app.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM plugin_carousel_slides WHERE carousel_element_id=$1) + (SELECT count(*) FROM placements WHERE block=$2)`,
		site.ID, fmt.Sprintf("core.carousel/%d", site.ID)).Scan(&n); err != nil || n != 0 {
		t.Fatalf("slides and placement of a carousel deleted for good: %d %v", n, err)
	}
}
