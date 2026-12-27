// Package core_macros provides the standard macros (table of contents, child pages, panels, …).
package core_macros

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"

	_ "embed"
)

//go:embed plugin.json
var manifest []byte

// Plugin is the standard macro plugin.
type Plugin struct{}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Setup registers the macros.
func (p *Plugin) Setup(h *coreplugin.Host) error {
	// the time zone of the wiki: the one of the e-mail digests
	wikiLoc := func() *time.Location {
		if h.Config == nil {
			return nil
		}
		return h.Config.Get().Mail.DigestLocation()
	}
	for _, m := range []content.Macro{toc{}, children{}, panel{}, expand{}, status{}, textStyle{}, columns{}, news{feeds: h.Feeds}, excerpt{}, anchor{}, variable{}, date{loc: wikiLoc}, formula{}, attachments{svc: h.Media}, fileBlock{files: h.Files}, pagechanges{}, contributors{}, decision{}, linkPreview{}} {
		h.RegisterMacro(m)
	}
	h.RegisterDataKind(DecisionDataKind)
	h.RegisterDataKind(DateDataKind)
	// reading the wiki with the rights of the editor, nothing else: the
	// editor shows what they show
	for _, m := range []content.Macro{recent{}, gallery{svc: h.Media}, pdfBook{svc: h.Media}, include{}, pagetree{}, searchbox{}, newpage{}, tagcloud{}, spacelist{}, spacedetails{}, decisions{}, tasks{}, dates{loc: wikiLoc}} {
		h.RegisterPictureMacro(m)
	}
	return nil
}

var esc = html.EscapeString

func lm(en, de string) map[string]string { return map[string]string{"en": en, "de": de} }

func pick(m map[string]string, lang string) string {
	if v := m[lang]; v != "" {
		return v
	}
	for _, v := range m {
		return v
	}
	return ""
}

func intParam(p map[string]string, k string, def, min, max int) int {
	v, err := strconv.Atoi(p[k])
	if err != nil || v < min || v > max {
		return def
	}
	return v
}

// ---------------------------------------------------------------- toc

type toc struct{}

func (toc) Name() string              { return "toc" }
func (toc) Group() string             { return "navigation" }
func (toc) Labels() map[string]string { return lm("Table of contents", "Inhaltsverzeichnis") }
func (toc) Description() map[string]string {
	return lm("Lists the headings of this page.", "Listet die Überschriften dieser Seite auf.")
}
func (toc) HasBody() bool { return false }
func (toc) Params() []content.MacroParam {
	return []content.MacroParam{{Name: "levels", Labels: lm("Heading levels", "Überschriftsebenen"), Type: "select", Options: []string{"2", "3", "4"}, Default: "3"}}
}
func (toc) Render(_ context.Context, mc content.MacroContext) (string, error) {
	max := intParam(mc.Params, "levels", 3, 1, 6)
	var b strings.Builder
	label := lm("Contents", "Inhalt")
	fmt.Fprintf(&b, `<nav class="ew-toc" aria-label="%s"><p class="ew-toc-title">%s</p><ul>`, esc(pick(label, mc.Lang)), esc(pick(label, mc.Lang)))
	n := 0
	for _, h := range mc.Headings {
		if h.Level < 2 || h.Level > max {
			continue
		}
		fmt.Fprintf(&b, `<li class="ew-toc-l%d"><a href="#%s">%s</a></li>`, h.Level, esc(h.ID), esc(h.Text))
		n++
	}
	b.WriteString(`</ul></nav>`)
	if n == 0 {
		return "", nil
	}
	return b.String(), nil
}

// ---------------------------------------------------------------- children

type children struct{}

func (children) Name() string              { return "children" }
func (children) Group() string             { return "navigation" }
func (children) Labels() map[string]string { return lm("Child pages", "Unterseiten") }
func (children) Description() map[string]string {
	return lm("Lists the subcategories and pages of this category.", "Listet Unterkategorien und Seiten dieser Kategorie auf.")
}
func (children) HasBody() bool { return false }
func (children) Params() []content.MacroParam {
	return []content.MacroParam{
		{Name: "category", Labels: lm("Category id (empty = this category)", "Kategorie-ID (leer = diese Kategorie)"), Type: "number"},
		{Name: "show", Labels: lm("Show", "Anzeigen"), Type: "select", Options: []string{"all", "categories", "pages"}, Default: "all"},
	}
}
func (children) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	cat := mc.CategoryID
	if v, err := strconv.ParseInt(mc.Params["category"], 10, 64); err == nil && v > 0 {
		cat = v
	}
	if cat == 0 || mc.Service == nil {
		return "", nil
	}
	show := mc.Params["show"]
	var b strings.Builder
	b.WriteString(`<ul class="ew-children">`)
	if show != "pages" {
		cats, err := mc.Service.Children(ctx, cat)
		if err != nil {
			return "", nil // not visible: render nothing
		}
		for _, c := range cats {
			fmt.Fprintf(&b, `<li class="ew-children-cat"><a href="/c/%d">%s</a></li>`, c.ID, esc(pick(c.Titles, mc.Lang)))
		}
	}
	if show != "categories" {
		els, err := mc.Service.ListElements(ctx, cat)
		if err == nil {
			for _, e := range els {
				if e.ID == mc.ElementID {
					continue
				}
				fmt.Fprintf(&b, `<li><a href="/e/%d">%s</a></li>`, e.ID, esc(pick(e.Titles, mc.Lang)))
			}
		}
	}
	b.WriteString(`</ul>`)
	return b.String(), nil
}

// ---------------------------------------------------------------- recent

type recent struct{}

func (recent) Name() string              { return "recent" }
func (recent) Group() string             { return "lists" }
func (recent) Labels() map[string]string { return lm("Recently changed", "Zuletzt geändert") }
func (recent) Description() map[string]string {
	return lm("Pages changed most recently.", "Die zuletzt geänderten Seiten.")
}
func (recent) HasBody() bool { return false }
func (recent) Params() []content.MacroParam {
	return []content.MacroParam{
		{Name: "count", Labels: lm("Number of entries", "Anzahl Einträge"), Type: "number", Default: "10"},
		{Name: "scope", Labels: lm("Scope", "Bereich"), Type: "select", Options: []string{"category", "all"}, Default: "category",
			OptionLabels: map[string]map[string]string{"category": lm("This category", "Diese Kategorie"), "all": lm("Everything", "Alles")}},
		{Name: "source", Labels: lm("Sources (instead of the scope)", "Quellen (statt des Bereichs)"), Type: "custom:sources"},
	}
}
func (recent) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	if mc.Service == nil {
		return "", nil
	}
	cat := mc.CategoryID
	if mc.Params["scope"] == "all" {
		cat = 0
	}
	n := intParam(mc.Params, "count", 10, 1, 50)
	if strings.TrimSpace(mc.Params["source"]) != "" {
		return recentFrom(ctx, mc, n)
	}
	items, err := mc.Service.Recent(ctx, cat, n)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(`<ul class="ew-recent">`)
	for _, it := range items {
		fmt.Fprintf(&b, `<li><a href="/e/%d">%s</a> <time datetime="%s">%s</time></li>`, it.ID, esc(pick(it.Titles, mc.Lang)),
			it.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"), it.UpdatedAt.Format("2006-01-02"))
	}
	b.WriteString(`</ul>`)
	return b.String(), nil
}

// recentFrom lists the elements of sources changed most recently.
func recentFrom(ctx context.Context, mc content.MacroContext, n int) (string, error) {
	srcs, err := content.ParseSources(mc.Params["source"])
	if err != nil {
		return `<p class="ew-notice ew-notice--warning" role="note">` + esc(err.Error()) + `</p>`, nil
	}
	set, err := mc.Service.ResolveSources(ctx, srcs)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(`<ul class="ew-recent">`)
	if !set.Empty() {
		list, _, err := mc.Service.ListIn(ctx, content.ListOptions{Sources: set, Lang: mc.Lang, Order: "updated", Limit: n, SummaryLen: 1, Exclude: mc.ElementID})
		if err != nil {
			return "", err
		}
		for _, it := range list {
			fmt.Fprintf(&b, `<li><a href="/e/%d">%s</a> <time datetime="%s">%s</time></li>`, it.ID, esc(it.Title),
				it.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"), it.UpdatedAt.Format("2006-01-02"))
		}
	}
	b.WriteString(`</ul>`)
	return b.String(), nil
}

// ---------------------------------------------------------------- panel

type panel struct{}

// panelTypes: the first five carry a meaning (a note for screen readers);
// neutral is a plain box without meaning, its colors and border come from
// the block options (decision of 03.12.2026, for panels of imports).
var panelTypes = []string{"info", "note", "tip", "warning", "success", "neutral"}

// panelTitleColors are pairs of background and text color of the palette for
// the title bar (contrast checked in light and dark): contrast goes before
// the exact color of a source.
var panelTitleColors = []string{"grey", "blue", "green", "yellow", "red", "orange", "purple", "teal"}

func (panel) Name() string  { return "panel" }
func (panel) Group() string { return "text" }
func (panel) Labels() map[string]string {
	return lm("Panel (info, note, warning, neutral, ...)", "Hinweis-Box (Info, Notiz, Warnung, neutral …)")
}
func (panel) Description() map[string]string {
	return lm("Highlights content in a colored box, or groups it in a neutral box.", "Hebt Inhalt in einer farbigen Box hervor oder fasst ihn in einer neutralen Box zusammen.")
}
func (panel) HasBody() bool { return true }
func (panel) Params() []content.MacroParam {
	return []content.MacroParam{
		{Name: "type", Labels: lm("Type", "Art"), Type: "select", Options: panelTypes, Default: "info",
			OptionLabels: map[string]map[string]string{"neutral": lm("Neutral (colors and border in the options)", "Neutral (Farben und Rahmen in den Optionen)")}},
		{Name: "title", Labels: lm("Title", "Titel"), Type: "text"},
		{Name: "title_color", Labels: lm("Color of the title bar (empty: none)", "Farbe der Titelzeile (leer: keine)"), Type: "select", Options: append([]string{""}, panelTitleColors...),
			OptionLabels: map[string]map[string]string{"": lm("None", "Keine"), "teal": lm("Teal", "Petrol")}},
	}
}
func (panel) Render(_ context.Context, mc content.MacroContext) (string, error) {
	t := mc.Params["type"]
	if !slices.Contains(panelTypes, t) {
		t = "info"
	}
	title := ""
	v := strings.TrimSpace(mc.Params["title"])
	if v != "" {
		cls := "ew-panel-title"
		if c := mc.Params["title_color"]; slices.Contains(panelTitleColors, c) {
			cls += " ew-panel-title--bar ew-panel-title--" + c
		}
		title = `<p class="` + cls + `"><strong>` + esc(v) + `</strong></p>`
	}
	if t == "neutral" {
		// a plain box: a named region with its title, else just a box
		if v != "" {
			return `<section class="ew-macro-panel ew-macro-panel--neutral" aria-label="` + esc(v) + `">` + title + mc.Body + `</section>`, nil
		}
		return `<div class="ew-macro-panel ew-macro-panel--neutral">` + mc.Body + `</div>`, nil
	}
	return `<aside class="ew-macro-panel ew-macro-panel--` + t + `" role="note">` + title + mc.Body + `</aside>`, nil
}

// ---------------------------------------------------------------- expand

type expand struct{}

func (expand) Name() string              { return "expand" }
func (expand) Group() string             { return "layout" }
func (expand) Labels() map[string]string { return lm("Expandable section", "Aufklappbereich") }
func (expand) Description() map[string]string {
	return lm("Content that is hidden until the reader opens it.", "Inhalt, der erst nach dem Aufklappen sichtbar ist.")
}
func (expand) HasBody() bool { return true }
func (expand) Params() []content.MacroParam {
	return []content.MacroParam{{Name: "title", Labels: lm("Title", "Titel"), Type: "text", Required: true, Default: "Details"}}
}
func (expand) Render(_ context.Context, mc content.MacroContext) (string, error) {
	t := strings.TrimSpace(mc.Params["title"])
	if t == "" {
		t = "Details"
	}
	return `<details class="ew-expand"><summary>` + esc(t) + `</summary><div class="ew-expand-body">` + mc.Body + `</div></details>`, nil
}

// ---------------------------------------------------------------- status

type status struct{}

var colors = []string{"grey", "blue", "green", "yellow", "red"}

// colorsAll are the colours a status property may have from the palette
// (the palette of core.properties; the template maps each to accessible
// colours, classes ew-status--<colour>).
var colorsAll = []string{"grey", "blue", "green", "yellow", "orange", "red", "purple", "teal"}

func (status) Name() string              { return "status" }
func (status) Group() string             { return "text" }
func (status) Labels() map[string]string { return lm("Status label", "Status-Label") }
func (status) Description() map[string]string {
	return lm("A colored label such as IN PROGRESS or DONE.", "Ein farbiges Label wie IN ARBEIT oder ERLEDIGT.")
}
func (status) HasBody() bool { return false }
func (status) Params() []content.MacroParam {
	return []content.MacroParam{
		{Name: "text", Labels: lm("Text", "Text"), Type: "text"},
		{Name: "color", Labels: lm("Color", "Farbe"), Type: "select", Options: colors, Default: "grey"},
		// a status property of the page (plan "Umschaltbarer Status"): its
		// current value, switched in the view by whoever may change it;
		// with block, the value of this place of its own (a table row)
		{Name: "property", Labels: lm("Status property (key)", "Status-Eigenschaft (Schlüssel)"), Type: "custom:properties.status-property"},
		{Name: "block", Labels: lm("Own value of this place (id)", "Eigener Wert dieser Stelle (Kennung)"), Type: "custom:properties.status-block"},
	}
}

// statusKeyRe and statusBlockRe: keys of properties and ids of blocks
// (as the properties plugin checks them); anything else shows the text.
var (
	statusKeyRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	statusBlockRe = regexp.MustCompile(`^([a-z0-9][a-z0-9_-]{0,63})?$`)
)

func (status) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	if key := strings.TrimSpace(mc.Params["property"]); key != "" && mc.Service != nil {
		block := strings.TrimSpace(mc.Params["block"])
		if statusKeyRe.MatchString(key) && statusBlockRe.MatchString(block) {
			if st, ok := mc.Service.StatusOf(ctx, mc.RenderContext, key, block); ok {
				return renderPropertyStatus(mc.ElementID, key, block, st), nil
			}
		}
	}
	c := mc.Params["color"]
	ok := false
	for _, x := range colors {
		ok = ok || x == c
	}
	if !ok {
		c = "grey"
	}
	return `<span class="ew-status ew-status--` + c + `">` + esc(strings.ToUpper(strings.TrimSpace(mc.Params["text"]))) + `</span>`, nil
}

// statusColorRe: a free colour of a status (#rrggbb).
var statusColorRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// renderPropertyStatus draws the value of a status property: the name of
// the property for screen readers, the value as text (never the colour
// alone), the colour as class or, if free, as data the browser applies
// (no style in the markup). Who may switch it gets data-ewprop-edit; the
// browser turns it into a button with a menu, and the server checks the
// change again.
func renderPropertyStatus(elementID int64, key, block string, st content.StatusShown) string {
	label := st.Label
	if label == "" {
		label = "—"
	}
	cls, data := "ew-status ew-status--grey", ""
	switch {
	case statusColorRe.MatchString(st.Color):
		cls, data = "ew-status ew-status--free", ` data-color="`+st.Color+`"`
	case slices.Contains(colorsAll, st.Color):
		cls = "ew-status ew-status--" + st.Color
	}
	edit := ""
	if st.CanEdit {
		edit = ` data-ewprop-edit="1"`
	}
	return fmt.Sprintf(`<span class="%s ewprop-status" data-ew-widget="core.properties.status" data-ewprop-element="%d" data-ewprop-status="%s" data-ewprop-block="%s" data-ewprop-value="%s"%s%s><span class="sr-only">%s: </span>%s</span>`,
		cls, elementID, esc(key), esc(block), esc(st.Value), data, edit, esc(st.Name), esc(label))
}

func (status) Inline() bool    { return true }
func (status) Toolbar() string { return "◉" }

// ---------------------------------------------------------------- text style

// textStyle colors and styles text from a fixed palette (no free colors, so
// every combination keeps the contrast of WCAG 2.2 AA; templates may change
// the palette with the --ew-style-* custom properties).
type textStyle struct{}

var (
	styleColors      = []string{"red", "orange", "green", "blue", "purple", "grey"}
	styleBackgrounds = []string{"yellow", "green", "blue", "red", "grey"}
	styleFonts       = []string{"serif", "mono"}
	styleSizes       = []string{"small", "large"}
)

func (textStyle) Name() string  { return "style" }
func (textStyle) Group() string { return "text" }
func (textStyle) Labels() map[string]string {
	return lm("Text color and font", "Textfarbe und Schrift")
}
func (textStyle) Description() map[string]string {
	return lm("Colors, highlights or changes the font of a text (from the palette of the site).",
		"Färbt, markiert oder ändert die Schrift eines Textes (aus der Palette der Site).")
}
func (textStyle) HasBody() bool   { return false }
func (textStyle) Inline() bool    { return true }
func (textStyle) Toolbar() string { return "A" }
func (textStyle) Params() []content.MacroParam {
	opt := func(v []string) []string { return append([]string{""}, v...) }
	return []content.MacroParam{
		{Name: "text", Labels: lm("Text", "Text"), Type: "text", Required: true},
		{Name: "color", Labels: lm("Text color", "Textfarbe"), Type: "select", Options: opt(styleColors)},
		{Name: "background", Labels: lm("Highlight", "Hervorhebung"), Type: "select", Options: opt(styleBackgrounds)},
		{Name: "font", Labels: lm("Font", "Schrift"), Type: "select", Options: opt(styleFonts)},
		{Name: "size", Labels: lm("Size", "Größe"), Type: "select", Options: opt(styleSizes)},
	}
}
func (textStyle) Render(_ context.Context, mc content.MacroContext) (string, error) {
	cls := []string{"ew-style"}
	for _, p := range []struct {
		key, prefix string
		allowed     []string
	}{{"color", "ew-fg-", styleColors}, {"background", "ew-bg-", styleBackgrounds}, {"font", "ew-font-", styleFonts}, {"size", "ew-size-", styleSizes}} {
		if v := mc.Params[p.key]; slices.Contains(p.allowed, v) {
			cls = append(cls, p.prefix+v)
		}
	}
	return `<span class="` + strings.Join(cls, " ") + `">` + esc(mc.Params["text"]) + `</span>`, nil
}

// ---------------------------------------------------------------- columns

type columns struct{}

// SplitOnHR splits sanitized HTML at horizontal rules (used for columns,
// cards and other layout macros).
func SplitOnHR(body string) []string {
	parts := regexp.MustCompile(`(?i)<hr\s*/?>`).Split(body, -1)
	out := []string{}
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return out
}

func (columns) Name() string              { return "columns" }
func (columns) Group() string             { return "layout" }
func (columns) Labels() map[string]string { return lm("Columns", "Spalten") }
func (columns) Description() map[string]string {
	return lm("Shows content side by side. Separate the columns with a horizontal line.", "Zeigt Inhalte nebeneinander. Spalten mit einer Trennlinie trennen.")
}
func (columns) HasBody() bool { return true }
func (columns) Parts() content.MacroParts {
	return content.MacroParts{Labels: lm("Column", "Spalte")}
}
func (columns) Params() []content.MacroParam { return nil }
func (columns) Render(_ context.Context, mc content.MacroContext) (string, error) {
	cols := SplitOnHR(mc.Body)
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="ew-columns ew-columns--%d">`, min(len(cols), 4))
	for _, c := range cols {
		b.WriteString(`<div class="ew-column">` + c + `</div>`)
	}
	b.WriteString(`</div>`)
	return b.String(), nil
}
