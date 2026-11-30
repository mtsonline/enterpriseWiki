package content

import (
	"strings"
	"testing"
)

// TestCheckTemplateWishes: a block or an instance, an instance with an id
// and plain names, each wish once, only positions of the template, at most
// MaxTemplateWishes.
func TestCheckTemplateWishes(t *testing.T) {
	pos := []string{"header-tools", "footer-1"}
	menu := TemplateWish{ID: "links", Instance: "core.menu", Names: map[string]string{"en": "Links"}, Position: "footer-1"}
	ok := []TemplateWish{{Block: "core.search", Position: "header-tools"}, menu}
	if err := CheckTemplateWishes("theme.x", pos, ok); err != nil {
		t.Fatalf("valid wishes refused: %v", err)
	}
	// a template that extends another: its positions are checked when placed
	if err := CheckTemplateWishes("theme.x", nil, []TemplateWish{{Block: "core.search", Position: "cms-nav"}}); err != nil {
		t.Fatalf("extended positions: %v", err)
	}
	named := menu
	named.Names = map[string]string{"en": "<b>Links</b>"}
	noID := menu
	noID.ID = ""
	noNames := menu
	noNames.Names = nil
	many := make([]TemplateWish, MaxTemplateWishes+1)
	for i := range many {
		many[i] = TemplateWish{Block: "core.b" + strings.Repeat("x", i), Position: "footer-1"}
	}
	for name, ws := range map[string][]TemplateWish{
		"both":               {{Block: "core.search", Instance: "core.menu", ID: "a", Names: map[string]string{"en": "A"}, Position: "footer-1"}},
		"neither":            {{Position: "footer-1"}},
		"an instance block":  {{Block: "core.menu/12", Position: "footer-1"}},
		"a block with names": {{Block: "core.search", Names: map[string]string{"en": "S"}, Position: "footer-1"}},
		"no id":              {noID},
		"no names":           {noNames},
		"markup in a name":   {named},
		"other position":     {{Block: "core.search", Position: "sidebar"}},
		"twice":              {{Block: "core.search", Position: "footer-1"}, {Block: "core.search", Position: "header-tools"}},
		"too many":           many,
	} {
		if err := CheckTemplateWishes("theme.x", pos, ws); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
