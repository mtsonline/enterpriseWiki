package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestProperties covers definitions (global, per category, inherited),
// types and validation, free properties, computed values, saving with the
// element and drafts, restricted visibility, queries and the report.
func TestProperties(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c, sub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Projects"}}, &c, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": c.ID, "titles": map[string]string{"en": "Active"}}, &sub, 201)
	def := func(body map[string]any, want int) propDef {
		var d propDef
		admin.must("POST", "/api/v1/x/core.properties/defs", body, &d, want)
		return d
	}
	choices := []map[string]any{{"value": "Open", "color": "blue"}, {"value": "Review", "color": "yellow"}, {"value": "Done", "color": "green"}}
	def(map[string]any{"key": "status", "type": "status", "labels": map[string]string{"en": "Status", "de": "Status"}, "options": map[string]any{"choices": choices}, "default": "Open"}, 201)
	def(map[string]any{"category_id": c.ID, "key": "budget", "type": "currency", "labels": map[string]string{"en": "Budget"}, "options": map[string]any{"currency": "EUR", "min": 0}}, 201)
	def(map[string]any{"category_id": c.ID, "key": "due", "type": "date", "labels": map[string]string{"en": "Due"}}, 201)
	def(map[string]any{"category_id": c.ID, "key": "owner", "type": "user", "labels": map[string]string{"en": "Owner"}}, 201)
	def(map[string]any{"category_id": c.ID, "key": "ref", "type": "autonumber", "options": map[string]any{"prefix": "REQ-", "digits": 4}}, 201)
	def(map[string]any{"category_id": c.ID, "key": "double", "type": "formula", "options": map[string]any{"formula": "budget * 2 + (due - due)"}}, 201)
	// invalid definitions
	def(map[string]any{"key": "Bad Key", "type": "text"}, 400)
	def(map[string]any{"key": "title", "type": "text"}, 400)
	def(map[string]any{"key": "x", "type": "nope"}, 400)
	def(map[string]any{"key": "x", "type": "text", "options": map[string]any{"pattern": "("}}, 400)
	def(map[string]any{"key": "x", "type": "formula", "options": map[string]any{"formula": "budget +"}}, 400)
	def(map[string]any{"key": "x", "type": "formula", "options": map[string]any{"formula": "system(1)"}}, 400)
	def(map[string]any{"key": "status", "type": "text"}, 409)

	// a role whose members see the property "secret"
	var role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Controllers"}, &role, 201)
	def(map[string]any{"category_id": c.ID, "key": "secret", "type": "text", "view_subjects": []map[string]any{{"type": "role", "id": role.ID}}}, 201)

	// saving with the element (field core.properties); autonumber and formula
	var p1, p2, p3 elem
	fields := func(values map[string]any) map[string]any {
		return map[string]any{"core.properties": map[string]any{"values": values}}
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Alpha", "body": htmlBody("<p>a</p>"),
		"fields": fields(map[string]any{"budget": 300, "due": "2030-01-01", "status": "review", "secret": "s3cret <b>"})}, &p1, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": sub.ID, "type": "core.html", "title": "Beta", "body": htmlBody("<p>b</p>"),
		"fields": fields(map[string]any{"budget": "20,5", "due": time.Now().AddDate(0, 0, 10).Format("2006-01-02")})}, &p2, 201)
	// created without the field: default and number anyway
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Gamma", "body": htmlBody("<p>g</p>")}, &p3, 201)
	get := func(cl *client, id int64) propItems {
		var p propItems
		cl.must("GET", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", id), nil, &p, 200)
		return p
	}
	a := get(admin, p1.ID)
	if a.value("status") != `"Review"` || a.value("budget") != "300" || a.value("ref") != `"REQ-0001"` || a.value("double") != "600" {
		t.Fatalf("alpha: %+v", a)
	}
	if b := get(admin, p2.ID); b.value("budget") != "20.5" || b.value("status") != `"Open"` || b.value("ref") != `"REQ-0002"` || b.value("double") != "41" {
		t.Fatalf("beta: %+v", b)
	}
	if g := get(admin, p3.ID); g.value("status") != `"Open"` || g.value("ref") != `"REQ-0003"` {
		t.Fatalf("gamma: %+v", g)
	}
	// validation
	bad := func(values map[string]any) {
		t.Helper()
		if code := admin.do("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", p1.ID), map[string]any{"values": values}, nil); code != 400 {
			t.Fatalf("accepted %v: %d", values, code)
		}
	}
	bad(map[string]any{"due": "tomorrow"})
	bad(map[string]any{"status": "Unknown"})
	bad(map[string]any{"budget": -5})
	bad(map[string]any{"ref": "REQ-9"})
	bad(map[string]any{"tags": []string{"x"}})
	bad(map[string]any{"Owner Name": "x"})
	bad(map[string]any{"link": "javascript:alert(1)"}) // a free one needs a type ...
	if code := admin.do("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", p1.ID), map[string]any{"values": map[string]any{"link": "javascript:alert(1)"},
		"free": map[string]any{"link": map[string]any{"type": "url"}}}, nil); code != 400 {
		t.Fatalf("javascript link: %d", code)
	}
	// a free property; the formula follows changes
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", p1.ID), map[string]any{"values": map[string]any{"room": "B 2.14", "budget": 400},
		"free": map[string]any{"room": map[string]any{"type": "text", "label": "Room"}}}, nil, 200)
	if a = get(admin, p1.ID); a.value("room") != `"B 2.14"` || a.value("double") != "800" || a.value("ref") != `"REQ-0001"` {
		t.Fatalf("free and formula: %+v", a)
	}
	// free properties can be forbidden per category
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/settings/%d", sub.ID), map[string]any{"free": "deny"}, nil, 200)
	if code := admin.do("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", p2.ID), map[string]any{"values": map[string]any{"room": "x"},
		"free": map[string]any{"room": map[string]any{"type": "text"}}}, nil); code != 403 {
		t.Fatalf("free property where forbidden: %d", code)
	}

	// drafts keep the fields; publishing stores them
	var d struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/drafts", map[string]any{"element_id": p3.ID, "lang": "en", "title": "Gamma", "body": htmlBody("<p>g2</p>"), "base_rev": 1,
		"fields": fields(map[string]any{"budget": 70})}, &d, 201)
	if g := get(admin, p3.ID); g.has("budget") && g.value("budget") != "null" && g.value("budget") != "" {
		t.Fatalf("draft changed the element: %+v", g)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/drafts/%d/publish", d.ID), map[string]any{}, nil, 200)
	if g := get(admin, p3.ID); g.value("budget") != "70" || g.value("double") != "140" {
		t.Fatalf("published draft: %+v", g)
	}
	// unknown fields are refused (no silent loss)
	if code := admin.do("PUT", fmt.Sprintf("/api/v1/elements/%d", p3.ID), map[string]any{"lang": "en", "title": "Gamma", "body": htmlBody("<p>g</p>"),
		"fields": map[string]any{"nope": 1}}, nil); code != 400 {
		t.Fatalf("unknown field: %d", code)
	}

	// queries
	query := func(cl *client, q map[string]any, want int) propResult {
		var r propResult
		cl.must("POST", "/api/v1/x/core.properties/query", q, &r, want)
		return r
	}
	src := []map[string]any{{"kind": "category", "id": c.ID, "sub": true}}
	if r := query(admin, map[string]any{"sources": src, "sort": []map[string]any{{"key": "budget"}}}, 200); r.titles() != "Beta,Gamma,Alpha" {
		t.Fatalf("sort by budget: %s", r.titles())
	}
	if r := query(admin, map[string]any{"sources": src, "filters": []map[string]any{{"key": "due", "op": "le", "value": "today+30d"}, {"key": "due", "op": "ge", "value": "today"}}}, 200); r.titles() != "Beta" {
		t.Fatalf("relative dates: %s", r.titles())
	}
	if r := query(admin, map[string]any{"sources": src, "filters": []map[string]any{{"key": "status", "op": "in", "value": []string{"open"}}}, "sort": []map[string]any{{"key": "title", "desc": true}}}, 200); r.titles() != "Gamma,Beta" {
		t.Fatalf("status in: %s", r.titles())
	}
	if r := query(admin, map[string]any{"sources": src, "filters": []map[string]any{{"key": "status", "op": "ne", "value": "Open"}}}, 200); r.titles() != "Alpha" {
		t.Fatalf("status ne: %s", r.titles())
	}
	if r := query(admin, map[string]any{"sources": src, "filters": []map[string]any{{"key": "room", "op": "empty"}}}, 200); r.Total != 2 {
		t.Fatalf("empty: %+v", r)
	}
	g := query(admin, map[string]any{"sources": src, "group": "status", "agg": "sum", "agg_key": "budget"}, 200)
	sums := map[string]float64{}
	for _, x := range g.Groups {
		sums[string(x.Key)] = x.Value
	}
	if sums[`"Open"`] != 90.5 || sums[`"Review"`] != 400 {
		t.Fatalf("groups: %+v", g)
	}
	query(admin, map[string]any{"filters": []map[string]any{{"key": "budget", "op": "contains", "value": "x"}}}, 400)
	query(admin, map[string]any{"filters": []map[string]any{{"key": "x'; DROP TABLE elements; --", "op": "eq", "value": "1"}}}, 400)

	// readers: no hidden property, not in filters, sorting or sums
	pw := "Passw0rd!Passw0rd"
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "reader", "password": pw, "display_name": "Reader", "roles": []int64{}}, nil, 201)
	r := e.client()
	r.login("reader", pw)
	ra := get(r, p1.ID)
	if ra.has("secret") || ra.value("budget") != "400" || ra.CanAddFree {
		t.Fatalf("reader sees: %+v", ra)
	}
	for _, it := range ra.Items {
		if it.CanEdit {
			t.Fatalf("reader may edit %s", it.Key)
		}
	}
	query(r, map[string]any{"sources": src, "filters": []map[string]any{{"key": "secret", "op": "notempty"}}}, 400)
	query(r, map[string]any{"sources": src, "sort": []map[string]any{{"key": "secret"}}}, 400)
	query(r, map[string]any{"sources": src, "group": "secret"}, 400)
	if rr := query(r, map[string]any{"sources": src}, 200); strings.Contains(fmt.Sprint(rr.Rows), "s3cret") {
		t.Fatal("hidden value in rows")
	}
	if code := r.do("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", p1.ID), map[string]any{"values": map[string]any{"budget": 1}}, nil); code != 403 {
		t.Fatalf("reader changed a property: %d", code)
	}
	if code := r.do("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "y", "type": "text"}, nil); code != 403 {
		t.Fatalf("reader defined a property: %d", code)
	}
	var hist []struct{ Key string }
	r.must("GET", fmt.Sprintf("/api/v1/x/core.properties/history/%d", p1.ID), nil, &hist, 200)
	for _, x := range hist {
		if x.Key == "secret" {
			t.Fatal("hidden property in the history")
		}
	}
	// members of the role see it
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ctrl", "password": pw, "display_name": "Ctrl", "roles": []int64{role.ID}}, nil, 201)
	cc := e.client()
	cc.login("ctrl", pw)
	if x := get(cc, p1.ID); !strings.Contains(x.value("secret"), "s3cret") {
		t.Fatalf("role member: %+v", x)
	}
	// guests see nothing of a category without guest access
	if code := e.client().do("POST", "/api/v1/x/core.properties/query", map[string]any{"sources": src}, nil); code == 200 {
		var gr propResult
		e.client().must("POST", "/api/v1/x/core.properties/query", map[string]any{"sources": src}, &gr, 200)
		if gr.Total != 0 {
			t.Fatalf("guest rows: %+v", gr)
		}
	}

	// report macro: escaped, with the rights of the reader
	var rep elem
	body := `<div data-macro="properties" data-params='{"columns":"status,budget,secret","sorting":"-budget","conditions":"budget >= 1"}'></div>`
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Report", "body": htmlBody(body)}, &rep, 201)
	var v elem
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", rep.ID), nil, &v, 200)
	if !strings.Contains(v.HTML, "s3cret &lt;b&gt;") || strings.Contains(v.HTML, "s3cret <b>") || strings.Index(v.HTML, "Alpha") > strings.Index(v.HTML, "Gamma") {
		t.Fatalf("report: %s", v.HTML)
	}
	r.must("GET", fmt.Sprintf("/api/v1/elements/%d", rep.ID), nil, &v, 200)
	if strings.Contains(v.HTML, "s3cret") || !strings.Contains(v.HTML, "Alpha") {
		t.Fatalf("report for readers: %s", v.HTML)
	}

	// CSV: no formulas for spreadsheets
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", p1.ID), map[string]any{"values": map[string]any{"room": "=HYPERLINK(\"x\")"}}, nil, 200)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/core.properties/query.csv", strings.NewReader(fmt.Sprintf(`{"sources":[{"kind":"category","id":%d,"sub":true}],"columns":["room"]}`, c.ID)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "ewiki")
	resp, err := admin.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	csv, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(csv), `'=HYPERLINK`) {
		t.Fatalf("csv %d: %s", resp.StatusCode, csv)
	}

	// removing a definition keeps the values as free properties
	var defs struct {
		Defs []struct {
			ID  int64  `json:"id"`
			Key string `json:"key"`
		} `json:"defs"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/core.properties/defs?category=%d", c.ID), nil, &defs, 200)
	for _, x := range defs.Defs {
		if x.Key == "due" {
			admin.must("DELETE", fmt.Sprintf("/api/v1/x/core.properties/defs/%d", x.ID), nil, nil, 204)
		}
	}
	if a = get(admin, p1.ID); a.value("due") != `"2030-01-01"` {
		t.Fatalf("after removing the definition: %+v", a)
	}
}

type propDef struct {
	ID int64 `json:"id"`
}

type propItems struct {
	Items []struct {
		Key     string          `json:"key"`
		Type    string          `json:"type"`
		Label   string          `json:"label"`
		Value   json.RawMessage `json:"value"`
		CanEdit bool            `json:"can_edit"`
	} `json:"items"`
	CanAddFree bool `json:"can_add_free"`
}

func (p propItems) value(key string) string {
	for _, i := range p.Items {
		if i.Key == key {
			return string(i.Value)
		}
	}
	return ""
}

func (p propItems) has(key string) bool {
	for _, i := range p.Items {
		if i.Key == key {
			return true
		}
	}
	return false
}

type propResult struct {
	Rows []struct {
		ID     int64                      `json:"id"`
		Title  string                     `json:"title"`
		Values map[string]json.RawMessage `json:"values"`
	} `json:"rows"`
	Groups []struct {
		Key   json.RawMessage `json:"key"`
		Value float64         `json:"value"`
		Count int             `json:"count"`
	} `json:"groups"`
	Total int `json:"total"`
}

func (r propResult) titles() string {
	var out []string
	for _, x := range r.Rows {
		out = append(out, x.Title)
	}
	return strings.Join(out, ",")
}

// label returns the shown name of a property.
func (p propItems) label(key string) string {
	for _, i := range p.Items {
		if i.Key == key {
			return i.Label
		}
	}
	return ""
}

// TestPropertiesPersonal: personal statuses (plan "Umschaltbarer Status",
// part 1). Their owner defines them in the profile and alone places them
// on a page; everyone who reads the page sees the value with its name;
// whoever may edit the page changes it. They never apply by category, the
// administration does not change them, their keys never collide, and
// their values stay when the definition or the account goes.
func TestPropertiesPersonal(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &c, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "authenticated", "permissions": 3}, nil, 201)
	pw := "Passw0rd!Passw0rd"
	for _, u := range []string{"pia", "max"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": pw, "roles": []int64{}}, nil, 201)
	}
	pia, max := e.client(), e.client()
	pia.login("pia", pw)
	max.login("max", pw)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>p</p>")}, &page, 201)

	type pdef struct {
		ID      int64             `json:"id"`
		Key     string            `json:"key"`
		Labels  map[string]string `json:"labels"`
		OwnerID *int64            `json:"owner_id"`
	}
	choices := []map[string]any{{"value": "open", "color": "grey"}, {"value": "done", "color": "green"}}
	var d pdef
	pia.must("POST", "/api/v1/x/core.properties/me/defs", map[string]any{"key": "review", "labels": map[string]string{"en": "Review"}, "options": map[string]any{"choices": choices}}, &d, 201)
	var piaID int64
	if err := e.app.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE username = 'pia'`).Scan(&piaID); err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("u%d_review", piaID)
	if d.Key != key || d.OwnerID == nil || *d.OwnerID != piaID {
		t.Fatalf("pia's status: %+v", d)
	}
	for _, bad := range []map[string]any{
		{"key": "x", "type": "text", "options": map[string]any{}},
		{"key": "x", "options": map[string]any{"choices": []any{}}},
		{"key": "Bad Key", "options": map[string]any{"choices": choices}},
	} {
		if code := pia.do("POST", "/api/v1/x/core.properties/me/defs", bad, nil); code != 400 {
			t.Fatalf("personal definition %v: %d", bad, code)
		}
	}
	if code := pia.do("POST", "/api/v1/x/core.properties/me/defs", map[string]any{"key": "review", "options": map[string]any{"choices": choices}}, nil); code != 409 {
		t.Fatalf("the same key twice: %d", code)
	}
	var list struct {
		Defs []pdef `json:"defs"`
	}
	max.must("GET", "/api/v1/x/core.properties/me/defs", nil, &list, 200)
	if len(list.Defs) != 0 {
		t.Fatalf("max sees pia's statuses as his: %+v", list.Defs)
	}
	// only its owner changes it, never the administration
	if code := max.do("PUT", fmt.Sprintf("/api/v1/x/core.properties/me/defs/%d", d.ID), map[string]any{"options": map[string]any{"choices": choices}}, nil); code != 404 {
		t.Fatalf("max changes pia's status: %d", code)
	}
	if code := admin.do("PUT", fmt.Sprintf("/api/v1/x/core.properties/defs/%d", d.ID), map[string]any{"type": "status", "options": map[string]any{"choices": choices}}, nil); code != 404 {
		t.Fatalf("the administration changes pia's status: %d", code)
	}
	if code := admin.do("DELETE", fmt.Sprintf("/api/v1/x/core.properties/defs/%d", d.ID), nil, nil); code != 404 {
		t.Fatalf("the administration deletes pia's status: %d", code)
	}
	// its key prefix belongs to personal statuses: no definition, no free property
	if code := admin.do("POST", "/api/v1/x/core.properties/defs", map[string]any{"key": key, "type": "status", "options": map[string]any{"choices": choices}}, nil); code != 400 {
		t.Fatalf("a global definition with a personal key: %d", code)
	}
	if code := admin.do("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID), map[string]any{"values": map[string]any{"u999_x": "y"},
		"free": map[string]any{"u999_x": map[string]any{"type": "text", "label": "X"}}}, nil); code != 400 {
		t.Fatalf("a free property with a personal key: %d", code)
	}
	// never by category
	var catDefs struct {
		Defs []pdef `json:"defs"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/core.properties/defs?category=%d", c.ID), nil, &catDefs, 200)
	admin.must("GET", "/api/v1/x/core.properties/defs", nil, &list, 200)
	for _, x := range append(catDefs.Defs, list.Defs...) {
		if x.ID == d.ID {
			t.Fatal("a personal status in the definitions of the administration")
		}
	}
	// only its owner places it; then whoever may edit changes it; all see it
	put := func(cl *client, v string) int {
		return cl.do("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID), map[string]any{"values": map[string]any{key: v}}, nil)
	}
	if code := put(max, "open"); code != 403 {
		t.Fatalf("max places pia's status: %d", code)
	}
	if code := put(pia, "open"); code != 200 {
		t.Fatalf("pia places her status: %d", code)
	}
	if code := put(max, "done"); code != 200 {
		t.Fatalf("max changes the placed status: %d", code)
	}
	var shown propItems
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "reader", "password": pw, "roles": []int64{}}, nil, 201)
	r := e.client()
	r.login("reader", pw)
	r.must("GET", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID), nil, &shown, 200)
	if shown.value(key) != `"done"` || shown.label(key) != "Review" {
		t.Fatalf("readers see the status with its name: %+v", shown)
	}
	// deleting the definition keeps the value, with its name
	pia.must("DELETE", fmt.Sprintf("/api/v1/x/core.properties/me/defs/%d", d.ID), nil, nil, 204)
	r.must("GET", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID), nil, &shown, 200)
	if shown.value(key) != `"done"` || shown.label(key) != "Review" {
		t.Fatalf("the value after the definition went: %+v", shown)
	}
	// deleting the account keeps the value too
	var d2 pdef
	pia.must("POST", "/api/v1/x/core.properties/me/defs", map[string]any{"key": "phase", "labels": map[string]string{"en": "Phase"}, "options": map[string]any{"choices": choices}}, &d2, 201)
	// the value of the deleted status stays changeable, like any free
	// property (by those who may change free properties)
	if code := put(admin, "open"); code != 200 {
		t.Fatalf("changing the value of a deleted status: %d", code)
	}
	k2 := fmt.Sprintf("u%d_phase", piaID)
	pia.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID), map[string]any{"values": map[string]any{k2: "done"}}, nil, 200)
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/users/%d", piaID), nil, nil, 204)
	r.must("GET", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID), nil, &shown, 200)
	if shown.value(k2) != `"done"` || shown.label(k2) != "Phase" {
		t.Fatalf("the value after the account went: %+v", shown)
	}
}

// TestPropertiesBlocks: values per block (plan "Umschaltbarer Status",
// part 3). A block of the content has a value of its own of a defined
// property, with the rights of the page; the value of the page stays
// apart (also in reports and workflow triggers); page and blocks share
// one history.
func TestPropertiesBlocks(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Rows"}}, &c, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "authenticated", "permissions": 3}, nil, 201)
	choices := []map[string]any{{"value": "open", "color": "grey"}, {"value": "done", "color": "#1b5e20"}}
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "state", "type": "status", "labels": map[string]string{"en": "State"}, "options": map[string]any{"choices": choices}}, nil, 201)
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "twice", "type": "formula", "options": map[string]any{"formula": "1 + 1"}}, nil, 201)
	pw := "Passw0rd!Passw0rd"
	for _, u := range []string{"pia", "max"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": pw, "roles": []int64{}}, nil, 201)
	}
	pia, max := e.client(), e.client()
	pia.login("pia", pw)
	max.login("max", pw)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Table", "body": htmlBody("<p>t</p>")}, &page, 201)
	type blocks struct {
		Values map[string]map[string]json.RawMessage `json:"values"`
		Defs   map[string]struct {
			Label   string `json:"label"`
			CanEdit bool   `json:"can_edit"`
		} `json:"defs"`
	}
	put := func(cl *client, block string, values map[string]any) int {
		return cl.do("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d/blocks/%s", page.ID, block), map[string]any{"values": values}, nil)
	}
	if code := put(pia, "row-1", map[string]any{"state": "open"}); code != 200 {
		t.Fatalf("an editor sets the value of a block: %d", code)
	}
	if code := put(pia, "row-2", map[string]any{"state": "done"}); code != 200 {
		t.Fatal(code)
	}
	for _, bad := range []struct {
		block  string
		values map[string]any
	}{
		{"Row 1", map[string]any{"state": "open"}},         // not an id of a block
		{"row-1", map[string]any{"nosuchkey": "x"}},        // not defined here
		{"row-1", map[string]any{"twice": 3}},              // computed
		{"row-1", map[string]any{"state": "nosuchchoice"}}, // not a choice
	} {
		if code := put(pia, bad.block, bad.values); code != 400 {
			t.Fatalf("%s %v: %d", bad.block, bad.values, code)
		}
	}
	// everyone who may edit the page sees and changes the values; guests do not see them
	var b blocks
	max.must("GET", fmt.Sprintf("/api/v1/x/core.properties/elements/%d/blocks", page.ID), nil, &b, 200)
	if string(b.Values["row-1"]["state"]) != `"open"` || string(b.Values["row-2"]["state"]) != `"done"` || b.Defs["state"].Label != "State" || !b.Defs["state"].CanEdit {
		t.Fatalf("the values of the blocks: %+v", b)
	}
	guest := e.client()
	if code := guest.do("GET", fmt.Sprintf("/api/v1/x/core.properties/elements/%d/blocks", page.ID), nil, nil); code != 401 && code != 403 && code != 404 {
		t.Fatalf("a guest sees the values of the blocks: %d", code)
	}
	// the value of the page stays apart, also in reports
	var shown propItems
	admin.must("GET", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID), nil, &shown, 200)
	if v := shown.value("state"); v != "" && v != "null" {
		t.Fatalf("a value of a block became the value of the page: %s", v)
	}
	var res propResult
	admin.must("POST", "/api/v1/x/core.properties/query", map[string]any{"sources": []map[string]any{{"kind": "category", "id": c.ID}},
		"filters": []map[string]any{{"key": "state", "op": "in", "value": []string{"open"}}}}, &res, 200)
	if res.titles() != "" {
		t.Fatalf("a report found the page by the value of a block: %s", res.titles())
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID), map[string]any{"values": map[string]any{"state": "done"}}, nil, 200)
	b = blocks{}
	max.must("GET", fmt.Sprintf("/api/v1/x/core.properties/elements/%d/blocks", page.ID), nil, &b, 200)
	if string(b.Values["row-1"]["state"]) != `"open"` {
		t.Fatalf("the value of the page changed a block: %+v", b.Values)
	}
	// removed; one history for page and blocks
	if code := put(max, "row-2", map[string]any{"state": nil}); code != 200 {
		t.Fatal(code)
	}
	b = blocks{} // decoding merges into maps: start empty
	max.must("GET", fmt.Sprintf("/api/v1/x/core.properties/elements/%d/blocks", page.ID), nil, &b, 200)
	if _, ok := b.Values["row-2"]; ok || string(b.Values["row-1"]["state"]) != `"open"` {
		t.Fatalf("removed in row-2 only: %+v", b.Values)
	}
	var hist []struct {
		Key   string          `json:"key"`
		Block string          `json:"block"`
		Value json.RawMessage `json:"value"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/core.properties/history/%d", page.ID), nil, &hist, 200)
	var page1, row2 int
	for _, x := range hist {
		switch {
		case x.Key == "state" && x.Block == "":
			page1++
		case x.Key == "state" && x.Block == "row-2":
			row2++
		}
	}
	if page1 != 1 || row2 != 2 {
		t.Fatalf("history: page %d, row-2 %d: %+v", page1, row2, hist)
	}
	// a personal status in a block: placed by its owner only
	var d struct {
		Key string `json:"key"`
	}
	pia.must("POST", "/api/v1/x/core.properties/me/defs", map[string]any{"key": "check", "labels": map[string]string{"en": "Check"}, "options": map[string]any{"choices": choices}}, &d, 201)
	if code := put(max, "row-3", map[string]any{d.Key: "open"}); code != 403 {
		t.Fatalf("max places pia's status in a block: %d", code)
	}
	if code := put(pia, "row-3", map[string]any{d.Key: "open"}); code != 200 {
		t.Fatalf("pia places her status in a block: %d", code)
	}
	if code := put(max, "row-3", map[string]any{d.Key: "done"}); code != 200 {
		t.Fatalf("max changes the placed status: %d", code)
	}
}

// TestPropertiesStatusMacro: the macro "status" with a property shows the
// current value of the page or of its block to every reader, never more
// than the rights allow, offers the switch only to editors, and tells the
// watchers of the page when a status is switched (plan "Umschaltbarer
// Status", part 4).
func TestPropertiesStatusMacro(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board"}}, &c, 201)
	pw := "Passw0rd!Passw0rd"
	ids := map[string]int64{}
	for _, u := range []string{"ed", "rita"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": pw, "roles": []int64{}}, nil, 201)
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username=$1`, u).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[u] = id
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": ids["ed"], "preset": "editor"}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": ids["rita"], "preset": "reader"}, nil, 201)
	ed, rita := e.client(), e.client()
	ed.login("ed", pw)
	rita.login("rita", pw)
	choices := []map[string]any{{"value": "open", "labels": map[string]string{"en": "Open"}, "color": "grey"}, {"value": "done", "labels": map[string]string{"en": "Done"}, "color": "#1b5e20"}}
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "state", "type": "status", "labels": map[string]string{"en": "State"}, "options": map[string]any{"choices": choices}}, nil, 201)
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "note", "type": "text", "labels": map[string]string{"en": "Note"}}, nil, 201)
	var role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Leads"}, &role, 201)
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "secret", "type": "status", "labels": map[string]string{"en": "Secret"},
		"options": map[string]any{"choices": choices}, "view_subjects": []map[string]any{{"type": "role", "id": role.ID}}}, nil, 201)
	body := `<p>Row: <span data-macro="status" data-params='{"property":"state","block":"row-1"}'></span>` +
		` Page: <span data-macro="status" data-params='{"property":"state"}'></span>` +
		` Hidden: <span data-macro="status" data-params='{"property":"secret","text":"fallback"}'></span>` +
		` Fixed: <span data-macro="status" data-params='{"text":"ready","color":"green"}'></span></p>`
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Board", "body": htmlBody(body)}, &page, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID), map[string]any{"values": map[string]any{"state": "done", "secret": "open"}}, nil, 200)
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d/blocks/row-1", page.ID), map[string]any{"values": map[string]any{"state": "open"}}, nil, 200)

	html := func(cl *client) string {
		var v struct {
			HTML string `json:"html"`
		}
		cl.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &v, 200)
		return v.HTML
	}
	r := html(rita)
	for _, want := range []string{
		`data-ewprop-status="state" data-ewprop-block="row-1" data-ewprop-value="open"`,
		`<span class="sr-only">State: </span>Open</span>`,
		`class="ew-status ew-status--free ewprop-status"`, `data-color="#1b5e20"`, `<span class="sr-only">State: </span>Done</span>`,
		`FALLBACK`, `ew-status--green">READY</span>`,
	} {
		if !strings.Contains(r, want) {
			t.Fatalf("the reader's page lacks %q:\n%s", want, r)
		}
	}
	if strings.Contains(r, "data-ewprop-edit") || strings.Contains(r, `data-ewprop-status="secret"`) {
		t.Fatalf("the reader may switch, or sees the hidden property:\n%s", r)
	}
	if h := html(ed); strings.Count(h, `data-ewprop-edit="1"`) != 2 {
		t.Fatalf("the editor may switch both statuses:\n%s", h)
	}
	// the watchers learn about a switched status, not about other properties
	rita.must("PUT", "/api/v1/me/watches", map[string]any{"target_type": "element", "target_id": page.ID}, nil, 200)
	events := func() int {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM watch_events WHERE user_id=$1 AND entity_id=$2`, ids["rita"], page.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	ed.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID), map[string]any{"values": map[string]any{"note": "later"}}, nil, 200)
	if n := events(); n != 0 {
		t.Fatalf("a changed note told the watchers: %d", n)
	}
	ed.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d/blocks/row-1", page.ID), map[string]any{"values": map[string]any{"state": "done"}}, nil, 200)
	if n := events(); n != 1 {
		t.Fatalf("a switched status did not reach the watcher: %d", n)
	}
	if !strings.Contains(html(rita), `data-ewprop-block="row-1" data-ewprop-value="done"`) {
		t.Fatal("the page shows the switched value")
	}
}

// TestPropertiesBlockRemoved: when a version of a page is saved, the
// values of status blocks that stand in none of its languages any more are
// removed, with an entry "block_removed" in the history; a block that a
// translation still has keeps its value (plan "Umschaltbarer Status").
func TestPropertiesBlockRemoved(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Rows"}}, &c, 201)
	choices := []map[string]any{{"value": "open"}, {"value": "done"}}
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "state", "type": "status", "options": map[string]any{"choices": choices}}, nil, 201)
	row := func(block string) string {
		return `<p><span data-macro="status" data-params='{"property":"state","block":"` + block + `"}'></span></p>`
	}
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Rows", "body": htmlBody(row("row-1") + row("row-2"))}, &page, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"lang": "de", "title": "Zeilen", "body": htmlBody(row("row-2")), "base_rev": 0}, nil, 200)
	for _, b := range []string{"row-1", "row-2"} {
		admin.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d/blocks/%s", page.ID, b), map[string]any{"values": map[string]any{"state": "open"}}, nil, 200)
	}
	blocks := func() map[string]map[string]json.RawMessage {
		var b struct {
			Values map[string]map[string]json.RawMessage `json:"values"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/x/core.properties/elements/%d/blocks", page.ID), nil, &b, 200)
		return b.Values
	}
	save := func(body string) {
		var cur struct {
			Rev int `json:"rev"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", page.ID), nil, &cur, 200)
		admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"lang": "en", "title": "Rows", "body": htmlBody(body), "base_rev": cur.Rev}, nil, 200)
	}
	// row-1 leaves the English text; no translation has it: removed
	save(row("row-2"))
	if b := blocks(); b["row-1"] != nil || b["row-2"] == nil {
		t.Fatalf("after row-1 left the page: %v", b)
	}
	var reason string
	if err := e.app.DB.QueryRow(context.Background(), `SELECT reason FROM plugin_prop_history WHERE element_id=$1 AND block='row-1' ORDER BY id DESC LIMIT 1`, page.ID).Scan(&reason); err != nil || reason != "block_removed" {
		t.Fatalf("history of row-1: %q %v", reason, err)
	}
	// row-2 leaves the English text, but the German one still has it: kept
	save("<p>no rows</p>")
	if b := blocks(); b["row-2"] == nil {
		t.Fatalf("row-2 is still in the German text and lost its value: %v", b)
	}
}

// TestPropertiesBlockReports: with "blocks" a query has a row for every
// block of a page with values of its own; filters, sorting and groups
// apply to the values of each row; a block with values only of hidden
// properties stays unknown; block rows are not edited in place.
func TestPropertiesBlockReports(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Plans"}}, &c, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	choices := []map[string]any{{"value": "open"}, {"value": "done"}}
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "state", "type": "status", "options": map[string]any{"choices": choices}}, nil, 201)
	var role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Owners"}, &role, 201)
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "secret", "type": "status", "options": map[string]any{"choices": choices},
		"view_subjects": []map[string]any{{"type": "role", "id": role.ID}}}, nil, 201)
	var a, b elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Alpha", "body": htmlBody("<p>a</p>")}, &a, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Beta", "body": htmlBody("<p>b</p>")}, &b, 201)
	set := func(id int64, block string, values map[string]any) {
		path := fmt.Sprintf("/api/v1/x/core.properties/elements/%d", id)
		if block != "" {
			path += "/blocks/" + block
		}
		admin.must("PUT", path, map[string]any{"values": values}, nil, 200)
	}
	set(a.ID, "", map[string]any{"state": "done"})
	set(a.ID, "row-1", map[string]any{"state": "open"})
	set(a.ID, "row-2", map[string]any{"state": "done"})
	set(a.ID, "row-3", map[string]any{"secret": "open"}) // only a hidden property
	set(b.ID, "", map[string]any{"state": "open"})
	type row struct {
		ID      int64                      `json:"id"`
		Title   string                     `json:"title"`
		Block   string                     `json:"block"`
		CanEdit bool                       `json:"can_edit"`
		Values  map[string]json.RawMessage `json:"values"`
	}
	query := func(cl *client, q map[string]any) []row {
		q["sources"] = []map[string]any{{"kind": "category", "id": c.ID}}
		var r struct {
			Rows []row `json:"rows"`
		}
		cl.must("POST", "/api/v1/x/core.properties/query", q, &r, 200)
		return r.Rows
	}
	open := []map[string]any{{"key": "state", "op": "in", "value": []string{"open"}}}
	if rows := query(admin, map[string]any{"filters": open}); len(rows) != 1 || rows[0].Title != "Beta" {
		t.Fatalf("pages only: %+v", rows)
	}
	rows := query(admin, map[string]any{"filters": open, "blocks": true, "sort": []map[string]any{{"key": "title"}}})
	if len(rows) != 2 || rows[0].Title != "Alpha" || rows[0].Block != "row-1" || string(rows[0].Values["state"]) != `"open"` || rows[0].CanEdit || rows[1].Title != "Beta" || rows[1].Block != "" {
		t.Fatalf("pages and blocks: %+v", rows)
	}
	var g propResult
	admin.must("POST", "/api/v1/x/core.properties/query", map[string]any{"sources": []map[string]any{{"kind": "category", "id": c.ID}}, "blocks": true, "group": "state"}, &g, 200)
	counts := map[string]int{}
	for _, x := range g.Groups {
		counts[string(x.Key)] = x.Count
	}
	if counts[`"open"`] != 2 || counts[`"done"`] != 2 {
		t.Fatalf("groups over pages and blocks: %+v", g.Groups)
	}
	// a reader who may not see "secret" does not learn of row-3
	pw := "Passw0rd!Passw0rd"
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "reader", "password": pw, "roles": []int64{}}, nil, 201)
	r := e.client()
	r.login("reader", pw)
	for _, x := range query(r, map[string]any{"blocks": true}) {
		if x.Block == "row-3" {
			t.Fatalf("a block with only a hidden value is listed: %+v", x)
		}
	}
	var n int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM plugin_prop_values WHERE element_id=$1 AND block='row-3'`, a.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("row-3 is stored: %d %v", n, err)
	}
}

// TestRichTextProperty: a formatted text keeps its Markdown, is shown
// rendered and cleaned as a page (no script, a link stays a link), is
// found by its words without marks and keeps to its length.
func TestRichTextProperty(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Notes"}}, &c, 201)
	var el elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Page", "body": htmlBody("<p>p</p>")}, &el, 201)
	md := "See **the plan** and [the page](/e/1)<script>alert(1)</script>\n\n- one\n- two"
	path := fmt.Sprintf("/api/v1/x/core.properties/elements/%d", el.ID)
	admin.must("PUT", path, map[string]any{"values": map[string]any{"notes": md}, "free": map[string]any{"notes": map[string]any{"type": "richtext", "label": "Notes"}}}, nil, 200)
	var got struct {
		Items []struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
			HTML  string          `json:"html"`
		} `json:"items"`
	}
	admin.must("GET", path, nil, &got, 200)
	if len(got.Items) != 1 || string(got.Items[0].Value) != string(mustJSONText(md)) {
		t.Fatalf("value: %+v", got.Items)
	}
	h := got.Items[0].HTML
	if !strings.Contains(h, "<strong>the plan</strong>") || !strings.Contains(h, `<a href="/e/1"`) || strings.Contains(h, "<script") || !strings.Contains(h, "<li>two</li>") {
		t.Fatalf("html: %s", h)
	}
	// filters read the text without marks
	var r propResult
	admin.must("POST", "/api/v1/x/core.properties/query", map[string]any{"sources": []map[string]any{{"kind": "category", "id": c.ID}},
		"filters": []map[string]any{{"key": "notes", "op": "contains", "value": "the plan and the page"}}}, &r, 200)
	if len(r.Rows) != 1 {
		t.Fatalf("filter on the text: %+v", r)
	}
	// the expert setting bounds the length
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.properties.richtext_chars": 100}}, nil, 200)
	if code := admin.do("PUT", path, map[string]any{"values": map[string]any{"notes": strings.Repeat("x", 101)}}, nil); code != 400 {
		t.Fatalf("too long: %d", code)
	}
}

func mustJSONText(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

// TestHiddenPropertyValues: values only editors see (imported fields the
// source did not show) reach nobody else: not in the properties, not in a
// query; editors list them, show one to everybody (a free property, never
// over an existing one) or remove it.
func TestHiddenPropertyValues(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Posts"}}, &c, 201)
	var ida struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ida", "password": "Passw0rd!Passw0rd", "display_name": "Ida", "email": "ida@example.com"}, &ida, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": ida.ID, "preset": "reader"}, nil, 201)
	reader := e.client()
	reader.login("ida", "Passw0rd!Passw0rd")
	var el elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Post", "body": htmlBody("<p>p</p>")}, &el, 201)
	for _, kv := range [][2]string{{"internal_note", `"call the author first"`}, {"room", `"B 1"`}} {
		if _, err := e.app.DB.Exec(ctx, `INSERT INTO plugin_prop_hidden(element_id, key, label, type, raw, grp) VALUES ($1, $2, $2, 'text', $3, 'custom fields')`, el.ID, kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", el.ID), map[string]any{"values": map[string]any{"room": "A 2"},
		"free": map[string]any{"room": map[string]any{"type": "text", "label": "Room"}}}, nil, 200)
	base := fmt.Sprintf("/api/v1/x/core.properties/elements/%d", el.ID)
	// a reader: nothing of them, anywhere
	reader.must("GET", base+"/hidden", nil, nil, 403)
	var shown struct {
		Items []struct {
			Key string `json:"key"`
		} `json:"items"`
	}
	reader.must("GET", base, nil, &shown, 200)
	for _, i := range shown.Items {
		if i.Key == "internal_note" {
			t.Fatal("a hidden value in the properties of a reader")
		}
	}
	var r propResult
	reader.must("POST", "/api/v1/x/core.properties/query", map[string]any{"sources": []map[string]any{{"kind": "category", "id": c.ID}},
		"filters": []map[string]any{{"key": "internal_note", "op": "contains", "value": "author"}}}, &r, 200)
	if len(r.Rows) != 0 {
		t.Fatalf("a filter found a hidden value: %+v", r)
	}
	reader.must("POST", base+"/hidden/internal_note/show", nil, nil, 403)
	reader.must("DELETE", base+"/hidden/internal_note", nil, nil, 403)
	// an editor
	var list struct {
		Items []struct {
			Key  string `json:"key"`
			Text string `json:"text"`
		} `json:"items"`
	}
	admin.must("GET", base+"/hidden", nil, &list, 200)
	if len(list.Items) != 2 || list.Items[0].Key != "internal_note" || list.Items[0].Text != "call the author first" {
		t.Fatalf("hidden values: %+v", list)
	}
	// never over a property of the page
	admin.must("POST", base+"/hidden/room/show", nil, nil, 409)
	admin.must("POST", base+"/hidden/internal_note/show", nil, nil, 200)
	reader.must("GET", base, nil, &shown, 200)
	found := false
	for _, i := range shown.Items {
		found = found || i.Key == "internal_note"
	}
	if !found {
		t.Fatal("shown to everybody, but not there")
	}
	admin.must("DELETE", base+"/hidden/room", nil, nil, 204)
	admin.must("GET", base+"/hidden", nil, &list, 200)
	if len(list.Items) != 0 {
		t.Fatalf("left: %+v", list)
	}
}
