package server_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// TestACLCeiling (security review T1): rights on categories and elements
// of a capped principal are those both people have – also where only the
// rules of the person itself would grant them.
func TestACLCeiling(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	admin := e.client()
	admin.login("admin", adminPW)
	const pw = "Passw0rd!Passw0rd"
	var bob, eve idResp
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": pw, "display_name": "Bob", "roles": []int64{}}, &bob, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "eve", "password": pw, "display_name": "Eve", "roles": []int64{}}, &eve, 201)
	var a, b cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Both"}}, &a, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Bob only"}}, &b, 201)
	for _, r := range []struct{ cat, user int64 }{{a.ID, bob.ID}, {b.ID, bob.ID}, {a.ID, eve.ID}} {
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", r.cat), map[string]any{"subject_type": "user", "subject_id": r.user, "preset": "editor"}, nil, 201)
	}
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": b.ID, "type": "core.html", "title": "Bob's", "body": htmlBody("<p>x</p>")}, &page, 201)
	starter, err := e.app.Auth.LoadPrincipal(ctx, bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	author, err := e.app.Auth.LoadPrincipal(ctx, eve.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := identity.Capped(starter, author)
	ACL := e.app.ACL
	if got, _ := ACL.Perms(ctx, starter, b.ID); got&acl.Edit == 0 {
		t.Fatalf("bob himself edits in his category: %v", got)
	}
	if got, _ := ACL.Perms(ctx, c, b.ID); got != acl.None {
		t.Fatalf("capped by eve, bob has rights where eve has none: %v", got)
	}
	if got, _ := ACL.Perms(ctx, c, a.ID); got&acl.Edit == 0 {
		t.Fatalf("where both edit, the capped principal edits: %v", got)
	}
	if ACL.CanElement(ctx, c, page.ID, b.ID, acl.View) {
		t.Fatal("capped: an element where the author has no rights")
	}
	if acts, _ := ACL.Actions(ctx, c, b.ID); len(acts) != 0 {
		t.Fatalf("capped: named permissions where the author has none: %v", acts)
	}
	if ids, all, _ := ACL.Visible(ctx, c); all || slices.Contains(ids, b.ID) || !slices.Contains(ids, a.ID) {
		t.Fatalf("capped: visible categories %v (all %v)", ids, all)
	}
	if f, _ := ACL.ElementFilter(ctx, c, acl.View); f.All || slices.Contains(f.Cats, b.ID) {
		t.Fatalf("capped: element filter %+v", f)
	}
}
