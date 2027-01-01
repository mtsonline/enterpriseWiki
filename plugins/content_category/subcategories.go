package content_category

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"slices"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

// SubcategoriesType: the subcategories of a category, as cards or a list
// (it was the plugin content.catlist; decision of the project owner,
// 29.11.2026: all elements that show a category in one plugin)
const SubcategoriesType = "content.category.subcategories"

// SubsConfig is the body of the subcategories list.
type SubsConfig struct {
	Intro        core_html.Body `json:"intro"`
	CategoryID   int64          `json:"category_id"` // 0 = top level
	Depth        int            `json:"depth"`       // levels of subcategories (1–5)
	Layout       string         `json:"layout"`      // cards | list
	Descriptions bool           `json:"descriptions"`
	Elements     bool           `json:"elements"` // list the elements of each category
	MaxElements  int            `json:"max_elements"`
	// Mine: on the first level only the categories where the reader has
	// rules of their own (as a person, a group or a role) – "my spaces"
	Mine bool `json:"mine"`
}

func decodeSubs(raw []byte) (*SubsConfig, error) {
	c := &SubsConfig{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, apperr.BadRequest("invalid settings: %v", err)
	}
	if c.CategoryID < 0 {
		c.CategoryID = 0
	}
	if c.Depth < 1 || c.Depth > 5 {
		c.Depth = 1
	}
	if c.Layout != "list" {
		c.Layout = "cards"
	}
	if c.MaxElements <= 0 || c.MaxElements > 50 {
		c.MaxElements = 5
	}
	if c.Intro.Format == "" {
		c.Intro.Format = "markdown"
	}
	d, _ := json.Marshal(c.Intro)
	clean, err := (&core_html.Type{}).Normalize(d)
	if err != nil {
		return nil, apperr.BadRequest("intro: %v", err)
	}
	_ = json.Unmarshal(clean, &c.Intro)
	return c, nil
}

// SubsType is the subcategories list: the subcategories of a category (or
// of the top level) as cards or a list, with 1–5 levels, optionally with
// their descriptions and pages – e.g. a start page or the overview of a
// section. Only the categories and pages the reader may see.
type SubsType struct{}

// TypeID implements content.ElementType.
func (SubsType) TypeID() string { return SubcategoriesType }

// ListsElements implements content.Listing (left out of lists of several sources).
func (SubsType) ListsElements() bool { return true }

// Labels implements content.ElementType.
func (SubsType) Labels() map[string]string {
	return map[string]string{"en": "Subcategories", "de": "Unterkategorien-Liste"}
}

// EmptyBody implements content.ElementType.
func (SubsType) EmptyBody() json.RawMessage {
	return json.RawMessage(`{"intro":{"format":"markdown","source":""},"category_id":0,"depth":1,"layout":"cards","descriptions":true,"elements":false,"max_elements":5}`)
}

// Normalize implements content.ElementType.
func (SubsType) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	c, err := decodeSubs(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(c)
}

// Text implements content.ElementType.
func (SubsType) Text(raw json.RawMessage) string {
	var c SubsConfig
	_ = json.Unmarshal(raw, &c)
	return c.Intro.Source
}

func pick(m map[string]string, lang string) string {
	if v := m[lang]; v != "" {
		return v
	}
	for _, v := range m {
		if v != "" {
			return v
		}
	}
	return ""
}

func href(kind string, id int64, short string) string {
	if short != "" {
		return "/" + short
	}
	return fmt.Sprintf("/%s/%d", kind, id)
}

var noSubcategories = map[string]string{"en": "No categories.", "de": "Keine Kategorien."}

// Render implements content.ElementType (permissions of the viewer apply).
func (SubsType) Render(ctx context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	c, err := decodeSubs(raw)
	if err != nil {
		return "", err
	}
	svc := rc.Service
	esc := html.EscapeString
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="ewo ewo--%s">`, c.Layout)
	if strings.TrimSpace(c.Intro.Source) != "" {
		b.WriteString(`<div class="ewo-intro">` + core_html.ToHTML(&c.Intro) + `</div>`)
	}
	nodes := 0
	var level func(parent int64, depth int) error
	level = func(parent int64, depth int) error {
		cats, err := svc.Children(ctx, parent)
		if err != nil {
			return err
		}
		if depth == 1 && c.Mine {
			cats = slices.DeleteFunc(cats, func(x content.Category) bool { return !svc.Member(ctx, x.ID) })
		}
		if len(cats) == 0 {
			if depth == 1 {
				m := noSubcategories["en"]
				if v, ok := noSubcategories[rc.Lang]; ok {
					m = v
				}
				b.WriteString(`<p class="ewo-empty">` + esc(m) + `</p>`)
			}
			return nil
		}
		cls := "ewo-list"
		if depth == 1 && c.Layout == "cards" {
			cls = "ew-cards ewo-cards"
		}
		fmt.Fprintf(&b, `<ul class="%s ewo-level-%d">`, cls, depth)
		for _, x := range cats {
			if nodes++; nodes > 500 {
				break
			}
			item := "ewo-item"
			if depth == 1 && c.Layout == "cards" {
				item = "ew-card ewo-item"
			}
			tag := "h2"
			if depth > 1 || c.Layout == "list" {
				tag = "h3"
			}
			fmt.Fprintf(&b, `<li class="%s"><%s class="ewo-title"><a href="%s">%s</a></%s>`, item, tag, esc(href("c", x.ID, x.ShortURL)), esc(pick(x.Titles, rc.Lang)), tag)
			if d := pick(x.Descriptions, rc.Lang); c.Descriptions && d != "" {
				// the description is Markdown, shown cleaned like on the category page
				b.WriteString(`<div class="ewo-desc">` + content.DescriptionHTML(d) + `</div>`)
			}
			if c.Elements {
				els, err := svc.ListElements(ctx, x.ID)
				// an overview is a listing: hidden elements are left out (also for editors)
				els = slices.DeleteFunc(els, func(e content.Element) bool { return e.Hidden })
				if err == nil && len(els) > 0 {
					b.WriteString(`<ul class="ewo-elements">`)
					for i, e := range els {
						if i >= c.MaxElements {
							fmt.Fprintf(&b, `<li class="ewo-more"><a href="%s">… (%d)</a></li>`, esc(href("c", x.ID, x.ShortURL)), len(els))
							break
						}
						fmt.Fprintf(&b, `<li><a href="%s">%s</a></li>`, esc(href("e", e.ID, e.ShortURL)), esc(pick(e.Titles, rc.Lang)))
					}
					b.WriteString(`</ul>`)
				}
			}
			if depth < c.Depth && x.HasChildren {
				if err := level(x.ID, depth+1); err != nil {
					return err
				}
			}
			b.WriteString(`</li>`)
		}
		b.WriteString(`</ul>`)
		return nil
	}
	if err := level(c.CategoryID, 1); err != nil {
		return "", err
	}
	b.WriteString(`</div>`)
	return b.String(), nil
}
