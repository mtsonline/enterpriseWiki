package server_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// TestTransferManagement: "transfer management" (decision of the project
// owner, 01.12.2026) gives a rule of a category or a page to another
// person, group or role with the same permissions. Only someone who may
// change the rule transfers it, only to subjects they may list, never to
// someone who has a rule there already, and on a page nobody locks
// themselves out. Adding a rule follows the same rule for whom it may be
// for: a subject outside the caller's view gets the same answer as one that
// does not exist.
func TestTransferManagement(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type obj struct {
		ID int64 `json:"id"`
	}
	var cat obj
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Projects"}}, &cat, 201)
	var team obj
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Team"}, &team, 201)
	users := map[string]int64{}
	clients := map[string]*client{}
	for _, n := range []string{"lea", "bob", "cid"} {
		var u obj
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Passw0rd!Passw0rd", "email": n + "@example.com"}, &u, 201)
		users[n] = u.ID
	}
	// lea and bob are in the team; cid is not
	for _, n := range []string{"lea", "bob"} {
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", users[n]), map[string]any{"groups": []int64{team.ID}}, nil, 200)
	}
	for n := range users {
		clients[n] = e.client()
		clients[n].login(n, "Passw0rd!Passw0rd")
	}
	lea, bob := clients["lea"], clients["bob"]
	manages := func(c *client) bool {
		return c.do("GET", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), nil, nil) == 200
	}
	var leaRule obj
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "user", "subject_id": users["lea"], "permissions": 1 | 16}, &leaRule, 201)
	if !manages(lea) || manages(bob) {
		t.Fatal("setup: lea manages, bob does not")
	}
	transfer := func(c *client, rule int64, to map[string]any, want int) {
		t.Helper()
		if code := c.do("POST", fmt.Sprintf("/api/v1/acl/%d/transfer", rule), to, nil); code != want {
			t.Fatalf("transfer rule %d to %v: %d, want %d", rule, to, code, want)
		}
	}
	// bob cannot transfer what he cannot change
	transfer(bob, leaRule.ID, map[string]any{"subject_type": "user", "subject_id": users["bob"]}, 404)
	// cid may read the category, not manage it: he cannot transfer either
	var cidView obj
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "user", "subject_id": users["cid"], "permissions": 1}, &cidView, 201)
	transfer(clients["cid"], leaRule.ID, map[string]any{"subject_type": "user", "subject_id": users["cid"]}, 403)
	admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", cidView.ID), nil, nil, 204)
	// lea transfers her management to bob: the same permissions, now his
	transfer(lea, leaRule.ID, map[string]any{"subject_type": "user", "subject_id": users["lea"]}, 400)
	transfer(lea, leaRule.ID, map[string]any{"subject_type": "user", "subject_id": users["bob"]}, 200)
	if manages(lea) || !manages(bob) {
		t.Fatal("the management did not go from lea to bob")
	}
	var acl struct {
		Own []struct {
			ID          int64  `json:"id"`
			SubjectID   *int64 `json:"subject_id"`
			Permissions int    `json:"permissions"`
			GrantedBy   *int64 `json:"granted_by"`
		} `json:"own"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), nil, &acl, 200)
	if len(acl.Own) != 2 { // the creator's and bob's
		t.Fatalf("rules after the transfer: %+v", acl.Own)
	}
	for _, r := range acl.Own {
		if r.ID == leaRule.ID && (r.Permissions != 1|16 || r.GrantedBy == nil || *r.GrantedBy != 1) {
			t.Fatalf("the transferred rule changed its permissions or grantor: %+v", r)
		}
	}
	// bob may not name cid (not in his groups, so he cannot list him)
	transfer(bob, leaRule.ID, map[string]any{"subject_type": "user", "subject_id": users["cid"]}, 400)
	// adding a rule: someone bob cannot see gets the same answer as someone
	// who does not exist, so nobody probes for people through the API or CLI
	refusal := func(c *client, path string, id int64) string {
		t.Helper()
		code, e := c.rawJSON("POST", path, map[string]any{"subject_type": "user", "subject_id": id, "permissions": 1})
		if code != 400 {
			t.Fatalf("%s for user %d: %d, want 400", path, id, code)
		}
		errObj, _ := e["error"].(map[string]any)
		msg, _ := errObj["message"].(string)
		if !strings.Contains(msg, "does not exist or you may not choose it") {
			t.Fatalf("refusal for %d: %q", id, msg)
		}
		return strings.Replace(msg, strconv.FormatInt(id, 10), "N", 1)
	}
	catACL := fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID)
	invisible, missing := refusal(bob, catACL, users["cid"]), refusal(bob, catACL, 99999999)
	if invisible != missing || strings.Contains(invisible, "cid") {
		t.Fatalf("the refusals tell invisible and missing people apart: %q, %q", invisible, missing)
	}
	// the permission overview neither shows nor tells anything about cid
	if code := bob.do("GET", fmt.Sprintf("/api/v1/permissions/overview?subject_type=user&subject_id=%d", users["cid"]), nil, nil); code != 400 {
		t.Fatalf("overview of somebody outside the view: %d", code)
	}
	// a subject with a rule there already: change that one instead
	var teamRule obj
	admin.must("POST", catACL, map[string]any{"subject_type": "group", "subject_id": team.ID, "permissions": 1}, &teamRule, 201)
	transfer(bob, leaRule.ID, map[string]any{"subject_type": "group", "subject_id": team.ID}, 409)
	admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", teamRule.ID), nil, nil, 204)
	// to his team: bob, a member, still manages; lea now too
	transfer(bob, leaRule.ID, map[string]any{"subject_type": "group", "subject_id": team.ID}, 200)
	if !manages(bob) || !manages(lea) {
		t.Fatal("the team does not manage after the transfer")
	}
	// the transfer is in the history of the category
	var n int
	_ = e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action='acl.transfer' AND entity_id=$1`, cat.ID).Scan(&n)
	if n != 2 {
		t.Fatalf("audit of transfers: %d", n)
	}

	// a page: the right to give rights goes from lea to cid (by the
	// administrator); lea cannot give her only right away herself
	var page obj
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>x</p>")}, &page, 201)
	admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", leaRule.ID), nil, nil, 204) // the team no longer manages
	var pageRule obj
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", page.ID), map[string]any{"subject_type": "user", "subject_id": users["lea"], "permissions": 1 | 32}, &pageRule, 201)
	if code := lea.do("POST", fmt.Sprintf("/api/v1/element-acl/%d/transfer", pageRule.ID), map[string]any{"subject_type": "user", "subject_id": users["bob"]}, nil); code != 400 {
		t.Fatalf("lea gave away her only right to give rights: %d", code)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/element-acl/%d/transfer", pageRule.ID), map[string]any{"subject_type": "user", "subject_id": users["cid"]}, nil, 200)
	if code := lea.do("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, nil); code != 404 {
		t.Fatalf("lea still sees the page: %d", code)
	}
	cid := clients["cid"]
	cid.must("GET", fmt.Sprintf("/api/v1/elements/%d/acl", page.ID), nil, nil, 200)
	// the same on a page: cid gives rights there, but cannot see lea
	pageACL := fmt.Sprintf("/api/v1/elements/%d/acl", page.ID)
	if a, b := refusal(cid, pageACL, users["lea"]), refusal(cid, pageACL, 99999999); a != b {
		t.Fatalf("the refusals on a page tell invisible and missing people apart: %q, %q", a, b)
	}
	// an existing rule of someone outside the view can still be changed:
	// the administrator gives bob a rule; cid changes its permissions
	var bobRule obj
	admin.must("POST", pageACL, map[string]any{"subject_type": "user", "subject_id": users["bob"], "permissions": 1}, &bobRule, 201)
	cid.must("PUT", fmt.Sprintf("/api/v1/element-acl/%d", bobRule.ID), map[string]any{"permissions": 1 | 32}, nil, 200)
}
