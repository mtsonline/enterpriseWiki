package server

import (
	"fmt"
	"net/http"
)

// demoPages remembers what the demo creates, for the start pages of its
// categories: the categories in the order they were created, their parent,
// the first listed element of each (until 30.11.2026 it became the default
// page of its category by itself) and the start pages set on purpose.
type demoPages struct {
	order    []int64
	parent   map[int64]int64
	hidden   map[int64]bool
	first    map[int64]int64
	listed   map[int64]int
	started  map[int64][]int64
	handbook map[int64]bool
}

func (p *demoPages) init() {
	if p.parent == nil {
		p.parent, p.hidden, p.first, p.listed, p.started, p.handbook =
			map[int64]int64{}, map[int64]bool{}, map[int64]int64{}, map[int64]int{}, map[int64][]int64{}, map[int64]bool{}
	}
}

func (p *demoPages) category(id, parent int64, hidden bool) {
	p.init()
	p.order = append(p.order, id)
	p.parent[id], p.hidden[id] = parent, hidden
}

func (p *demoPages) element(cat, id int64) {
	p.init()
	if p.first[cat] == 0 {
		p.first[cat] = id
	}
	p.listed[cat]++
}

// inHandbook: the category or one above it shows its pages as a handbook
// (the navigation in the side column shows them, no overview below).
func (p *demoPages) inHandbook(cat int64) bool {
	for c := cat; c != 0; c = p.parent[c] {
		if p.handbook[c] {
			return true
		}
	}
	return false
}

// startPage notes an element for the start page of its category; at the
// end (demoStartPages, when the templates of the categories are set: the
// placements belong to one template) it is shown there with the box "Show
// on the category start page".
func (d *demoRun) startPage(cat, el int64) {
	if cat == 0 || el == 0 || d.err != nil {
		return
	}
	d.pages.init()
	d.pages.started[cat] = append(d.pages.started[cat], el)
}

// showOnStartPage ticks the box "Show on the category start page" (the
// element is placed in the content, after the others there).
func (d *demoRun) showOnStartPage(cat, el int64) {
	d.call(http.MethodPut, fmt.Sprintf("/api/v1/categories/%d/start-page/%d", cat, el), map[string]any{"shown": true}, nil)
}

// demoStartPages gives every category of the demo the start page it had
// before the default elements became placements (decision of the project
// owner, 30.11.2026): its default page (the one chosen, else its first
// page) and below it an overview of its pages and subcategories (the
// automatic overview of the core is gone). The overview is hidden from
// listings and has the name of the category, so a category without pages
// keeps its name as title. Hidden categories (media) and handbooks (their
// navigation shows the pages) get no overview.
func demoStartPages(d *demoRun) {
	p := &d.pages
	p.init()
	children := map[int64]int{}
	for _, c := range p.order {
		children[p.parent[c]]++
	}
	for _, c := range p.order {
		if d.err != nil {
			return
		}
		if p.hidden[c] {
			continue
		}
		started := p.started[c]
		if len(started) == 0 && p.first[c] != 0 {
			started = []int64{p.first[c]}
		}
		for _, el := range started {
			d.showOnStartPage(c, el)
		}
		if p.inHandbook(c) || (p.listed[c] <= len(started) && children[c] == 0) {
			continue
		}
		d.optional("overview", func() {
			var cat struct {
				Category struct {
					Titles map[string]string `json:"titles"`
				} `json:"category"`
			}
			d.call(http.MethodGet, fmt.Sprintf("/api/v1/categories/%d", c), nil, &cat)
			ov := d.element(c, "content.category.overview", cat.Category.Titles, d.same(map[string]any{
				"category_id": 0, "display": map[string]any{"view": "list"}, "inherit_display": true, "description": false, "subcategories": true,
			}), nil)
			if ov != 0 {
				// not listed among the pages (it lists them)
				d.call(http.MethodPatch, fmt.Sprintf("/api/v1/elements/%d", ov), map[string]any{"hidden": true}, nil)
				d.showOnStartPage(c, ov)
			}
		})
	}
}
