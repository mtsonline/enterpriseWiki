package server_test

import (
	"fmt"
	"testing"
)

// TestLegalHoldBlocksFinalDeletion: under a legal hold nothing is deleted
// for good, also not by hand (decision of the project owner, 04.12.2026):
// no page or category from the trash, no older versions of a medium, no
// reset of the site, no removal of the demo when the hold lies in it.
// Moving to the trash still works (nothing is lost there). Lifted, final
// deletion works again.
func TestLegalHoldBlocksFinalDeletion(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type idOnly struct {
		ID int64 `json:"id"`
	}
	var held, sub, el, inSub idOnly
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Case"}}, &held, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Files"}, "parent_id": held.ID}, &sub, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": held.ID, "type": "core.html", "title": "Memo", "body": map[string]string{"format": "html", "source": "<p>x</p>"}}, &el, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": sub.ID, "type": "core.html", "title": "Note", "body": map[string]string{"format": "html", "source": "<p>y</p>"}}, &inSub, 201)
	code, img := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": held.ID, "title": "Scan"}, "scan.png", testPNG(20, 10))
	if code != 201 {
		t.Fatalf("upload: %d", code)
	}
	// a second version of the medium
	if c, _ := admin.uploadMedium(t, fmt.Sprintf("/api/v1/media/%d/file", img.ID), map[string]any{}, "scan2.png", testPNG(22, 10)); c != 201 && c != 200 {
		t.Fatalf("new version: %d", c)
	}
	// into the trash: allowed under a hold
	admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("/api/v1/categories/%d", sub.ID), nil, nil, 204)

	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/retention", held.ID), map[string]any{"legal_hold": true, "legal_hold_note": "Case 17"}, nil, 200)
	// for good: refused, with the code legal_hold
	for _, path := range []string{
		fmt.Sprintf("/api/v1/trash/element/%d", el.ID),
		fmt.Sprintf("/api/v1/trash/category/%d", sub.ID),
		fmt.Sprintf("/api/v1/media/%d/versions", img.ID),
	} {
		code, body := admin.rawJSON("DELETE", path, nil)
		if code != 409 || fmt.Sprint(body["error"].(map[string]any)["code"]) != "legal_hold" {
			t.Fatalf("DELETE %s under a hold: %d %v", path, code, body)
		}
	}
	code, body := admin.rawJSON("POST", "/api/v1/admin/reset", map[string]string{"confirm": e.app.Config.Get().UI.SiteName, "password": adminPW})
	if code != 409 {
		t.Fatalf("reset under a hold: %d %v", code, body)
	}
	var n int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM elements WHERE id = ANY($1)`, []int64{el.ID, inSub.ID}).Scan(&n); err != nil || n != 2 {
		t.Fatalf("pages left: %d %v", n, err)
	}

	// lifted: final deletion works again
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/retention", held.ID), map[string]any{"legal_hold": false, "legal_hold_note": "Case closed"}, nil, 200)
	admin.must("DELETE", fmt.Sprintf("/api/v1/trash/element/%d", el.ID), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("/api/v1/trash/category/%d", sub.ID), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("/api/v1/media/%d/versions", img.ID), nil, nil, 200)
}
