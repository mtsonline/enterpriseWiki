package content

import (
	"fmt"
	"slices"
	"strings"
)

// ElementPart is a part of an element page that can be placed (a block of
// the kind "element"): the title, the tools, the controls of a blog or a
// FAQ, the comments … Plugins name the parts of their elements in their
// manifest (element_parts), the core names its own here (decision of the
// project owner, 29.11.2026: element types bring their parts), so the
// server knows them and checks where they go.
type ElementPart struct {
	// ID of the block (the plugin id and a name: content.faq.search)
	ID string `json:"id"`
	// Position: where it stands by default (one of ElementPositions); ""
	// for a part shown only where it is placed
	Position string `json:"position"`
	// Type: only on the pages of this element type ("": on every page)
	Type string `json:"type,omitempty"`
}

// ElementPositions are the positions of an element page (read and edited in
// one layout; the same list as ELEMENT_POSITIONS in the interface and
// page_positions of core.template).
var ElementPositions = []string{"element-header", "element-toolbar", "element-info", "element-format", "element-content",
	"element-properties", "element-aside", "element-fields", "element-footer", "element-controls"}

// CoreElementParts are the parts of element pages the core brings: the
// path, title and picture of the page, its management, watching, the
// rights and texts of an instance, content,
// notes, information and page navigation, and the parts of the editing
// (web/src/views/content.ts, web/src/views/category.ts).
var CoreElementParts = []ElementPart{
	{ID: "core.element.path", Position: "element-header"},
	{ID: "core.element.title", Position: "element-header"},
	{ID: "core.element.image"},
	{ID: "core.element.titlebar"},
	{ID: "core.element.manage", Position: "element-toolbar"},
	{ID: "core.element.watch", Position: "element-toolbar"},
	{ID: "core.instance-rights", Position: "element-toolbar"},
	{ID: "core.instance-labels", Position: "element-toolbar"},
	{ID: "core.element.body", Position: "element-content"},
	{ID: "core.element.notices", Position: "element-info"},
	{ID: "core.element.info", Position: "element-footer"},
	// the page of a category is built like an element page (decision of
	// the project owner, 30.11.2026): its parts, shown only there
	// (web/src/views/category.ts)
	{ID: "core.category.path", Position: "element-header"},
	{ID: "core.category.title", Position: "element-header"},
	{ID: "core.category.titlebar"},
	{ID: "core.category.manage", Position: "element-toolbar"},
	{ID: "core.category.watch", Position: "element-toolbar"},
	{ID: "core.category.feed", Position: "element-toolbar"},
	{ID: "core.category.info", Position: "element-content"},
	// its default elements (core.category.element/<id>) and its page actions
	// (core.category.action/<id>)
	{ID: "core.category.element", Position: "element-content"},
	{ID: "core.category.action", Position: "element-toolbar"},
	// views of SDK plugins beside the content (core.element.plugin/<key>:
	// element.panel on pages, space.sidebar on the pages and category
	// pages of a space; web/src/views/pluginPages.ts)
	{ID: "core.element.plugin", Position: "element-aside"},
	// entries of SDK plugins in the menu of a page (element.action)
	{ID: "core.element.plugin-actions", Position: "element-toolbar"},
	// exporting the page or category in a format of an SDK plugin
	{ID: "core.element.export", Position: "element-toolbar"},
	// in the edit mode its pages and subcategories (no automatic overview:
	// decision of the project owner, 30.11.2026)
	{ID: "core.category.contents", Position: "element-content"},
	{ID: "core.editor.title", Position: "element-header"},
	{ID: "core.editor.format", Position: "element-format"},
	{ID: "core.editor.tags", Position: "element-fields"},
	{ID: "core.editor.fields", Position: "element-fields"},
	{ID: "core.editor.original", Position: "element-fields"},
	{ID: "core.editor.comment", Position: "element-fields"},
	{ID: "core.editor.placement", Position: "element-fields"},
	{ID: "core.editor.rights", Position: "element-fields"},
	{ID: "core.editor.actions", Position: "element-controls"},
}

// MaxElementParts bounds the parts one plugin names.
const MaxElementParts = 50

// CheckElementParts checks the parts a plugin names: ids of the plugin,
// each once, default positions of an element page, element types of the
// plugin.
func CheckElementParts(plugin string, parts []ElementPart) error {
	if len(parts) > MaxElementParts {
		return fmt.Errorf("at most %d element_parts", MaxElementParts)
	}
	seen := map[string]bool{}
	for _, p := range parts {
		switch {
		case !blockRe.MatchString(p.ID) || strings.Contains(p.ID, "/") || (p.ID != plugin && !strings.HasPrefix(p.ID, plugin+".")):
			return fmt.Errorf("element_parts: %q is no block of the plugin (%s or %s.name)", p.ID, plugin, plugin)
		case seen[p.ID]:
			return fmt.Errorf("element_parts: %q is named twice", p.ID)
		case p.Position != "" && !slices.Contains(ElementPositions, p.Position):
			return fmt.Errorf("element_parts: %q: the position %q is no position of an element page", p.ID, p.Position)
		case p.Type != "" && p.Type != plugin && !strings.HasPrefix(p.Type, plugin+"."):
			return fmt.Errorf("element_parts: %q: the element type %q is not one of the plugin", p.ID, p.Type)
		}
		seen[p.ID] = true
	}
	return nil
}
