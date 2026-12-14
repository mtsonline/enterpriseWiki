package server_test

import (
	"context"
	"fmt"
	"testing"
)

// TestPrivacyErasure: the guided erasure of a person. It works on every
// site with the same accounts, in one transaction: own rows go, rows of
// the person in content stay without the person, comments others answered
// stay (anonymized, the text replaced only when the administrator chose
// delete), the person leaves the data of blocks (column and fields), the
// audit keeps the name, and the account goes last. It
// refuses to erase oneself and, without a request, wants a reason.
func TestPrivacyErasure(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	var me struct{ ID int64 }
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username = 'admin'`).Scan(&me.ID); err != nil {
		t.Fatal(err)
	}
	user := func(name string) int64 {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": name, "password": "Pw-" + name + "-Passw0rd!xy", "roles": []int64{}}, &u, 201)
		return u.ID
	}
	pia, bert, cara := user("pia"), user("bert"), user("cara")
	admin.must("POST", "/api/v1/instance/sites", map[string]any{"name": "docs", "title": "Docs", "hostnames": []string{"docs.example.test"}}, nil, 201)

	// a room on a site where the three may read, write and comment
	room := func(host string) int64 {
		admin.host = host
		admin.login("admin", adminPW)
		var c cat
		admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Room"}}, &c, 201)
		for _, u := range []int64{pia, bert, cara} {
			admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": u, "permissions": 1 | 2 | 4, "actions": commenting}, nil, 201)
		}
		return c.ID
	}
	login := func(name, host string) *client {
		c := e.client()
		c.host = host
		c.login(name, "Pw-"+name+"-Passw0rd!xy")
		return c
	}
	page := func(c *client, roomID int64, title string) int64 {
		var el elem
		c.must("POST", "/api/v1/elements", map[string]any{"category_id": roomID, "type": "core.html", "title": title, "body": htmlBody("<p>x</p>")}, &el, 201)
		return el.ID
	}
	comment := func(c *client, pageID int64, body string, parent *int64) int64 {
		var com struct {
			ID int64 `json:"id"`
		}
		c.must("POST", fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", pageID), map[string]any{"body": body, "parent_id": parent}, &com, 201)
		return com.ID
	}
	docsRoom := room("docs.example.test")
	mainRoom := room("")
	piaMain, piaDocs, bertMain, caraMain := login("pia", ""), login("pia", "docs.example.test"), login("bert", ""), login("cara", "")
	mainPage := page(piaMain, mainRoom, "Plan of pia")
	docsPage := page(piaDocs, docsRoom, "Plan of pia on docs")
	answered := comment(piaMain, mainPage, "A question of pia", nil)
	reply := comment(bertMain, mainPage, "The answer of bert", &answered)
	alone := comment(piaMain, mainPage, "A note of pia", nil)
	caraNote := comment(caraMain, mainPage, "A note of cara", nil)
	docsNote := comment(piaDocs, docsPage, "A note of pia on docs", nil)
	comment(login("bert", "docs.example.test"), docsPage, "An answer on docs", &docsNote)

	// data of blocks: pia as the responsible person of a decision (column
	// and field), bert of another; a number that only looks like pia in a
	// kind nobody registered stays
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO site_main.element_data (element_id, lang, kind, source, idx, data, state, person, label) VALUES
		($1, 'en', 'core.macros.decision', 'macro', 1, jsonb_build_object('status', 'open', 'person', $2::bigint, 'title', 'Budget'), 'open', $2, 'Budget'),
		($1, 'en', 'core.macros.decision', 'macro', 2, jsonb_build_object('status', 'open', 'person', $3::bigint, 'title', 'Hiring'), 'open', $3, 'Hiring'),
		($1, 'en', 'example.unknown', 'macro', 1, jsonb_build_object('person', $2::bigint), NULL, NULL, NULL)`, mainPage, pia, bert); err != nil {
		t.Fatal(err)
	}

	// refused: oneself, and without a request no reason
	if st, _ := admin.send("POST", fmt.Sprintf("/api/v1/admin/privacy/erase/%d", me.ID), map[string]any{"reason": "test"}); st != 400 && st != 403 {
		t.Fatalf("erasing oneself: %d", st)
	}
	if st, _ := admin.send("POST", fmt.Sprintf("/api/v1/admin/privacy/erase/%d", pia), map[string]any{}); st != 400 {
		t.Fatalf("no request and no reason: %d", st)
	}
	if st, _ := piaMain.send("GET", fmt.Sprintf("/api/v1/admin/privacy/erase/%d/preview", cara), nil); st != 403 {
		t.Fatalf("preview without the right: %d", st)
	}

	// the preview: comments anonymized by default, delete on choice
	type plan struct {
		Steps []struct {
			Site    string `json:"site"`
			Kind    string `json:"kind"`
			Column  string `json:"column"`
			Entries int64  `json:"entries"`
			Action  string `json:"action"`
			Reason  string `json:"reason"`
			Choice  bool   `json:"choice"`
		} `json:"steps"`
	}
	step := func(p plan, site, column string) (kind, action string, entries int64, choice bool) {
		for _, s := range p.Steps {
			if s.Site == site && s.Column == column {
				return s.Kind, s.Action, s.Entries, s.Choice
			}
		}
		return "", "", 0, false
	}
	var p plan
	admin.must("GET", fmt.Sprintf("/api/v1/admin/privacy/erase/%d/preview", pia), nil, &p, 200)
	kind, action, n, choice := step(p, "main", "plugin_comments.author_id")
	if action != "anonymize" || n != 2 || !choice {
		t.Fatalf("comments by default: %s %d %v (%+v)", action, n, choice, p)
	}
	if _, action, n, _ := step(p, "docs", "elements.created_by"); action != "anonymize" || n != 1 {
		t.Fatalf("the page on docs: %s %d", action, n)
	}
	if _, action, _, _ := step(p, "main", "audit_log.actor"); action != "keep" {
		t.Fatalf("the audit keeps the name: %s", action)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/privacy/erase/%d/preview?delete=%s", pia, kind), nil, &p, 200)
	if _, action, _, _ := step(p, "main", "plugin_comments.author_id"); action != "delete" {
		t.Fatalf("comments with delete chosen: %s", action)
	}

	// pia: erased with a reason, comments switched to delete
	if st, body := admin.send("POST", fmt.Sprintf("/api/v1/admin/privacy/erase/%d", pia), map[string]any{"reason": "Contract ended, data no longer needed", "delete": kind}); st != 200 {
		t.Fatalf("erase pia: %d %s", st, body)
	}
	var users int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM public.users WHERE id = $1`, pia).Scan(&users); err != nil || users != 0 {
		t.Fatalf("the account: %d %v", users, err)
	}
	if st, _ := piaMain.send("GET", "/api/v1/me/privacy", nil); st != 401 {
		t.Fatalf("the session of pia: %d", st)
	}
	for _, x := range []struct {
		schema string
		id     int64
	}{{"site_main", mainPage}, {"site_docs", docsPage}} {
		var by *int64
		if err := e.app.DB.QueryRow(ctx, fmt.Sprintf(`SELECT created_by FROM %s.elements WHERE id = $1`, x.schema), x.id).Scan(&by); err != nil || by != nil {
			t.Fatalf("the page in %s stays without pia: %v %v", x.schema, by, err)
		}
	}
	type com struct {
		by     *int64
		author string
		body   string
	}
	get := func(id int64) (c com, ok bool) {
		err := e.app.DB.QueryRow(ctx, `SELECT author_id, author, body FROM site_main.plugin_comments WHERE id = $1`, id).Scan(&c.by, &c.author, &c.body)
		return c, err == nil
	}
	// on the other site too: the name and text the database would leave behind
	var docsAuthor, docsBody string
	if err := e.app.DB.QueryRow(ctx, `SELECT author, body FROM site_docs.plugin_comments WHERE id = $1`, docsNote).Scan(&docsAuthor, &docsBody); err != nil ||
		docsAuthor != "Deleted person" || docsBody != "(deleted)" {
		t.Fatalf("the answered comment on docs: %q %q %v", docsAuthor, docsBody, err)
	}
	if _, ok := get(alone); ok {
		t.Fatal("the comment nobody answered goes")
	}
	if c, ok := get(answered); !ok || c.by != nil || c.author != "Deleted person" || c.body != "(deleted)" {
		t.Fatalf("the answered comment stays without pia and text: %+v %v", c, ok)
	}
	if c, ok := get(reply); !ok || c.by == nil || *c.by != bert || c.body != "The answer of bert" {
		t.Fatalf("the reply of bert stays: %+v %v", c, ok)
	}
	dataOf := func(kind string, idx int) (person *int64, data map[string]any) {
		t.Helper()
		if err := e.app.DB.QueryRow(ctx, `SELECT person, data FROM site_main.element_data WHERE element_id = $1 AND kind = $2 AND idx = $3`, mainPage, kind, idx).Scan(&person, &data); err != nil {
			t.Fatal(err)
		}
		return person, data
	}
	if person, data := dataOf("core.macros.decision", 1); person != nil || data["person"] != nil || data["title"] != "Budget" {
		t.Fatalf("the decision of pia stays without her: %v %v", person, data)
	}
	if person, data := dataOf("core.macros.decision", 2); person == nil || *person != bert || data["person"] != float64(bert) {
		t.Fatalf("the decision of bert stays: %v %v", person, data)
	}
	if _, data := dataOf("example.unknown", 1); data["person"] != float64(pia) {
		t.Fatalf("a field of an unknown kind stays: %v", data)
	}
	var audits int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM site_main.audit_log WHERE action = 'privacy.erase' AND entity_type = 'user' AND entity_id = $1`, pia).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("the audit entry: %d %v", audits, err)
	}

	// another node deletes docs while this one still lists it: the
	// preview and the erasure go on without it
	if _, err := e.app.DB.Exec(ctx, `UPDATE sites SET disabled = true WHERE name = 'docs'; DROP SCHEMA site_docs CASCADE`); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/privacy/erase/%d/preview", cara), nil, &p, 200)

	// cara: the default keeps her comment, anonymized, with its text
	admin.must("POST", fmt.Sprintf("/api/v1/admin/privacy/erase/%d", cara), map[string]any{"reason": "Asked by phone, confirmed in person"}, nil, 200)
	if c, ok := get(caraNote); !ok || c.by != nil || c.author != "Deleted person" || c.body != "A note of cara" {
		t.Fatalf("the comment of cara by default: %+v %v", c, ok)
	}

	// no SDK plugin here: nothing left to erase in extensions
	var left struct {
		Plugins []any `json:"plugins"`
	}
	admin.must("GET", "/api/v1/admin/privacy/erase-plugins", nil, &left, 200)
	if len(left.Plugins) != 0 {
		t.Fatalf("plugins: %+v", left.Plugins)
	}
}
