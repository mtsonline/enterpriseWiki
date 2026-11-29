package coreplugin

import "testing"

func TestManifestValidate(t *testing.T) {
	ok := Manifest{ID: "acme.kanban", Name: "Kanban", Version: "1.0.0", Kinds: []string{"element", "macro"}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	tpl := Manifest{ID: "acme.theme", Name: "T", Version: "1", Kinds: []string{"template"}, ColorScheme: "system"}
	if err := tpl.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Manifest{
		{ID: "acme.kanban", Name: "K", Version: "1"},                                                   // no kinds
		{ID: "acme.kanban", Name: "K", Version: "1", Kinds: []string{"generic"}},                       // unknown kind
		{ID: "kanban", Name: "K", Version: "1", Kinds: []string{"element"}},                            // no vendor
		{ID: "Acme.Kanban", Name: "K", Version: "1", Kinds: []string{"element"}},                       // upper case
		{ID: "acme.kanban", Version: "1", Kinds: []string{"element"}},                                  // no name
		{ID: "acme.k/../x", Name: "K", Version: "1", Kinds: []string{"element"}},                       // path
		{ID: "acme.theme", Name: "T", Version: "1", Kinds: []string{"template"}, ColorScheme: "night"}, // unknown scheme
		{ID: "acme.kanban", Name: "K", Version: "1", Kinds: []string{"element"}, ColorScheme: "dark"},  // not a template
	} {
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// The positions a template brings: names only, once, for templates only,
// and always those of the pages that keep content, management and saving
// reachable (a template that extends another has that one's).
func TestManifestTemplatePositions(t *testing.T) {
	all := append([]string{"header-tools", "footer"}, RequiredPagePositions...)
	ok := Manifest{ID: "acme.theme", Name: "T", Version: "1", Kinds: []string{"template"}, TemplatePositions: all}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	ext := Manifest{ID: "acme.theme2", Name: "T", Version: "1", Kinds: []string{"template"}, Extends: []string{"acme.theme"}, TemplatePositions: []string{"hero"}}
	if err := ext.Validate(); err != nil {
		t.Fatalf("a template that extends another: %v", err)
	}
	for _, bad := range [][]string{
		{"header-tools", "footer"},           // without the positions every template brings
		append([]string{"Footer"}, all...),   // not a position name
		append([]string{"footer"}, all...),   // twice
		append([]string{"<script>"}, all...), // not a position name
		append([]string{"a/../b"}, all...),   // not a position name
	} {
		m := Manifest{ID: "acme.theme", Name: "T", Version: "1", Kinds: []string{"template"}, TemplatePositions: bad}
		if m.Validate() == nil {
			t.Errorf("accepted the positions %v", bad)
		}
	}
	notTpl := Manifest{ID: "acme.kanban", Name: "K", Version: "1", Kinds: []string{"element"}, TemplatePositions: all}
	if notTpl.Validate() == nil {
		t.Error("positions of a plugin that is no template")
	}
}
