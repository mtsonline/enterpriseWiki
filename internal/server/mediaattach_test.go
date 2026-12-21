package server_test

import (
	"fmt"
	"testing"
)

// TestMediaAttach: a file uploaded with a page of its category is one of
// the files of that page although the page does not show it, and its
// readers see it; a page of another category is refused; a person who may
// not edit the page cannot attach; detaching takes it out of the files of
// the page.
func TestMediaAttach(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var cat, other struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Attach"}}, &cat, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Elsewhere"}}, &other, 201)
	var page, far struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "With a file", "body": map[string]any{"format": "markdown", "source": "no picture here\n"}}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": other.ID, "type": "core.html", "title": "Far", "body": map[string]any{"format": "markdown", "source": "x\n"}}, &far, 201)

	files := func() []int64 {
		t.Helper()
		var list []struct {
			ID int64 `json:"id"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/media?used_by=%d", page.ID), nil, &list, 200)
		out := []int64{}
		for _, m := range list {
			out = append(out, m.ID)
		}
		return out
	}
	data := []byte("a list beside the text\n")
	code, m := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": cat.ID, "element_id": page.ID}, "list.txt", data)
	if code != 201 {
		t.Fatalf("upload attached: %d", code)
	}
	if got := files(); len(got) != 1 || got[0] != m.ID {
		t.Fatalf("files of the page: %v", got)
	}
	var got struct {
		ElementID *int64 `json:"element_id"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/media/%d", m.ID), nil, &got, 200)
	if got.ElementID == nil || *got.ElementID != page.ID {
		t.Fatalf("attached to: %v", got.ElementID)
	}
	// a page of another category is refused
	if code, _ := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": cat.ID, "element_id": far.ID}, "x.txt", data); code != 400 {
		t.Fatalf("a page of another category: %d", code)
	}
	// moving the file while attached is refused
	admin.must("PATCH", fmt.Sprintf("/api/v1/media/%d", m.ID), map[string]any{"category_id": other.ID}, nil, 409)
	// detached: no longer one of the files of the page
	admin.must("PATCH", fmt.Sprintf("/api/v1/media/%d", m.ID), map[string]any{"element_id": 0}, nil, 200)
	if got := files(); len(got) != 0 {
		t.Fatalf("files after detaching: %v", got)
	}
	// attached again by an update
	admin.must("PATCH", fmt.Sprintf("/api/v1/media/%d", m.ID), map[string]any{"element_id": page.ID}, nil, 200)
	if got := files(); len(got) != 1 {
		t.Fatalf("files after attaching: %v", got)
	}

	// a person who may add files but only read the page cannot attach to it
	const pw = "Passw0rd!Passw0rd"
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rita", "password": pw, "display_name": "Rita", "email": "rita@example.com"}, &u, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1, "actions": []string{"core.files.add"}}, nil, 201)
	rita := e.client()
	rita.login("rita", pw)
	if code, _ := rita.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": cat.ID, "element_id": page.ID}, "y.txt", data); code != 403 {
		t.Fatalf("attaching without editing the page: %d", code)
	}
	// she reads the page, so she sees its attached file
	rita.must("GET", fmt.Sprintf("/api/v1/media/%d", m.ID), nil, nil, 200)
}
