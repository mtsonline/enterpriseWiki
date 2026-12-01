package server_test

import (
	"fmt"
	"testing"
)

// TestRightsModel walks through the permission model as decided on
// 01.12.2026:
//   - rules of a category's own replace those from above, "take over"
//     copies them;
//   - managers above keep everything below;
//   - a rule gives at most what its grantor has right now, also afterwards
//     (and two people cannot lift each other up);
//   - deleting a person passes their rules on, or leaves them giving nothing.
func TestRightsModel(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var me struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	admin.must("GET", "/api/v1/auth/me", nil, &me, 200)
	type obj struct {
		ID int64 `json:"id"`
	}
	type rule struct {
		ID          int64  `json:"id"`
		SubjectType string `json:"subject_type"`
		SubjectID   *int64 `json:"subject_id"`
		Permissions int    `json:"permissions"`
		GrantedBy   *int64 `json:"granted_by"`
		GrantorGone bool   `json:"grantor_gone"`
		Effective   int    `json:"effective"`
		Limited     bool   `json:"limited"`
	}
	type aclView struct {
		Own       []rule `json:"own"`
		Inherited []rule `json:"inherited"`
	}
	var top, sub obj
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Top"}}, &top, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Sub"}}, &sub, 201)

	// everybody shares a group, so each may choose the others in rules
	// (core.users.list_own)
	var staff obj
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Staff"}, &staff, 201)
	users := map[string]int64{}
	clients := map[string]*client{}
	for _, n := range []string{"lea", "bob", "cid", "dan"} {
		var u obj
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Passw0rd!Passw0rd", "email": n + "@example.com"}, &u, 201)
		users[n] = u.ID
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"groups": []int64{staff.ID}}, nil, 200)
		clients[n] = e.client()
		clients[n].login(n, "Passw0rd!Passw0rd")
	}
	lea, bob, cid, dan := clients["lea"], clients["bob"], clients["cid"], clients["dan"]
	sees := func(c *client, id int64) bool {
		return c.do("GET", fmt.Sprintf("/api/v1/categories/%d", id), nil, nil) == 200
	}
	var leaTop rule
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", top.ID), map[string]any{"subject_type": "user", "subject_id": users["lea"], "permissions": 1 | 16}, &leaTop, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", top.ID), map[string]any{"subject_type": "user", "subject_id": users["dan"], "permissions": 1}, nil, 201)

	// without rules of its own the sub-category follows the one above (the
	// creator's rule there and the two above)
	var v aclView
	lea.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), nil, &v, 200)
	if len(v.Own) != 0 || len(v.Inherited) != 3 {
		t.Fatalf("sub-category without rules: %+v", v)
	}
	if !sees(dan, sub.ID) || sees(bob, sub.ID) {
		t.Fatal("the rules from above do not apply below")
	}

	// take over: the rules from above are copied with their grantor
	inherited := v.Inherited
	lea.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl/adopt", sub.ID), nil, &v, 200)
	if len(v.Own) != len(inherited) {
		t.Fatalf("taken over: %+v", v)
	}
	for i, r := range v.Own {
		if fmt.Sprint(r.GrantedBy == nil, r.Permissions, *r.SubjectID) != fmt.Sprint(inherited[i].GrantedBy == nil, inherited[i].Permissions, *inherited[i].SubjectID) ||
			(r.GrantedBy != nil && *r.GrantedBy != *inherited[i].GrantedBy) {
			t.Fatalf("taken over without the grantor: %+v from %+v", r, inherited[i])
		}
	}
	if code := lea.do("POST", fmt.Sprintf("/api/v1/categories/%d/acl/adopt", sub.ID), nil, nil); code != 400 {
		t.Fatalf("taking over twice: %d", code)
	}
	// own rules replace those from above: without dan's copy, dan is out,
	// although he may still view the category above
	for _, r := range v.Own {
		if r.SubjectID != nil && *r.SubjectID == users["dan"] {
			lea.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", r.ID), nil, nil, 204)
		}
	}
	if sees(dan, sub.ID) || !sees(dan, top.ID) {
		t.Fatal("rules of its own do not replace those from above")
	}

	// lea gives bob a rule and cid the right to manage; cid gives dan a rule
	var bobRule, cidRule obj
	lea.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), map[string]any{"subject_type": "user", "subject_id": users["bob"], "permissions": 1 | 2}, &bobRule, 201)
	lea.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), map[string]any{"subject_type": "user", "subject_id": users["cid"], "permissions": 1 | 16}, &cidRule, 201)
	cid.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), map[string]any{"subject_type": "user", "subject_id": users["dan"], "permissions": 1}, nil, 201)
	// cid lifts lea up on the sub-category as well
	cid.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), map[string]any{"subject_type": "user", "subject_id": users["lea"], "permissions": 1 | 16}, nil, 201)
	if !sees(bob, sub.ID) || !sees(dan, sub.ID) {
		t.Fatal("rules of a manager do not apply")
	}
	// lea's own copy (from the administrator) goes: she still manages the
	// category above, so she keeps everything below
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), nil, &v, 200)
	for _, r := range v.Own {
		if r.SubjectID != nil && *r.SubjectID == users["lea"] && r.GrantedBy != nil && *r.GrantedBy == me.User.ID {
			admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", r.ID), nil, nil, 204)
		}
	}
	if !sees(lea, sub.ID) || !sees(bob, sub.ID) {
		t.Fatal("a manager above lost access below")
	}

	// lea loses the right to manage above: her rules below give nothing at
	// once, and the rules cid and lea gave each other do not hold each
	// other up
	admin.must("PUT", fmt.Sprintf("/api/v1/acl/%d", leaTop.ID), map[string]any{"permissions": 1}, nil, 200)
	for name, c := range map[string]*client{"lea": lea, "bob": bob, "cid": cid, "dan": dan} {
		if sees(c, sub.ID) {
			t.Fatalf("%s still sees the sub-category after the grantor lost the right", name)
		}
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), nil, &v, 200)
	for _, r := range v.Own {
		if r.GrantedBy == nil || *r.GrantedBy == me.User.ID {
			continue // rules of the system and the administrator apply in full
		}
		if r.Effective != 0 || !r.Limited {
			t.Fatalf("rule not shown as limited: %+v", r)
		}
	}
	// and back: everything applies again
	admin.must("PUT", fmt.Sprintf("/api/v1/acl/%d", leaTop.ID), map[string]any{"permissions": 1 | 16}, nil, 200)
	if !sees(bob, sub.ID) || !sees(cid, sub.ID) || !sees(dan, sub.ID) {
		t.Fatal("rules do not apply again after the grantor got the right back")
	}
	// bob, without the right to manage, gives nobody anything
	if code := bob.do("POST", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), map[string]any{"subject_type": "user", "subject_id": users["dan"], "permissions": 1}, nil); code != 403 && code != 404 {
		t.Fatalf("a reader gave a rule: %d", code)
	}

	// deleting a person changes nobody's access: the rules they gave stay
	// as they are, fixed at what they give at that moment
	// disabling cid changes nothing for dan (cid's rule still applies)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", users["cid"]), map[string]any{"disabled": true}, nil, 200)
	if !sees(dan, sub.ID) {
		t.Fatal("disabling a grantor took away the access they gave")
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/users/%d", users["cid"]), nil, nil, 204)
	if !sees(dan, sub.ID) {
		t.Fatal("deleting a grantor took away the access they gave")
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), nil, &v, 200)
	gone := 0
	for _, r := range v.Own {
		if r.GrantorGone {
			gone++
			if r.GrantedBy != nil || r.Limited || r.Effective != r.Permissions {
				t.Fatalf("rule of a deleted grantor: %+v", r)
			}
		}
	}
	if gone != 2 { // dan's and lea's from cid
		t.Fatalf("rules of the deleted grantor: %d", gone)
	}
	// nobody got anything: the rule from cid for dan gives View, as before
	for _, r := range v.Own {
		if r.SubjectID != nil && *r.SubjectID == users["dan"] && r.Permissions != 1 {
			t.Fatalf("dan's rule after deleting its grantor: %+v", r)
		}
	}
	// lea, limited, is deleted: her rules are fixed at what they give now
	// (nothing), not at what they once said; they still replace the rules
	// from above. (Her own rule on the sub-category from cid, fixed and
	// so given by the system now, is removed first; otherwise she still
	// manages it.)
	for _, r := range v.Own {
		if r.SubjectID != nil && *r.SubjectID == users["lea"] {
			admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", r.ID), nil, nil, 204)
		}
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/acl/%d", leaTop.ID), map[string]any{"permissions": 1}, nil, 200)
	if sees(bob, sub.ID) {
		t.Fatal("bob sees the sub-category while lea is limited")
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/users/%d", users["lea"]), nil, nil, 204)
	if sees(bob, sub.ID) {
		t.Fatal("deleting a limited grantor gave her rules their full effect")
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), nil, &v, 200)
	for _, r := range v.Own {
		if r.SubjectID != nil && *r.SubjectID == users["bob"] && (!r.GrantorGone || r.Permissions != 0 || r.Effective != 0) {
			t.Fatalf("bob's rule after deleting its limited grantor: %+v", r)
		}
	}
	// the administrator gives bob his rule again: as any rule
	for _, r := range v.Own {
		if r.SubjectID != nil && *r.SubjectID == users["bob"] {
			admin.must("PUT", fmt.Sprintf("/api/v1/acl/%d", r.ID), map[string]any{"permissions": 1 | 2}, nil, 200)
		}
	}
	if !sees(bob, sub.ID) {
		t.Fatal("a rule of a deleted grantor cannot be given anew")
	}

	// a page takes over the rules of its category
	var page obj
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": sub.ID, "type": "core.html", "title": "Page", "body": htmlBody("<p>x</p>")}, &page, 201)
	var ea struct {
		Rules []rule `json:"rules"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl/adopt", page.ID), nil, &ea, 200)
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), nil, &v, 200)
	if len(ea.Rules) != len(v.Own) || len(ea.Rules) == 0 {
		t.Fatalf("page took over %d rules, the category has %d", len(ea.Rules), len(v.Own))
	}
	bob.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, nil, 200)
}
