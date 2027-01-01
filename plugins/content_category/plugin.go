// Package content_category provides the element types that show a
// category (decision of the project owner, 29.11.2026: a category shows
// its default element, there is no page of a category of its own): the
// category overview – description and tags, the pages in one of the
// displays of the core, the subcategories –, the list of its pages and the
// list of its subcategories (subcategories.go), and a page from another
// category, which always shows the original (reference.go). The
// display belongs to the element; the pages and subcategories are those
// the reader may see.
package content_category

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"slices"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

// The element types of the plugin.
const (
	// OverviewType: description, pages and subcategories of a category
	OverviewType = "content.category.overview"
	// PagesType: the pages of a category only
	PagesType = "content.category.pages"
)

// Plugin is the plugin.
type Plugin struct{ host *coreplugin.Host }

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Config is the body of both types.
type Config struct {
	// CategoryID: the category shown; 0 the category of the page itself
	CategoryID int64 `json:"category_id"`
	// Display: how the pages are shown (the displays of the core, checked
	// by content.CleanDisplay)
	Display content.CategoryDisplay `json:"display"`
	// InheritDisplay: the display set in the category (with its
	// inheritance) instead of Display; the default of a new element
	// (decision of the project owner, 30.11.2026). Elements without the
	// field keep their own display.
	InheritDisplay bool `json:"inherit_display,omitempty"`
	// Description and Subcategories (overview only): the description and
	// tags of the category above the pages, its subcategories below them
	Description   bool `json:"description,omitempty"`
	Subcategories bool `json:"subcategories,omitempty"`
}

func decode(raw []byte, typ string) (*Config, error) {
	c := &Config{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, apperr.BadRequest("invalid settings: %v", err)
	}
	if c.CategoryID < 0 {
		return nil, apperr.BadRequest("category_id: a category (0: the category of the page)")
	}
	d, err := content.CleanDisplay(c.Display)
	if err != nil {
		return nil, err
	}
	c.Display = d
	if typ == PagesType {
		c.Description, c.Subcategories = false, false
	}
	return c, nil
}

// Type is one of the two element types.
type Type struct{ id string }

// TypeID implements content.ElementType.
func (t Type) TypeID() string { return t.id }

// ListsElements implements content.Listing (left out of lists of several sources).
func (Type) ListsElements() bool { return true }

// Labels implements content.ElementType.
func (t Type) Labels() map[string]string {
	if t.id == PagesType {
		return map[string]string{"en": "Pages of a category", "de": "Kategorie-Seiten-Liste"}
	}
	return map[string]string{"en": "Category overview", "de": "Kategorieübersicht"}
}

// EmptyBody implements content.ElementType: the category of the page, as
// a list with excerpts (the former default of a category page).
func (t Type) EmptyBody() json.RawMessage {
	c := Config{Display: content.DefaultDisplay(), InheritDisplay: true, Description: t.id == OverviewType, Subcategories: t.id == OverviewType}
	b, _ := json.Marshal(c)
	return b
}

// Normalize implements content.ElementType.
func (t Type) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	c, err := decode(raw, t.id)
	if err != nil {
		return nil, err
	}
	return json.Marshal(c)
}

// Text implements content.ElementType: nothing of its own to find (the
// pages it lists are found themselves).
func (Type) Text(json.RawMessage) string { return "" }

// Render implements content.ElementType: the place of the widget, which
// loads the overview with the permissions of the reader.
func (t Type) Render(_ context.Context, rc content.RenderContext, _ json.RawMessage) (string, error) {
	kind := "overview"
	if t.id == PagesType {
		kind = "pages"
	}
	return fmt.Sprintf(`<div class="ewcat ewcat--%s" data-ew-widget="category-%s" data-element="%d"></div>`, kind, kind, rc.ElementID), nil
}

// Shown is what the widget gets: the category, the page of the overview
// and (overview) the subcategories the reader may see.
type Shown struct {
	Type          string             `json:"type"`
	Config        *Config            `json:"config"`
	Category      *content.Category  `json:"category"`
	Overview      *content.Overview  `json:"overview"`
	Subcategories []content.Category `json:"subcategories"`
}

// Setup registers the element types and the API.
func (p *Plugin) Setup(hs *coreplugin.Host) error {
	p.host = hs
	hs.RegisterElementType(Type{OverviewType})
	hs.RegisterElementType(Type{PagesType})
	hs.RegisterElementType(RefType{})
	hs.RegisterElementType(SubsType{})
	// GET /elements/{id}/overview?page=&lang= → the category of the element
	// (its own or the one chosen), one page of its pages in the display of
	// the element and, for an overview, its subcategories; only what the
	// reader may see (the element, the category, each page)
	// action: content.category.overview
	hs.Handle("GET", "/elements/{id}/overview", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		lang := clip(r.URL.Query().Get("lang"), 20)
		typ, body, shown, cat, err := hs.Content.ElementBody(ctx, id, lang)
		if err != nil {
			return nil, err
		}
		if !slices.Contains([]string{OverviewType, PagesType}, typ) {
			return nil, apperr.NotFound("element showing a category")
		}
		c, err := decode(body, typ)
		if err != nil {
			return nil, err
		}
		if lang == "" {
			lang = shown
		}
		// on the start page of its category (start=1) the overview leaves out
		// what the start page shows in full already (as the automatic
		// overview did before 30.11.2026)
		exclude := []int64{id}
		if r.URL.Query().Get("start") == "1" {
			sp, err := hs.Content.StartPage(ctx, cat)
			if err != nil {
				return nil, err
			}
			exclude = append(exclude, sp.Elements...)
		}
		if c.CategoryID != 0 {
			cat = c.CategoryID
		}
		category, err := hs.Content.GetCategory(ctx, cat)
		if err != nil {
			return nil, err
		}
		d := c.Display
		if c.InheritDisplay {
			st, err := hs.Content.GetCategorySettings(ctx, cat)
			if err != nil {
				return nil, err
			}
			d = *st.Effective.Display
		}
		ov, err := hs.Content.CategoryOverviewWith(ctx, cat, lang, h.QueryInt(r, "page", 1), d, exclude)
		if err != nil {
			return nil, err
		}
		// the descriptions (Markdown) as shown, like on the category page
		out := Shown{Type: typ, Config: c, Category: category.WithDescriptionsHTML(), Overview: ov, Subcategories: []content.Category{}}
		if c.Subcategories {
			subs, err := hs.Content.Children(ctx, cat)
			if err != nil {
				return nil, err
			}
			for i := range subs {
				subs[i].WithDescriptionsHTML()
			}
			if subs != nil {
				out.Subcategories = subs
			}
		}
		return out, nil
	})
	return nil
}

// clip cuts a query value to at most n bytes (a language code).
func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
