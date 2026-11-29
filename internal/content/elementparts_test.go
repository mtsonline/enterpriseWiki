package content

import (
	"strings"
	"testing"
)

// The parts a plugin names are its own blocks, each once, with a default
// position of an element page and an element type of the plugin.
func TestCheckElementParts(t *testing.T) {
	cases := []struct {
		name  string
		parts []ElementPart
		want  string
	}{
		{"ok", []ElementPart{{ID: "content.faq.search", Position: "element-header", Type: "content.faq"}, {ID: "content.faq", Position: "element-footer"}, {ID: "content.faq.hidden"}}, ""},
		{"block of another plugin", []ElementPart{{ID: "core.share", Position: "element-toolbar"}}, "no block of the plugin"},
		{"an instance", []ElementPart{{ID: "content.faq/1", Position: "element-toolbar"}}, "no block of the plugin"},
		{"twice", []ElementPart{{ID: "content.faq.a"}, {ID: "content.faq.a"}}, "named twice"},
		{"position of the frame", []ElementPart{{ID: "content.faq.a", Position: "sidebar"}}, "no position of an element page"},
		{"type of another plugin", []ElementPart{{ID: "content.faq.a", Type: "content.blog"}}, "not one of the plugin"},
	}
	for _, c := range cases {
		err := CheckElementParts("content.faq", c.parts)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: want %q, got %v", c.name, c.want, err)
		}
	}
	if err := CheckElementParts("core", CoreElementParts); err != nil {
		t.Errorf("the parts of the core: %v", err)
	}
}
