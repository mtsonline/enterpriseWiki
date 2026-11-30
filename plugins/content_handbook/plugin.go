// Package content_handbook provides the element type Handbook (decision of
// the project owner, 30.11.2026): a handbook lies in one category and
// shows pages of sources – categories, with or without their
// subcategories, and single pages – as chapters. It always shows the
// originals, with the permissions of the reader, and the reader stays in
// the handbook: a chapter is read at the address of the handbook
// (/e/<handbook>?chapter=<page>), with the navigation and the way to the
// previous and next chapter as its parts. Editing, comments and the other
// actions of a chapter belong to the original; the search finds the
// originals.
package content_handbook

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
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

// TypeID is the element type of a handbook.
const TypeID = "content.handbook"

// ChaptersLimit is the expert setting for the chapters of one handbook.
const ChaptersLimit = "content.handbook.chapters"

// maxSources: the sources of one handbook.
const maxSources = 20

// Plugin is the plugin.
type Plugin struct{ host *coreplugin.Host }

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.Plugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Source is one source of chapters: a category (0: the category of the
// handbook), with its subcategories or not, or a single page.
type Source struct {
	Kind          string `json:"kind"` // category | page
	ID            int64  `json:"id"`
	Subcategories bool   `json:"subcategories,omitempty"`
}

// Config is the body of a handbook.
type Config struct {
	// Intro: the text of the title page
	Intro core_html.Body `json:"intro"`
	// Sources: where the chapters come from, in this order
	Sources []Source `json:"sources"`
	// Cover: the handbook starts with its title page (intro and the list of
	// chapters); without it, it opens the first chapter
	Cover bool `json:"cover,omitempty"`
}

func decode(raw json.RawMessage) (*Config, error) {
	c := &Config{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, apperr.BadRequest("invalid settings: %v", err)
	}
	if len(c.Sources) == 0 {
		return nil, apperr.BadRequest("a handbook needs at least one source")
	}
	if len(c.Sources) > maxSources {
		return nil, apperr.BadRequest("at most %d sources", maxSources)
	}
	for i, s := range c.Sources {
		switch {
		case s.Kind == "category" && s.ID >= 0:
		case s.Kind == "page" && s.ID > 0:
			c.Sources[i].Subcategories = false
		default:
			return nil, apperr.BadRequest("source %d: a category (0: the category of the handbook) or a page", i+1)
		}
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

// Type is the element type Handbook.
type Type struct{}

// TypeID implements content.ElementType.
func (Type) TypeID() string { return TypeID }

// ListsElements implements content.Listing (left out of lists of several sources).
func (Type) ListsElements() bool { return true }

// Labels implements content.ElementType.
func (Type) Labels() map[string]string { return map[string]string{"en": "Handbook", "de": "Handbuch"} }

// EmptyBody implements content.ElementType: the pages of its own category
// and its subcategories, without a title page.
func (Type) EmptyBody() json.RawMessage {
	return json.RawMessage(`{"intro":{"format":"markdown","source":""},"sources":[{"kind":"category","id":0,"subcategories":true}]}`)
}

// Normalize implements content.ElementType.
func (Type) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	c, err := decode(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(c)
}

// Prepare implements content.Preparer: every source must be one the person
// saving may view (a category, or a page that is no block, reference or
// handbook), checked with their permissions.
func (Type) Prepare(ctx context.Context, svc *content.Service, _ int64, _, _ string, body json.RawMessage) (json.RawMessage, error) {
	c, err := decode(body)
	if err != nil {
		return nil, err
	}
	for i, s := range c.Sources {
		if s.Kind == "category" {
			if s.ID > 0 {
				if _, err := svc.GetCategory(ctx, s.ID); err != nil {
					return nil, apperr.BadRequest("source %d: the category was not found", i+1)
				}
			}
			continue
		}
		v, err := svc.GetElement(ctx, s.ID, "", false)
		if err != nil || !chapterType(svc, v.Type) {
			return nil, apperr.BadRequest("source %d: the page was not found", i+1)
		}
	}
	return json.Marshal(c)
}

// chapterType: pages of these types are chapters – not blocks, references
// or handbooks (nothing shows itself or another reference).
func chapterType(svc *content.Service, typ string) bool {
	if typ == TypeID || svc.Unlisted(typ) {
		return false
	}
	_, ref := svc.Type(typ).(content.Reference)
	return !ref
}

// Text implements content.ElementType: the intro (the chapters are found
// themselves, as their originals).
func (Type) Text(raw json.RawMessage) string {
	var c Config
	_ = json.Unmarshal(raw, &c)
	return c.Intro.Source
}

// Render implements content.ElementType: the title page – the intro and
// the place of the list of chapters, which the widget loads with the
// permissions of the reader.
func (Type) Render(_ context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	c, err := decode(raw)
	if err != nil {
		return "", err
	}
	intro := ""
	if c.Intro.Source != "" {
		intro = `<div class="ewhb-intro">` + core_html.ToHTML(&c.Intro) + `</div>`
	}
	return fmt.Sprintf(`%s<div class="ewhb" data-ew-widget="handbook" data-element="%d"></div>`, intro, rc.ElementID), nil
}

// Chapter is one entry of the table of contents: a page, or (Section) the
// heading of a subcategory; Level is the depth below its source.
type Chapter struct {
	ID      int64  `json:"id,omitempty"`
	Title   string `json:"title"`
	Level   int    `json:"level"`
	Section bool   `json:"section,omitempty"`
}

// Contents is the table of contents of a handbook for one reader.
type Contents struct {
	ID       int64     `json:"id"`
	Title    string    `json:"title"`
	Cover    bool      `json:"cover"`
	Chapters []Chapter `json:"chapters"`
	// More: there are more chapters than the expert setting allows
	More bool `json:"more,omitempty"`
}

// contents builds the table of contents of handbook id with the permissions
// of the caller: the pages of each source in its order (a category: its
// pages, then each subcategory with its heading and pages), each page
// once, at most the expert setting, hidden pages and categories left out.
func (p *Plugin) contents(ctx context.Context, id int64, lang string) (*Contents, error) {
	svc := p.host.Content
	typ, body, shown, home, err := svc.ElementBody(ctx, id, lang)
	if err != nil {
		return nil, err
	}
	if typ != TypeID {
		return nil, apperr.NotFound("handbook")
	}
	if lang == "" {
		lang = shown
	}
	c, err := decode(body)
	if err != nil {
		return nil, err
	}
	v, err := svc.GetElement(ctx, id, lang, false)
	if err != nil {
		return nil, err
	}
	max := int(limits.Value(p.host.Config.Get(), ChaptersLimit))
	out := &Contents{ID: id, Title: v.Title, Cover: c.Cover, Chapters: []Chapter{}}
	seen := map[int64]bool{id: true}
	pages := 0
	// steps: categories visited and pages looked at, bounded like the chapters
	steps := 0
	full := func() bool {
		if pages >= max || steps >= 4*max {
			out.More = true
			return true
		}
		return false
	}
	add := func(e content.Element, level int) {
		if seen[e.ID] || e.Hidden || !chapterType(svc, e.Type) {
			return
		}
		seen[e.ID] = true
		out.Chapters = append(out.Chapters, Chapter{ID: e.ID, Title: title(e.Titles, lang, e.OriginalLang), Level: level})
		pages++
	}
	var walk func(cat int64, level int, subs bool)
	walk = func(cat int64, level int, subs bool) {
		steps++
		els, err := svc.ListElements(ctx, cat)
		if err != nil {
			return // a category the reader may not view: left out
		}
		for _, e := range els {
			if full() {
				return
			}
			steps++
			add(e, level)
		}
		if !subs {
			return
		}
		children, err := svc.Children(ctx, cat)
		if err != nil {
			return
		}
		for _, ch := range children {
			if full() {
				return
			}
			// its heading; removed below when no page of it may be read
			out.Chapters = append(out.Chapters, Chapter{Title: title(ch.Titles, lang, ch.OriginalLang), Level: level + 1, Section: true})
			walk(ch.ID, level+1, true)
		}
	}
	for _, s := range c.Sources {
		if full() {
			break
		}
		if s.Kind == "page" {
			steps++
			if pv, err := svc.GetElement(ctx, s.ID, lang, false); err == nil && !pv.Hidden {
				add(pv.Element, 0)
			}
			continue
		}
		cat := s.ID
		if cat == 0 {
			cat = home
		}
		walk(cat, 0, s.Subcategories)
	}
	out.Chapters = withPages(out.Chapters)
	return out, nil
}

// withPages leaves out the headings without a page below them (also those
// of categories the reader may not view: their names are not shown).
func withPages(in []Chapter) []Chapter {
	out := make([]Chapter, 0, len(in))
	for i, ch := range in {
		if ch.Section && !pageBelow(in[i+1:], ch.Level) {
			continue
		}
		out = append(out, ch)
	}
	return out
}

// pageBelow: a page follows at the level of a heading or deeper, before the
// next heading at that level or above.
func pageBelow(rest []Chapter, level int) bool {
	for _, n := range rest {
		if n.Level < level || (n.Section && n.Level <= level) {
			return false
		}
		if !n.Section {
			return true
		}
	}
	return false
}

func title(m map[string]string, lang, orig string) string {
	if v := m[lang]; v != "" {
		return v
	}
	return m[orig]
}

// Setup registers the element type and the API.
func (p *Plugin) Setup(hs *coreplugin.Host) error {
	p.host = hs
	hs.RegisterElementType(Type{})
	// GET /elements/{id}/chapters?lang= → the table of contents of a
	// handbook: the chapters the reader may view, in order
	// action: content.handbook.chapters
	hs.Handle("GET", "/elements/{id}/chapters", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return p.contents(r.Context(), id, clip(r.URL.Query().Get("lang"), 20))
	})
	// GET /elements/{id}/chapters/{chapter}?lang= → one chapter of a
	// handbook (the page, as GET /elements/{id}), only if it is one of its
	// chapters for the reader
	// action: content.handbook.chapter
	hs.Handle("GET", "/elements/{id}/chapters/{chapter}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ch, err := h.PathID(r, "chapter")
		if err != nil {
			return nil, err
		}
		lang := clip(r.URL.Query().Get("lang"), 20)
		c, err := p.contents(r.Context(), id, lang)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(c.Chapters, func(x Chapter) bool { return !x.Section && x.ID == ch }) {
			return nil, apperr.NotFound("chapter")
		}
		return hs.Content.GetElement(r.Context(), ch, lang, false)
	})
	return nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
