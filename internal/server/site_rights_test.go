package server_test

import (
	"context"
	"fmt"
	"testing"
)

// TestSiteAdminRights: the rules of the category Website (0) are
// administrator permissions (decision of the project owner, 02.12.2026).
// They apply everywhere and nothing below restricts them: categories and
// elements with rules of their own, instances, personal spaces. It has no
// rules by default and none for everybody; everybody opens it as the shell
// of the site, its pages show by their own rules. A new top-level category
// is read by all signed-in people when asked for; the category
// Personal is seen by nobody but holders of rules of the Website, every
// personal space by its owner.
func TestSiteAdminRights(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type idOnly struct {
		ID int64 `json:"id"`
	}
	pw := "Passw0rd!Passw0rd"
	var role idOnly
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Staff", "permissions": []string{"core.spaces.personal"}}, &role, 201)
	users := map[string]int64{}
	for _, u := range []string{"ann", "aud", "mgr"} {
		var x idOnly
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": pw, "roles": []int64{role.ID}}, &x, 201)
		users[u] = x.ID
	}
	login := func(u string) *client {
		cl := e.client()
		cl.login(u, pw)
		return cl
	}
	ann, aud, mgr := login("ann"), login("aud"), login("mgr")

	// no rules on the category Website by default, and none for everybody
	var acl0 struct {
		Own []struct {
			SubjectType string `json:"subject_type"`
		} `json:"own"`
	}
	admin.must("GET", "/api/v1/categories/0/acl", nil, &acl0, 200)
	if len(acl0.Own) != 0 {
		t.Fatalf("rules of the category Website by default: %+v", acl0.Own)
	}
	for _, typ := range []string{"authenticated", "guest"} {
		if code := admin.do("POST", "/api/v1/categories/0/acl", map[string]any{"subject_type": typ, "permissions": 1}, nil); code != 400 {
			t.Fatalf("rule of the Website for %s: %d", typ, code)
		}
	}
	// a rule for everybody from before gives nothing
	if _, err := e.app.DB.Exec(context.Background(), `INSERT INTO acl_rules(category_id, subject_type, permissions) VALUES (0, 'authenticated', 1)`); err != nil {
		t.Fatal(err)
	}
	e.app.ACL.Invalidate()

	// everybody opens the shell; a page of it without rules of its own only
	// holders of rules of the Website
	ann.must("GET", "/api/v1/categories/0", nil, nil, 200)
	var hidden idOnly
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": 0, "type": "core.html", "title": "Imprint draft", "body": map[string]string{"format": "html", "source": "<p>x</p>"}}, &hidden, 201)
	if code := ann.do("GET", fmt.Sprintf("/api/v1/elements/%d", hidden.ID), nil, nil); code != 404 {
		t.Fatalf("page of the Website without rules for a signed-in person: %d", code)
	}

	// a page has no additional permissions: the tab of the dialog says so
	var extra struct {
		Type      string `json:"type"`
		Available []any  `json:"available"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d/rights", hidden.ID), nil, &extra, 200)
	if extra.Type != "core.html" || extra.Available == nil || len(extra.Available) != 0 {
		t.Fatalf("additional permissions of a page: %+v", extra)
	}
	if code := ann.do("GET", fmt.Sprintf("/api/v1/elements/%d/rights", hidden.ID), nil, nil); code != 404 {
		t.Fatalf("additional permissions of a page ann may not see: %d", code)
	}

	// a new top-level category: all signed-in people read it; or only the creator
	var open, closed idOnly
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}, "rules": []map[string]any{{"subject_type": "authenticated", "permissions": 1}}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
	ann.must("GET", fmt.Sprintf("/api/v1/categories/%d", open.ID), nil, nil, 200)
	if code := ann.do("GET", fmt.Sprintf("/api/v1/categories/%d", closed.ID), nil, nil); code != 404 && code != 403 {
		t.Fatalf("closed category for a signed-in person: %d", code)
	}
	page := func(cat int64, title string) int64 {
		var p idOnly
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat, "type": "core.html", "title": title, "body": map[string]string{"format": "html", "source": "<p>x</p>"}}, &p, 201)
		return p.ID
	}
	secret := page(closed.ID, "Secret")
	// a page with rules of its own: only ann
	restricted := page(open.ID, "Restricted")
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", restricted), map[string]any{"subject_type": "user", "subject_id": users["ann"], "permissions": 1}, nil, 201)

	// ann's personal space and a page in it
	var space idOnly
	ann.must("POST", "/api/v1/spaces/personal", nil, &space, 201)
	var private idOnly
	ann.must("POST", "/api/v1/elements", map[string]any{"category_id": space.ID, "type": "core.html", "title": "Diary", "body": map[string]string{"format": "html", "source": "<p>x</p>"}}, &private, 201)
	root := personalRoot(t, e)
	for _, c := range []*client{ann, mgr} {
		if code := c.do("GET", fmt.Sprintf("/api/v1/categories/%d", root), nil, nil); code != 404 && code != 403 {
			t.Fatalf("the category Personal for a signed-in person: %d", code)
		}
	}
	if code := mgr.do("GET", fmt.Sprintf("/api/v1/elements/%d", private.ID), nil, nil); code != 404 {
		t.Fatalf("a personal page for someone else: %d", code)
	}

	// an auditor: View on the category Website reads everything
	admin.must("POST", "/api/v1/categories/0/acl", map[string]any{"subject_type": "user", "subject_id": users["aud"], "permissions": 1}, nil, 201)
	for _, id := range []int64{hidden.ID, secret, restricted, private.ID} {
		aud.must("GET", fmt.Sprintf("/api/v1/elements/%d", id), nil, nil, 200)
	}
	aud.must("GET", fmt.Sprintf("/api/v1/categories/%d", root), nil, nil, 200)
	// … but changes nothing
	if code := aud.do("PUT", fmt.Sprintf("/api/v1/elements/%d", secret), map[string]any{"title": "Changed", "body": map[string]string{"format": "html", "source": "<p>y</p>"}, "base_rev": 1}, nil); code != 403 {
		t.Fatalf("an auditor changed a page: %d", code)
	}
	// rules below cannot restrict it: a rule of the category and of the page
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": users["ann"], "permissions": 1}, nil, 201)
	aud.must("GET", fmt.Sprintf("/api/v1/elements/%d", restricted), nil, nil, 200)
	aud.must("GET", fmt.Sprintf("/api/v1/categories/%d", open.ID), nil, nil, 200)

	// a named permission of the Website applies everywhere, also to
	// instances with rules of their own
	admin.must("POST", "/api/v1/categories/0/acl", map[string]any{"subject_type": "user", "subject_id": users["mgr"], "permissions": 1, "actions": []string{"content.forms.admin"}}, nil, 201)
	var form struct {
		ID  int64 `json:"id"`
		Rev int   `json:"rev"`
	}
	formBody := map[string]any{"intro": "x", "fields": []map[string]any{{"id": "name", "type": "text", "label": "Name"}}, "targets": map[string]any{"store": true}}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "content.forms", "title": "Survey", "body": formBody}, &form, 201)
	var rights struct {
		Mine []string `json:"mine"`
	}
	mgr.must("GET", fmt.Sprintf("/api/v1/elements/%d/rights", form.ID), nil, &rights, 200)
	if len(rights.Mine) == 0 || rights.Mine[0] != "content.forms.admin" {
		t.Fatalf("instance permissions from the Website: %+v", rights.Mine)
	}

	// managing the Website manages everything, personal spaces too
	admin.must("POST", "/api/v1/categories/0/acl", map[string]any{"subject_type": "user", "subject_id": users["mgr"], "permissions": 1 | 2 | 4 | 8 | 16}, nil, 201)
	mgr.must("PUT", fmt.Sprintf("/api/v1/elements/%d", private.ID), map[string]any{"title": "Diary", "body": map[string]string{"format": "html", "source": "<p>checked</p>"}, "base_rev": 1}, nil, 200)
}
