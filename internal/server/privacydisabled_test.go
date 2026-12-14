package server_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// TestPrivacyDisabledSite: a disabled site with the accounts of the
// instance still holds the person's data (decision of 14.12.2026). The
// overview counts them and names the site, the copy holds them (without
// titles: nothing on a disabled site is visible), and the guided erasure
// reaches them, all without opening the site.
func TestPrivacyDisabledSite(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	user := func(name string) int64 {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": name, "password": "Pw-" + name + "-Passw0rd!xy", "roles": []int64{}}, &u, 201)
		return u.ID
	}
	pia, bert := user("pia"), user("bert")
	admin.must("POST", "/api/v1/instance/sites", map[string]any{"name": "docs", "title": "Docs", "hostnames": []string{"docs.example.test"}}, nil, 201)
	// a site with accounts of its own: its first administrator has the
	// account number of the administrator of main, and is another person
	admin.must("POST", "/api/v1/instance/sites", map[string]any{"name": "own", "title": "Own", "hostnames": []string{"own.example.test"}, "accounts": "separate",
		"admin": map[string]string{"username": "boss", "password": "Pw-boss-Passw0rd!xy"}}, nil, 201)
	login := func(name, host string) *client {
		c := e.client()
		c.host = host
		c.login(name, "Pw-"+name+"-Passw0rd!xy")
		return c
	}
	// on docs: a page of pia with her comment, which bert answers
	admin.host = "docs.example.test"
	admin.login("admin", adminPW)
	var room cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Room on docs"}}, &room, 201)
	for _, u := range []int64{pia, bert} {
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", room.ID), map[string]any{"subject_type": "user", "subject_id": u, "permissions": 1 | 2 | 4, "actions": commenting}, nil, 201)
	}
	piaDocs := login("pia", "docs.example.test")
	var page elem
	piaDocs.must("POST", "/api/v1/elements", map[string]any{"category_id": room.ID, "type": "core.html", "title": "Plan on docs", "body": htmlBody("<p>x</p>")}, &page, 201)
	var note struct{ ID int64 }
	piaDocs.must("POST", fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", page.ID), map[string]any{"body": "A note of pia"}, &note, 201)
	login("bert", "docs.example.test").must("POST", fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", page.ID), map[string]any{"body": "An answer", "parent_id": note.ID}, nil, 201)
	admin.host = ""
	admin.login("admin", adminPW)
	boss := e.client()
	boss.host = "own.example.test"
	boss.login("boss", "Pw-boss-Passw0rd!xy")
	var oc cat
	boss.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Own room"}}, &oc, 201)
	admin.must("PATCH", "/api/v1/instance/sites/docs", map[string]any{"disabled": true}, nil, 200)
	admin.must("PATCH", "/api/v1/instance/sites/own", map[string]any{"disabled": true}, nil, 200)

	// the overview on main: the entries on docs counted, docs named
	piaMain := login("pia", "")
	var mine struct {
		Kinds []struct {
			Key    string           `json:"key"`
			BySite map[string]int64 `json:"by_site"`
		} `json:"kinds"`
		Disabled []string `json:"disabled_sites"`
	}
	piaMain.must("GET", "/api/v1/me/privacy", nil, &mine, 200)
	if len(mine.Disabled) != 1 || mine.Disabled[0] != "docs" {
		t.Fatalf("the disabled site named: %v", mine.Disabled)
	}
	found := false
	for _, k := range mine.Kinds {
		if k.Key == "core.content" && k.BySite["docs"] >= 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("the page on docs counted: %+v", mine.Kinds)
	}

	// the copy: docs in its own folder, the page without its title
	var ex struct {
		ID int64 `json:"id"`
	}
	piaMain.must("POST", "/api/v1/me/privacy/exports", nil, &ex, 202)
	if err := e.app.RunPrivacyExports(ctx); err != nil {
		t.Fatal(err)
	}
	files := fetchCopy(t, piaMain, ex.ID)
	var inDocs bool
	for name, b := range files {
		if strings.HasPrefix(name, "sites/docs/") {
			inDocs = true
			if strings.Contains(string(b), "Plan on docs") {
				t.Fatalf("%s: a title from a disabled site", name)
			}
		}
	}
	if !inDocs {
		t.Fatal("the data on docs are missing in the copy")
	}

	// the administrator's copy: nothing of the disabled site with accounts of its own
	var ax struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/me/privacy/exports", nil, &ax, 202)
	if err := e.app.RunPrivacyExports(ctx); err != nil {
		t.Fatal(err)
	}
	for name, b := range fetchCopy(t, admin, ax.ID) {
		if strings.HasPrefix(name, "sites/own/") || strings.Contains(string(b), "Own room") {
			t.Fatalf("%s holds data of the disabled site with accounts of its own", name)
		}
	}

	// the erasure reaches docs: the answered comment stays without pia
	admin.must("POST", fmt.Sprintf("/api/v1/admin/privacy/erase/%d", pia), map[string]any{"reason": "Left the organisation."}, nil, 200)
	var author string
	var by *int64
	if err := e.app.DB.QueryRow(ctx, `SELECT author, author_id FROM site_docs.plugin_comments WHERE id = $1`, note.ID).Scan(&author, &by); err != nil ||
		author != "Deleted person" || by != nil {
		t.Fatalf("the comment on the disabled site: %q %v %v", author, by, err)
	}
	// docs stays disabled and closed
	if e.app.Instance.Site("docs") != nil || e.app.Instance.Site("own") != nil {
		t.Fatal("a disabled site was opened")
	}
}
