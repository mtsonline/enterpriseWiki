package server_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestPageFromAnotherCategory covers the element "Page from another
// category" (decision of the project owner, 30.11.2026): it shows the
// original live with the permissions of the reader (content, title, the
// source for the actions), nothing to those who may not view the original,
// it is not searched, never shows a reference or a block, only a page the
// person saving may view, and it can be on the start page of its category.
func TestPageFromAnotherCategory(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var a, b cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Handbook"}}, &a, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &b, 201)
	var src, ref, block elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": a.ID, "type": "core.html", "title": "Holidays",
		"body": htmlBody("<p>Ask the zeppelin desk</p>")}, &src, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": b.ID, "type": "content.category.page", "title": "Holidays",
		"body": map[string]any{"element_id": src.ID}}, &ref, 201)
	type view struct {
		ID          int64    `json:"id"`
		CategoryID  int64    `json:"category_id"`
		Title       string   `json:"title"`
		HTML        string   `json:"html"`
		Permissions []string `json:"permissions"`
		Source      *struct {
			ID          int64    `json:"id"`
			CategoryID  int64    `json:"category_id"`
			Permissions []string `json:"permissions"`
		} `json:"source"`
	}
	// the original, live: a new revision shows at once
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", src.ID), map[string]any{"lang": "en", "title": "Holidays and leave", "body": htmlBody("<p>Ask the zeppelin desk today</p>")}, nil, 200)
	var v view
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", ref.ID), nil, &v, 200)
	if v.ID != ref.ID || v.CategoryID != b.ID || v.Title != "Holidays and leave" || !strings.Contains(v.HTML, "zeppelin desk today") ||
		v.Source == nil || v.Source.ID != src.ID || v.Source.CategoryID != a.ID {
		t.Fatalf("reference: %+v", v)
	}

	// a reader of the team who may not view the handbook sees nothing of it
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ria", "password": "Ria-Passw0rd!xy"}, &u, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", b.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1 | 2 | 4, "inherit": true}, nil, 201)
	ria := e.client()
	ria.login("ria", "Ria-Passw0rd!xy")
	v = view{}
	ria.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", ref.ID), nil, &v, 200)
	if v.Source != nil || strings.Contains(v.HTML, "zeppelin") || v.Title == "Holidays and leave" {
		t.Fatalf("the original shown to someone who may not view it: %+v", v)
	}
	// … nor through the batch of the start page
	var batch struct {
		Items []view `json:"items"`
	}
	ria.must("GET", fmt.Sprintf("/api/v1/elements/batch?ids=%d&lang=en", ref.ID), nil, &batch, 200)
	if len(batch.Items) != 1 || batch.Items[0].Source != nil || strings.Contains(batch.Items[0].HTML, "zeppelin") {
		t.Fatalf("batch for ria: %+v", batch.Items)
	}
	// … and cannot make a reference to it
	if code := ria.do("POST", "/api/v1/elements", map[string]any{"category_id": b.ID, "type": "content.category.page", "title": "Copy",
		"body": map[string]any{"element_id": src.ID}}, nil); code != 400 {
		t.Fatalf("reference to a page ria may not view: %d", code)
	}

	// never a reference to a reference, a block or nothing
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": a.ID, "type": "core.block", "title": "Contact", "body": htmlBody("<p>x</p>")}, &block, 201)
	for name, id := range map[string]int64{"reference": ref.ID, "block": block.ID, "nothing": 0, "missing": 999999} {
		if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": b.ID, "type": "content.category.page", "title": name,
			"body": map[string]any{"element_id": id}}, nil); code != 400 {
			t.Errorf("reference to %s: %d", name, code)
		}
	}

	// the search finds the original only
	var found struct {
		Elements []struct {
			ElementID int64 `json:"element_id"`
		} `json:"elements"`
	}
	admin.must("GET", "/api/v1/search?q=zeppelin", nil, &found, 200)
	if len(found.Elements) != 1 || found.Elements[0].ElementID != src.ID {
		t.Fatalf("search: %+v", found.Elements)
	}
	admin.must("GET", "/api/v1/search?q=Holidays", nil, &found, 200)
	if len(found.Elements) == 0 {
		t.Fatal("the original is not found by its title")
	}
	for _, r := range found.Elements {
		if r.ElementID == ref.ID {
			t.Fatal("the reference is found by the search")
		}
	}

	// on the start page of its own category, like a page
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/start-page/%d", b.ID, ref.ID), map[string]any{"shown": true}, nil, 200)
	if code := admin.do("PUT", fmt.Sprintf("/api/v1/categories/%d/start-page/%d", a.ID, ref.ID), map[string]any{"shown": true}, nil); code != 400 {
		t.Fatalf("a reference on the start page of the category of the original: %d", code)
	}
	// the original in the trash: the reference shows nothing of it
	admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", src.ID), nil, nil, 204)
	v = view{}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", ref.ID), nil, &v, 200)
	if v.Source != nil || strings.Contains(v.HTML, "zeppelin") {
		t.Fatalf("a reference to a page in the trash: %+v", v)
	}
}
