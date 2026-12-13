package server_test

import (
	"fmt"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestCommentModeration: approval of comments set on the site, a category
// and a page (the nearest counts); a waiting comment is seen by its author
// and the moderators only, and its notifications follow the approval.
// Guests comment only where their rules allow it, give a name, are limited
// per network and hour, and their comments always wait.
func TestCommentModeration(t *testing.T) {
	e := setupWith(t, func(c *config.Config) {
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits["core.comments.guest_per_hour"] = 2
	})
	mails := &capture{}
	e.app.Mail.SetTransport(mails)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Talk"}}, &c, 201)
	pw := "Passw0rd!Passw0rd"
	ids := map[string]int64{}
	clients := map[string]*client{}
	for _, n := range []string{"amy", "bo", "mod"} {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		ids[n] = u.ID
	}
	rules := fmt.Sprintf("/api/v1/categories/%d/acl", c.ID)
	admin.must("POST", rules, map[string]any{"subject_type": "authenticated", "permissions": 1 | 2 | 4, "actions": commenting}, nil, 201)
	admin.must("POST", rules, map[string]any{"subject_type": "user", "subject_id": ids["mod"], "permissions": 1, "actions": []string{"core.comments.moderate"}}, nil, 201)
	for _, n := range []string{"amy", "bo", "mod"} {
		clients[n] = e.client()
		clients[n].login(n, pw)
	}
	amy, bo, mod := clients["amy"], clients["bo"], clients["mod"]
	var page elem
	amy.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>x</p>")}, &page, 201)
	list := fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", page.ID)
	type comment struct {
		ID      int64 `json:"id"`
		Pending bool  `json:"pending"`
		Guest   bool  `json:"guest"`
	}
	var listed struct {
		Comments    []comment `json:"comments"`
		CanModerate bool      `json:"can_moderate"`
		Moderated   bool      `json:"moderated"`
	}
	seen := func(cl *client, id int64) bool {
		t.Helper()
		cl.must("GET", list, nil, &listed, 200)
		for _, x := range listed.Comments {
			if x.ID == id {
				return true
			}
		}
		return false
	}
	// off by default: visible at once
	var first comment
	bo.must("POST", list, map[string]any{"body": "First"}, &first, 201)
	if first.Pending || !seen(amy, first.ID) {
		t.Fatalf("comment without moderation: %+v", first)
	}
	// only moderators switch it on, for the category
	moderation := "/api/v1/x/core.comments/moderation"
	if code := bo.do("PUT", moderation, map[string]any{"category_id": c.ID, "moderated": true}, nil); code != 403 {
		t.Fatalf("switching moderation without the permission: %d", code)
	}
	mod.must("PUT", moderation, map[string]any{"category_id": c.ID, "moderated": true}, nil, 200)
	e.flushMail(t)
	before := mails.count()
	var waiting comment
	bo.must("POST", list, map[string]any{"body": "Second"}, &waiting, 201)
	e.flushMail(t)
	if !waiting.Pending || mails.count() != before {
		t.Fatalf("a waiting comment: %+v, mails before approval: %d", waiting, mails.count()-before)
	}
	if seen(amy, waiting.ID) || !seen(bo, waiting.ID) || !seen(mod, waiting.ID) || !listed.CanModerate {
		t.Fatal("a waiting comment is seen by others than its author and the moderators")
	}
	// replies and reactions only on visible comments
	if code := amy.do("POST", list, map[string]any{"body": "Re", "parent_id": waiting.ID}, nil); code != 400 {
		t.Fatalf("reply to a waiting comment: %d", code)
	}
	approve := fmt.Sprintf("/api/v1/x/core.comments/comments/%d/approve", waiting.ID)
	if code := amy.do("POST", approve, nil, nil); code != 403 && code != 404 {
		t.Fatalf("approving without moderating: %d", code)
	}
	mod.must("POST", approve, nil, nil, 200)
	if code := mod.do("POST", approve, nil, nil); code != 409 {
		t.Fatalf("approving twice: %d", code)
	}
	e.flushMail(t)
	if !seen(amy, waiting.ID) || mails.count() == before {
		t.Fatal("an approved comment is not visible or not announced")
	}
	// the page decides otherwise than its category
	var setting struct {
		Moderated bool   `json:"moderated"`
		From      string `json:"from"`
	}
	mod.must("PUT", moderation, map[string]any{"element_id": page.ID, "moderated": false}, &setting, 200)
	if setting.Moderated || setting.From != "element" {
		t.Fatalf("setting of the page: %+v", setting)
	}
	var third comment
	bo.must("POST", list, map[string]any{"body": "Third"}, &third, 201)
	if third.Pending {
		t.Fatal("the setting of the page does not count")
	}
	mod.must("PUT", moderation, map[string]any{"element_id": page.ID, "moderated": nil}, &setting, 200)
	if !setting.Moderated || setting.From != "category" {
		t.Fatalf("back to the category: %+v", setting)
	}
	// the whole site: only with core.comments.settings
	if code := mod.do("PUT", "/api/v1/x/core.comments/settings", map[string]any{"moderation": true}, nil); code != 403 {
		t.Fatalf("site setting without the permission: %d", code)
	}

	// guests: only with the permission, a name, the limit; always waiting
	guest := e.client()
	if code := guest.do("POST", list, map[string]any{"body": "Hi", "name": "Gus"}, nil); code != 401 {
		t.Fatalf("guest comments without a rule: %d", code)
	}
	admin.must("POST", rules, map[string]any{"subject_type": "guest", "permissions": 1, "actions": []string{"core.comments.read", "core.comments.write"}}, nil, 201)
	mod.must("PUT", moderation, map[string]any{"category_id": c.ID, "moderated": false}, nil, 200)
	if code := guest.do("POST", list, map[string]any{"body": "Hi"}, nil); code != 400 {
		t.Fatalf("guest comment without a name: %d", code)
	}
	var g comment
	guest.must("POST", list, map[string]any{"body": "Hi", "name": "Gus"}, &g, 201)
	if !g.Pending || !g.Guest {
		t.Fatalf("a comment of a guest does not wait: %+v", g)
	}
	if seen(guest, g.ID) || seen(amy, g.ID) || !seen(mod, g.ID) {
		t.Fatal("a waiting comment of a guest is visible")
	}
	guest.must("POST", list, map[string]any{"body": "Again", "name": "Gus"}, nil, 201)
	if code := guest.do("POST", list, map[string]any{"body": "Third", "name": "Gus"}, nil); code != 429 {
		t.Fatalf("more comments of guests than the limit: %d", code)
	}
	mod.must("POST", fmt.Sprintf("/api/v1/x/core.comments/comments/%d/approve", g.ID), nil, nil, 200)
	if !seen(guest, g.ID) {
		t.Fatal("an approved comment of a guest is not visible to guests")
	}
}
