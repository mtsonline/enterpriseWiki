package server_test

import (
	"fmt"
	"testing"
)

// TestAccountGuardRules (security review round 4, decision of the project
// owner, 10.12.2026): who manages accounts but is no administrator cannot
// take over an account that has rights from permission rules the manager
// lacks – a category manager – nor give anybody such rights by putting
// them into a group, and the members manager of a category cannot add
// people to one of its groups that has rights elsewhere. Who has the same
// rights there may.
func TestAccountGuardRules(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	um := csUser(t, e, admin, "rulesmanager", "core.users.manage", "core.groups.manage", "core.users.list_all")
	var umID int64
	if err := e.app.DB.QueryRow(t.Context(), `SELECT id FROM users WHERE username='rulesmanager'`).Scan(&umID); err != nil {
		t.Fatal(err)
	}
	var area, other cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Area"}}, &area, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Other"}}, &other, 201)
	var boss, plain struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "areaboss", "password": "Area-Boss-Pw-1234", "display_name": "Boss"}, &boss, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "plainone", "password": "Plain-One-Pw-1234", "display_name": "Plain"}, &plain, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", area.ID), map[string]any{"subject_type": "user", "subject_id": boss.ID, "preset": "manager"}, nil, 201)

	// a category manager: not by the user manager
	u := fmt.Sprintf("/api/v1/admin/users/%d", boss.ID)
	if code := um.do("PUT", u, map[string]any{"password": "Taken-Over-123456"}, nil); code != 403 {
		t.Fatalf("password of a category manager set by a user manager: %d", code)
	}
	if code := um.do("POST", u+"/emails", map[string]any{"email": "attacker@example.com", "verified": true}, nil); code != 403 {
		t.Fatalf("address of a category manager added by a user manager: %d", code)
	}
	// an account without such rights stays manageable
	um.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", plain.ID), map[string]any{"display_name": "Plain Person"}, nil, 200)

	// a group with rights in a category: nobody is put into it by the user
	// manager, neither by the group nor with the account
	var g struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Other managers"}, &g, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", other.ID), map[string]any{"subject_type": "group", "subject_id": g.ID, "preset": "manager"}, nil, 201)
	if code := um.do("PUT", fmt.Sprintf("/api/v1/admin/groups/%d/members/%d", g.ID, plain.ID), nil, nil); code != 403 {
		t.Fatalf("member of a managing group added by a user manager: %d", code)
	}
	if code := um.do("PUT", fmt.Sprintf("/api/v1/admin/users/%d", umID), map[string]any{"groups": []int64{g.ID}}, nil); code != 403 && code != 400 {
		t.Fatalf("the user manager put themselves into a managing group: %d", code)
	}
	var n int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM user_groups WHERE group_id=$1`, g.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("members of the managing group: %d %v", n, err)
	}

	// rights on a single page (element rule) and on a medium (own rights)
	var third cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Third"}}, &third, 201)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": third.ID, "type": "core.html", "lang": "en", "title": "Plan", "body": htmlBody("<p>x</p>")}, &page, 201)
	var pageBoss, mediaBoss struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "pageboss", "password": "Page-Boss-Pw-1234", "display_name": "Page"}, &pageBoss, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "mediaboss", "password": "Media-Boss-Pw-123", "display_name": "Media"}, &mediaBoss, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", page.ID), map[string]any{"subject_type": "user", "subject_id": pageBoss.ID, "permissions": 1 | 8}, nil, 201)
	code, img := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": third.ID, "title": "Chart", "alt": "A chart"}, "chart.png", testPNG(20, 20))
	if code != 201 {
		t.Fatalf("upload: %d", code)
	}
	admin.must("PATCH", fmt.Sprintf("/api/v1/media/%d", img.ID), map[string]any{"acl": []map[string]any{{"subject_type": "user", "subject_id": mediaBoss.ID, "perms": []string{"view", "manage"}}}}, nil, 200)
	for name, id := range map[string]int64{"page manager": pageBoss.ID, "medium manager": mediaBoss.ID} {
		if code := um.do("PUT", fmt.Sprintf("/api/v1/admin/users/%d", id), map[string]any{"password": "Taken-Over-123456"}, nil); code != 403 {
			t.Fatalf("password of a %s set by a user manager: %d", name, code)
		}
	}

	// with the same rights there, the user manager may
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", area.ID), map[string]any{"subject_type": "user", "subject_id": umID, "preset": "manager"}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", other.ID), map[string]any{"subject_type": "user", "subject_id": umID, "preset": "manager"}, nil, 201)
	um.must("PUT", u, map[string]any{"display_name": "Area Boss"}, nil, 200)
	um.must("PUT", fmt.Sprintf("/api/v1/admin/groups/%d/members/%d", g.ID, plain.ID), nil, nil, 204)

	// the members manager of a category: its groups inside it are theirs
	// to fill, a group with rights elsewhere is not
	// (she may choose everybody, as in TestCategoryGroups)
	mc := csUser(t, e, admin, "membersmia", "core.users.list_all")
	var mia struct{ ID int64 }
	if err := e.app.DB.QueryRow(t.Context(), `SELECT id FROM users WHERE username='membersmia'`).Scan(&mia.ID); err != nil {
		t.Fatal(err)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", area.ID), map[string]any{"subject_type": "user", "subject_id": mia.ID, "permissions": 1,
		"actions": []string{"core.categories.members"}}, nil, 201)
	var cg struct {
		ID int64 `json:"id"`
	}
	// published on the whole site by an administrator, so it can get rules
	// in other categories
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/groups", area.ID), map[string]any{"name": "Writers", "scope": "global"}, &cg, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", area.ID), map[string]any{"subject_type": "group", "subject_id": cg.ID, "permissions": 3}, nil, 201)
	members := fmt.Sprintf("/api/v1/category-groups/%d/members/%d", cg.ID, plain.ID)
	var why map[string]any
	if code := mc.do("PUT", members, nil, &why); code != 204 {
		t.Fatalf("members manager adds a member: %d %v", code, why)
	}
	// the group gets rights in another category: adding someone would give
	// them what mia lacks there
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", other.ID), map[string]any{"subject_type": "group", "subject_id": cg.ID, "preset": "manager"}, nil, 201)
	if code := mc.do("PUT", fmt.Sprintf("/api/v1/category-groups/%d/members/%d", cg.ID, mia.ID), nil, nil); code != 403 {
		t.Fatalf("members manager added herself to a group that manages another category: %d", code)
	}
}
