package server_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// TestMediaVisibleNames: the media many people may see, read at once for
// lists (statistics), are exactly those Get lets each of them see: by the
// category, by a page that embeds a file, and by own rules.
func TestMediaVisibleNames(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var bob struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": "Bob-Passw0rd!xy", "display_name": "Bob"}, &bob, 201)
	var public, closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Public"}}, &public, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", public.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
	upload := func(category int64, title string) int64 {
		t.Helper()
		code, m := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": category, "title": title}, title+".png", testPNG(8, 8))
		if code != 201 {
			t.Fatalf("upload %s: %d", title, code)
		}
		return m.ID
	}
	open := upload(public.ID, "Open")
	hidden := upload(closed.ID, "Hidden")
	embedded := upload(closed.ID, "Embedded")
	own := upload(public.ID, "Own")
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": public.ID, "type": "core.html", "title": "Shows one",
		"body": htmlBody(fmt.Sprintf(`<p><img src="/api/v1/media/%d/view" alt="x"></p>`, embedded))}, nil, 201)
	admin.must("PATCH", fmt.Sprintf("/api/v1/media/%d", own), map[string]any{"acl": []map[string]any{{"subject_type": "user", "subject_id": bob.ID, "perms": []string{"view"}}}}, nil, 200)
	ids := []int64{open, hidden, embedded, own, 999999}

	for name, p := range map[string]*identity.Principal{
		"guest": nil,
		"bob":   {UserID: bob.ID},
		"admin": {UserID: 1, IsAdmin: true},
	} {
		ctx := identity.WithSite(context.Background(), e.app.Site)
		if p != nil {
			ctx = identity.With(ctx, p)
		}
		got, err := e.app.Media.VisibleNames(ctx, ids)
		if err != nil {
			t.Fatal(err)
		}
		var want []int64
		for _, id := range ids {
			if _, err := e.app.Media.Get(ctx, id); err == nil {
				want = append(want, id)
			}
		}
		if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, want) {
			t.Fatalf("%s: visible %v, Get lets see %v", name, keys, want)
		}
		if len(want) == 0 {
			t.Fatalf("%s sees nothing: the test proves nothing", name)
		}
	}
	// the names: the title
	ctx := identity.With(identity.WithSite(context.Background(), e.app.Site), &identity.Principal{UserID: 1, IsAdmin: true})
	if got, _ := e.app.Media.VisibleNames(ctx, []int64{open}); got[open] != "Open" {
		t.Fatalf("name: %v", got)
	}
}
