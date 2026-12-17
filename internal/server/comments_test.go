package server_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// commenting are the single permissions of comments in the template Reader
// (rules of tests that comment give them along with the core bits).
var commenting = []string{"core.comments.read", "core.comments.write", "core.comments.edit_own", "core.comments.delete_own"}

func TestComments(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var root cat
	admin.must("POST", "/api/v1/categories", map[string]any{"guest_visible": true, "titles": map[string]string{"en": "Team"}}, &root, 201)
	var el elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": root.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>x</p>")}, &el, 201)
	// reading, writing and editing own comments, but not deleting them
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", root.ID), map[string]any{"subject_type": "authenticated", "permissions": 1,
		"actions": []string{"core.comments.read", "core.comments.write", "core.comments.edit_own"}}, nil, 201)
	var bob idResp
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": "Bob-Passw0rd!x", "display_name": "Bob"}, &bob, 201)
	bobc := e.client()
	bobc.login("bob", "Bob-Passw0rd!x")
	guest := e.client()
	base := fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", el.ID)
	// guests may read the first level (default guest right), but not comment
	var gl struct {
		CanComment bool `json:"can_comment"`
	}
	guest.must("GET", base, nil, &gl, 200)
	if gl.CanComment {
		t.Fatal("guest may comment")
	}
	if got := guest.do("POST", base, map[string]any{"body": "spam"}, nil); got != 401 {
		t.Fatalf("guest comments: %d", got)
	}
	type comment struct {
		ID        int64  `json:"id"`
		ParentID  *int64 `json:"parent_id"`
		HTML      string `json:"html"`
		Body      string `json:"body"`
		CanEdit   bool   `json:"can_edit"`
		CanDelete bool   `json:"can_delete"`
		DeletedAt any    `json:"deleted_at"`
	}
	var c1, c2, c3 comment
	// comments are small pages (decision of the project owner of
	// 17.12.2026): Markdown and blocks, sanitized; their ids carry the id of
	// the comment, their headings sit below the heading of the comments
	bobc.must("POST", base, map[string]any{"body": "Looks **good** <script>x</script>\\\nsee https://example.com/a?b=1&c=2.\n\n# Main {#main}\n\n[up](#main)\n\n::toc\n"}, &c1, 201)
	for _, want := range []string{"<strong>good</strong>", `<a href="https://example.com/a?b=1&amp;c=2"`, "<br", fmt.Sprintf(`<h3 id="c%d-h-main">Main</h3>`, c1.ID), fmt.Sprintf(`href="#c%d-h-main"`, c1.ID)} {
		if !strings.Contains(c1.HTML, want) {
			t.Errorf("comment html without %s: %s", want, c1.HTML)
		}
	}
	if strings.Contains(c1.HTML, "script") || strings.Contains(c1.HTML, `id="main"`) {
		t.Fatalf("comment html: %s", c1.HTML)
	}
	admin.must("POST", base, map[string]any{"body": "Thanks", "parent_id": c1.ID}, &c2, 201)
	bobc.must("POST", base, map[string]any{"body": "Reply to reply", "parent_id": c2.ID}, &c3, 201)
	if c3.ParentID == nil || *c3.ParentID != c1.ID {
		t.Fatalf("reply not attached to thread: %+v", c3)
	}
	if got := bobc.do("PUT", fmt.Sprintf("/api/v1/x/core.comments/comments/%d", c2.ID), map[string]any{"body": "hijack"}, nil); got != 403 {
		t.Fatalf("bob edits admin's comment: %d", got)
	}
	if got := bobc.do("DELETE", fmt.Sprintf("/api/v1/x/core.comments/comments/%d", c2.ID), nil, nil); got != 403 {
		t.Fatalf("bob deletes admin's comment: %d", got)
	}
	bobc.must("PUT", fmt.Sprintf("/api/v1/x/core.comments/comments/%d", c1.ID), map[string]any{"body": "Edited"}, nil, 200)
	// deleting the own comment needs core.comments.delete_own (in the
	// template reader); the rule here gives only view
	if got := bobc.do("DELETE", fmt.Sprintf("/api/v1/x/core.comments/comments/%d", c3.ID), nil, nil); got != 403 {
		t.Fatalf("bob deletes his comment without delete_own: %d", got)
	}
	var bobRule struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", root.ID), map[string]any{"subject_type": "user", "subject_id": bob.ID, "permissions": 1,
		"actions": []string{"core.comments.delete_own"}}, &bobRule, 201)
	if got := bobc.do("DELETE", fmt.Sprintf("/api/v1/x/core.comments/comments/%d", c2.ID), nil, nil); got != 403 {
		t.Fatalf("delete_own lets bob delete the comment of another: %d", got)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", bobRule.ID), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("/api/v1/x/core.comments/comments/%d", c1.ID), nil, nil, 204)
	var list struct {
		Comments   []comment `json:"comments"`
		CanComment bool      `json:"can_comment"`
	}
	bobc.must("GET", base, nil, &list, 200)
	if len(list.Comments) != 3 || list.Comments[0].DeletedAt == nil || list.Comments[0].Body != "" || !list.CanComment {
		t.Fatalf("list after delete: %+v", list)
	}
	// with core.comments.delete_own bob deletes his own comment
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", root.ID), map[string]any{"subject_type": "user", "subject_id": bob.ID, "permissions": 1,
		"actions": []string{"core.comments.delete_own"}}, nil, 201)
	bobc.must("DELETE", fmt.Sprintf("/api/v1/x/core.comments/comments/%d", c3.ID), nil, nil, 204)
	var audit struct {
		Entries []struct {
			Action string `json:"action"`
		} `json:"entries"`
	}
	admin.must("GET", "/api/v1/admin/audit/search?entity_type=comment", nil, &audit, 200)
	if len(audit.Entries) < 5 {
		t.Fatalf("comment changes not audited: %+v", audit)
	}
	// each single permission on its own: a page where all signed-in people
	// only view, bob writes without reading, carol reads without writing
	var only elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": root.ID, "type": "core.html", "title": "Only", "body": htmlBody("<p>x</p>")}, &only, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", only.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", only.ID), map[string]any{"subject_type": "user", "subject_id": bob.ID, "permissions": 1,
		"actions": []string{"core.comments.write"}}, nil, 201)
	var carol idResp
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "carol", "password": "Carol-Passw0rd!x", "display_name": "Carol"}, &carol, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", only.ID), map[string]any{"subject_type": "user", "subject_id": carol.ID, "permissions": 1,
		"actions": []string{"core.comments.read"}}, nil, 201)
	carolc := e.client()
	carolc.login("carol", "Carol-Passw0rd!x")
	ob := fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", only.ID)
	var first comment
	admin.must("POST", ob, map[string]any{"body": "First"}, &first, 201)
	var seen struct {
		Comments   []comment `json:"comments"`
		CanRead    bool      `json:"can_read"`
		CanComment bool      `json:"can_comment"`
	}
	bobc.must("GET", ob, nil, &seen, 200)
	if seen.CanRead || len(seen.Comments) != 0 || !seen.CanComment {
		t.Fatalf("writing without reading: %+v", seen)
	}
	var mine comment
	bobc.must("POST", ob, map[string]any{"body": "Blind"}, &mine, 201)
	if mine.CanEdit || mine.CanDelete {
		t.Fatalf("own comment editable without edit_own/delete_own: %+v", mine)
	}
	if got := bobc.do("POST", ob, map[string]any{"body": "Re", "parent_id": first.ID}, nil); got != 400 {
		t.Fatalf("replying without reading: %d", got)
	}
	if got := bobc.do("PUT", fmt.Sprintf("/api/v1/x/core.comments/comments/%d", mine.ID), map[string]any{"body": "x"}, nil); got != 403 {
		t.Fatalf("editing the own comment without edit_own: %d", got)
	}
	if got := bobc.do("GET", fmt.Sprintf("/api/v1/x/core.reactions/comment/%d", first.ID), nil, nil); got != 404 {
		t.Fatalf("reactions of a comment bob may not read: %d", got)
	}
	carolc.must("GET", ob, nil, &seen, 200)
	if !seen.CanRead || len(seen.Comments) != 2 || seen.CanComment {
		t.Fatalf("reading without writing: %+v", seen)
	}
	if got := carolc.do("POST", ob, map[string]any{"body": "x"}, nil); got != 403 {
		t.Fatalf("commenting without write: %d", got)
	}
}

func TestCommentNotifications(t *testing.T) {
	e := setup(t)
	c := &capture{}
	e.app.Mail.SetTransport(c)
	admin := e.client()
	admin.login("admin", adminPW)
	var root, secret cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &root, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": root.ID, "titles": map[string]string{"en": "Board"}}, &secret, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", root.ID), map[string]any{"subject_type": "authenticated", "permissions": 7, "actions": commenting}, nil, 201)
	closed(t, admin, secret.ID)
	for _, n := range []string{"amy", "bo"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Passw0rd!Passw0rd", "display_name": n, "email": n + "@example.com"}, nil, 201)
	}
	amy, bo := e.client(), e.client()
	amy.login("amy", "Passw0rd!Passw0rd")
	bo.login("bo", "Passw0rd!Passw0rd")
	var el elem
	amy.must("POST", "/api/v1/elements", map[string]any{"category_id": root.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>x</p>")}, &el, 201)
	var c1 struct {
		ID int64 `json:"id"`
	}
	bo.must("POST", fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", el.ID), map[string]any{"body": "Looks good"}, &c1, 201)
	amy.must("POST", fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", el.ID), map[string]any{"body": "Thanks!", "parent_id": c1.ID}, nil, 201)
	e.flushMail(t)
	if !c.find("amy@example.com", "bo commented on") || !c.find("bo@example.com", "amy commented on") || c.find("amy@example.com", "Thanks!") {
		t.Fatalf("comment notifications: %d", c.count())
	}
	// a page whose people view and comment, but do not read the comments:
	// its creator is not told about a comment
	var blind elem
	amy.must("POST", "/api/v1/elements", map[string]any{"category_id": root.ID, "type": "core.html", "title": "Blind", "body": htmlBody("<p>x</p>")}, &blind, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", blind.ID), map[string]any{"subject_type": "authenticated", "permissions": 1,
		"actions": []string{"core.comments.write"}}, nil, 201)
	before := c.count()
	bo.must("POST", fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", blind.ID), map[string]any{"body": "Unseen"}, nil, 201)
	e.flushMail(t)
	if c.count() != before {
		t.Fatal("notification about a comment the recipient may not read")
	}
	// a page in a hidden category: commenters' notifications only go to users who can see it
	var hidden elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": secret.ID, "type": "core.html", "title": "Secret", "body": htmlBody("<p>x</p>")}, &hidden, 201)
	if _, err := e.app.DB.Exec(context.Background(), `UPDATE elements SET created_by=(SELECT id FROM users WHERE username='bo') WHERE id=$1`, hidden.ID); err != nil {
		t.Fatal(err)
	}
	n := c.count()
	admin.must("POST", fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", hidden.ID), map[string]any{"body": "internal"}, nil, 201)
	e.flushMail(t)
	if c.count() != n {
		t.Fatal("notification about a page the recipient cannot see")
	}
}
