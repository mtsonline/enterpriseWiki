package server_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestChangeElementType covers the change of the type of an element
// (decision of the project owner, 11.12.2026): only to a type that declares
// itself compatible (page and shared notes), with a new revision per
// language checked by the new type, in the audit log; types with their own
// guarantees (blocks, links, instances such as a blog post) keep their
// type, and only someone who may edit the element changes it.
func TestChangeElementType(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Meetings"}}, &c, 201)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Round of the team",
		"body": map[string]any{"format": "markdown", "source": "Agenda about walruses"}}, &page, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"lang": "de", "title": "Teamrunde",
		"body": map[string]any{"format": "markdown", "source": "Tagesordnung zu Walrossen"}, "base_rev": 0}, nil, 200)

	type choice struct {
		ID string `json:"id"`
	}
	var choices []choice
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d/types", page.ID), nil, &choices, 200)
	if len(choices) != 1 || choices[0].ID != "content.notes" {
		t.Fatalf("choices of a page: %+v", choices)
	}
	var v struct {
		Type string `json:"type"`
		HTML string `json:"html"`
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/type", page.ID), map[string]any{"type": "content.notes"}, &v, 200)
	if v.Type != "content.notes" || !strings.Contains(v.HTML, `data-ew-widget="notes"`) || !strings.Contains(v.HTML, "walruses") {
		t.Fatalf("after the change: %+v", v)
	}
	// a new revision in every language, the old ones stay
	for lang, want := range map[string]string{"en": "walruses", "de": "Walrossen"} {
		var revs []struct {
			Rev     int    `json:"rev"`
			Comment string `json:"comment"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/elements/%d/revisions?lang=%s", page.ID, lang), nil, &revs, 200)
		if len(revs) != 2 || !strings.Contains(revs[0].Comment+revs[1].Comment, "content.notes") {
			t.Fatalf("revisions in %s: %+v", lang, revs)
		}
		var lv struct {
			HTML string `json:"html"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=%s", page.ID, lang), nil, &lv, 200)
		if !strings.Contains(lv.HTML, want) {
			t.Fatalf("content in %s: %s", lang, lv.HTML)
		}
	}
	// in the audit log, and back again
	var audit struct {
		Entries []struct {
			Action string `json:"action"`
		} `json:"entries"`
	}
	admin.must("GET", "/api/v1/admin/audit/search?q=element.type", nil, &audit, 200)
	found := false
	for _, x := range audit.Entries {
		found = found || x.Action == "element.type"
	}
	if !found {
		t.Fatalf("not in the audit log: %+v", audit.Entries)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/type", page.ID), map[string]any{"type": "core.html"}, &v, 200)
	if v.Type != "core.html" {
		t.Fatalf("back: %+v", v)
	}

	// not compatible, not the same, unknown
	for _, to := range []string{"content.faq", "core.html", "core.block", "content.link", "nope"} {
		if code := admin.do("PUT", fmt.Sprintf("/api/v1/elements/%d/type", page.ID), map[string]any{"type": to}, nil); code != 400 {
			t.Errorf("change to %s: %d", to, code)
		}
	}
	// a block keeps its type
	var block elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.block", "title": "Contact", "body": htmlBody("<p>x</p>")}, &block, 201)
	if code := admin.do("PUT", fmt.Sprintf("/api/v1/elements/%d/type", block.ID), map[string]any{"type": "content.notes"}, nil); code != 400 {
		t.Fatalf("a block changed its type: %d", code)
	}
	// only someone who may edit
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rea", "password": "Rea-Passw0rd!xy"}, &u, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1}, nil, 201)
	rea := e.client()
	rea.login("rea", "Rea-Passw0rd!xy")
	if code := rea.do("PUT", fmt.Sprintf("/api/v1/elements/%d/type", page.ID), map[string]any{"type": "content.notes"}, nil); code != 403 {
		t.Fatalf("a reader changed the type: %d", code)
	}
	if code := rea.do("GET", fmt.Sprintf("/api/v1/elements/%d/types", page.ID), nil, nil); code != 403 {
		t.Fatalf("a reader listed the types: %d", code)
	}
}
