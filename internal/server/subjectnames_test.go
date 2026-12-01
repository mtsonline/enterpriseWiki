package server_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// TestSubjectNames: the API and the CLI take the name of a person, group or
// role (subject_name) wherever they take its id for a rule, a transfer, an
// assigned watch or the permission overview (wish of the project owner,
// 01.12.2026): the user name (also with its sign-in provider), the wiki user
// name, the e-mail address where the caller may see it, the name of a group
// or role. Only subjects the caller may list are found; a name outside that
// view is answered like a name nobody has, and unconfirmed or hidden
// addresses find nobody.
func TestSubjectNames(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type obj struct {
		ID int64 `json:"id"`
	}
	const pw = "Passw0rd!Passw0rd"
	var team, role, cat obj
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Team North"}, &team, 201)
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Reviewers"}, &role, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Plans"}}, &cat, 201)
	users := map[string]int64{}
	for _, u := range []struct {
		name   string
		groups []int64
	}{{"lea", []int64{team.ID}}, {"bob", []int64{team.ID}}, {"cid", nil}} {
		var x obj
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u.name, "password": pw, "email": u.name + "@example.com", "groups": u.groups}, &x, 201)
		users[u.name] = x.ID
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d/alias", users["bob"]), map[string]any{"alias": "bobby"}, nil, 204)
	lea := e.client()
	lea.login("lea", pw)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "user", "subject_id": users["lea"], "permissions": 1 | 16}, nil, 201)

	aclPath := fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID)
	type rule struct {
		ID        int64  `json:"id"`
		SubjectID *int64 `json:"subject_id"`
	}
	// lea gives bob a rule by each of his names, removing it each time
	for _, name := range []string{"bob", "BOB", "bob@local", "bobby", "bob@example.com"} {
		var r rule
		lea.must("POST", aclPath, map[string]any{"subject_type": "user", "subject_name": name, "permissions": 1}, &r, 201)
		if r.SubjectID == nil || *r.SubjectID != users["bob"] {
			t.Fatalf("%q found %v, want bob (%d)", name, r.SubjectID, users["bob"])
		}
		lea.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", r.ID), nil, nil, 204)
	}
	// a group by its name
	var gr rule
	lea.must("POST", aclPath, map[string]any{"subject_type": "group", "subject_name": "team north", "permissions": 1}, &gr, 201)
	if gr.SubjectID == nil || *gr.SubjectID != team.ID {
		t.Fatalf("group by name: %v", gr.SubjectID)
	}
	lea.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", gr.ID), nil, nil, 204)

	// outside lea's view (cid shares no group with her, the role is not
	// hers) or nobody at all: one and the same answer
	refusal := func(c *client, kind, name string) string {
		t.Helper()
		code, res := c.rawJSON("POST", aclPath, map[string]any{"subject_type": kind, "subject_name": name, "permissions": 1})
		errObj, _ := res["error"].(map[string]any)
		msg, _ := errObj["message"].(string)
		if code != 400 || !strings.Contains(msg, "does not exist or you may not choose it") {
			t.Fatalf("%s %q: %d %q", kind, name, code, msg)
		}
		return strings.Replace(msg, name, "N", 1)
	}
	for _, pair := range [][2]string{{"cid", "nobody"}, {"cid@example.com", "nobody@example.com"}} {
		if a, b := refusal(lea, "user", pair[0]), refusal(lea, "user", pair[1]); a != b {
			t.Fatalf("the answers tell %q and %q apart: %q, %q", pair[0], pair[1], a, b)
		}
	}
	if a, b := refusal(lea, "role", "Reviewers"), refusal(lea, "role", "No such role"); a != b {
		t.Fatalf("the answers tell a role outside the view from a missing one: %q, %q", a, b)
	}
	// both at once, or a name for everybody signed in: refused
	lea.must("POST", aclPath, map[string]any{"subject_type": "user", "subject_id": users["bob"], "subject_name": "bob", "permissions": 1}, nil, 400)
	lea.must("POST", aclPath, map[string]any{"subject_type": "authenticated", "subject_name": "x", "permissions": 1}, nil, 400)

	// a hidden address finds nobody; an unconfirmed one neither (anybody can
	// add any address to their own account without confirming it)
	bob := e.client()
	bob.login("bob", pw)
	bob.must("PUT", "/api/v1/me/profile", map[string]string{"email_hidden": "true"}, nil, 200)
	refusal(lea, "user", "bob@example.com")
	bob.must("PUT", "/api/v1/me/profile", map[string]string{"email_hidden": ""}, nil, 200)
	if _, err := e.app.DB.Exec(t.Context(), `INSERT INTO user_emails(user_id, email, verified) VALUES ($1, 'shared@example.com', false)`, users["cid"]); err != nil {
		t.Fatal(err)
	}
	refusal(admin, "user", "shared@example.com")

	// a rule of a page, its transfer and the rules of a building block
	var page, blog obj
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>x</p>")}, &page, 201)
	var pr rule
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", page.ID), map[string]any{"subject_type": "user", "subject_name": "lea@example.com", "permissions": 1}, &pr, 201)
	if pr.SubjectID == nil || *pr.SubjectID != users["lea"] {
		t.Fatalf("page rule by address: %v", pr.SubjectID)
	}
	var moved rule
	admin.must("POST", fmt.Sprintf("/api/v1/element-acl/%d/transfer", pr.ID), map[string]any{"subject_type": "user", "subject_name": "bobby"}, &moved, 200)
	if moved.SubjectID == nil || *moved.SubjectID != users["bob"] {
		t.Fatalf("transfer by wiki user name: %v", moved.SubjectID)
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "content.blog", "title": "News", "body": map[string]any{"category_id": cat.ID}}, &blog, 201)
	var rights struct {
		Rules []rule `json:"rules"`
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/rights", blog.ID), map[string]any{"rules": []map[string]any{{"subject_type": "group", "subject_name": "Team North", "actions": []string{"content.blog.contribute"}}}}, &rights, 200)
	if len(rights.Rules) != 1 || rights.Rules[0].SubjectID == nil || *rights.Rules[0].SubjectID != team.ID {
		t.Fatalf("building block rule by group name: %+v", rights.Rules)
	}

	// the overview of permissions and an assigned watch take names too
	lea.must("GET", "/api/v1/permissions/overview?subject_type=user&subject_name="+url.QueryEscape("bob@local"), nil, nil, 200)
	if code := lea.do("GET", "/api/v1/permissions/overview?subject_type=user&subject_name=cid", nil, nil); code != 400 {
		t.Fatalf("overview of somebody outside the view: %d", code)
	}
	var w struct {
		SubjectID int64 `json:"subject_id"`
	}
	admin.must("POST", "/api/v1/admin/watch-assignments", map[string]any{"subject_type": "role", "subject_name": "Reviewers", "target_type": "category", "target_id": cat.ID}, &w, 201)
	if w.SubjectID != role.ID {
		t.Fatalf("watch assigned to %d, want the role %d", w.SubjectID, role.ID)
	}

	// the command line: names where ids were needed; an unconfirmed
	// address does not name an account for --as or the user commands
	cli := func(args ...string) (int, string) {
		t.Helper()
		code, out, errOut := runCLIIn(t, e.cfg, "", args...)
		return code, out + errOut
	}
	if code, out := cli("watch", "assign", "add", "group", "Team North", "category", fmt.Sprint(cat.ID)); code != 0 {
		t.Fatalf("watch assign add by group name: %d %s", code, out)
	}
	if code, out := cli("perm", "overview", "user", "bobby"); code != 0 || !strings.Contains(out, "Plans") {
		t.Fatalf("perm overview by wiki user name: %d %s", code, out)
	}
	if code, out := cli("user", "disable", "shared@example.com"); code == 0 || !strings.Contains(out, "not found") {
		t.Fatalf("an unconfirmed address named an account: %d %s", code, out)
	}
}
