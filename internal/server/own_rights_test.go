package server_test

import (
	"fmt"
	"slices"
	"testing"
)

// TestDeleteOwnPages: core.elements.delete_own lets a person put the pages
// they created in the trash (and take them back out) without the permission
// to delete; never pages of others, never for good.
func TestDeleteOwnPages(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Notes"}}, &c, 201)
	pw := "Passw0rd!Passw0rd"
	ids := map[string]int64{}
	for _, n := range []string{"rita", "sam"} {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		ids[n] = u.ID
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": ids["rita"], "permissions": 1 | 2 | 4,
		"actions": []string{"core.elements.delete_own"}}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": ids["sam"], "permissions": 1 | 2 | 4}, nil, 201)
	rita, sam := e.client(), e.client()
	rita.login("rita", pw)
	sam.login("sam", pw)
	page := func(cl *client, title string) int64 {
		var el elem
		cl.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": title, "body": htmlBody("<p>x</p>")}, &el, 201)
		return el.ID
	}
	own, others, samsOwn := page(rita, "Mine"), page(admin, "Others"), page(sam, "Sam's")
	// the page tells the interface that she may delete it (the button)
	var got struct {
		Permissions []string `json:"permissions"`
	}
	rita.must("GET", fmt.Sprintf("/api/v1/elements/%d", own), nil, &got, 200)
	if !slices.Contains(got.Permissions, "delete") {
		t.Fatalf("own page without delete: %v", got.Permissions)
	}
	rita.must("GET", fmt.Sprintf("/api/v1/elements/%d", others), nil, &got, 200)
	if slices.Contains(got.Permissions, "delete") {
		t.Fatalf("page of another with delete: %v", got.Permissions)
	}
	if code := rita.do("DELETE", fmt.Sprintf("/api/v1/elements/%d", others), nil, nil); code != 403 {
		t.Fatalf("deleting a page of another: %d", code)
	}
	if code := sam.do("DELETE", fmt.Sprintf("/api/v1/elements/%d", samsOwn), nil, nil); code != 403 {
		t.Fatalf("deleting the own page without the permission: %d", code)
	}
	rita.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", own), nil, nil, 204)
	// in her trash; she may restore it, but not delete it for good
	var trash []struct {
		ID int64 `json:"id"`
	}
	rita.must("GET", "/api/v1/trash", nil, &trash, 200)
	if !slices.ContainsFunc(trash, func(it struct {
		ID int64 `json:"id"`
	}) bool {
		return it.ID == own
	}) {
		t.Fatalf("own page not in the trash: %+v", trash)
	}
	if code := rita.do("DELETE", fmt.Sprintf("/api/v1/trash/element/%d", own), nil, nil); code != 403 {
		t.Fatalf("purging the own page: %d", code)
	}
	rita.must("POST", fmt.Sprintf("/api/v1/trash/element/%d/restore", own), nil, nil, 204)
	// a permission of categories and pages alike: on the page it works too
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", samsOwn), map[string]any{"subject_type": "user", "subject_id": ids["sam"], "permissions": 1 | 2,
		"actions": []string{"core.elements.delete_own"}}, nil, 201)
	sam.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", samsOwn), nil, nil, 204)
}

// TestCreateTopCategories: core.categories.create_top lets a person create
// top-level categories (managing what they created), but not manage the top
// level otherwise: no moving a category to the top.
func TestCreateTopCategories(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	pw := "Passw0rd!Passw0rd"
	var role, u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Founders", "permissions": []string{"core.categories.create_top"}}, &role, 201)
	for _, n := range []string{"rita", "sam"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		if n == "rita" {
			admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		}
	}
	rita, sam := e.client(), e.client()
	rita.login("rita", pw)
	sam.login("sam", pw)
	if code := sam.do("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Nope"}}, nil); code != 403 {
		t.Fatalf("top-level category without the permission: %d", code)
	}
	var top, sub cat
	rita.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Rita's space"}}, &top, 201)
	// she manages what she created: a subcategory below it
	rita.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Inner"}, "parent_id": top.ID}, &sub, 201)
	// but arranging the top level stays with who manages it
	if code := rita.do("POST", fmt.Sprintf("/api/v1/categories/%d/move", sub.ID), map[string]any{"parent_id": 0}, nil); code != 403 {
		t.Fatalf("moving a category to the top level: %d", code)
	}
}
