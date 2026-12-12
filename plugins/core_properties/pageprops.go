package core_properties

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/content"
)

// The macro "pageproperties" (decision of the project owner, 03.12.2026)
// shows the properties of an element at its place in the content: all of
// them or chosen ones in their order, as a table, a list or a line. It only
// shows; the properties are changed as before in the properties of the
// page. Each property follows the rights of its definition with the
// permissions of the reader: what someone may not see is left out without
// a note, and an element the reader may not view shows nothing.
//
//	::pageproperties{show=selected keys="owner,due,status" layout=table}
type pageProps struct{ p *Plugin }

// pagePropLayouts are the forms of the block.
var pagePropLayouts = []string{"table", "list", "inline"}

func (pageProps) Name() string  { return "pageproperties" }
func (pageProps) Group() string { return "lists" }
func (pageProps) Labels() map[string]string {
	return lm("Page properties", "Seiteneigenschaften")
}
func (pageProps) Description() map[string]string {
	return lm("Shows properties of this page (or of another one) in the content: all or chosen ones.",
		"Zeigt Eigenschaften dieser Seite (oder einer anderen) im Inhalt: alle oder ausgewählte.")
}
func (pageProps) HasBody() bool { return false }
func (pageProps) Params() []content.MacroParam {
	return []content.MacroParam{
		{Name: "show", Labels: lm("Which properties", "Welche Eigenschaften"), Type: "select", Options: []string{"all", "selected"}, Default: "all",
			OptionLabels: map[string]map[string]string{"all": lm("All", "Alle"), "selected": lm("The chosen ones", "Die ausgewählten")}},
		{Name: "keys", Labels: lm("Chosen properties (keys, in this order)", "Ausgewählte Eigenschaften (Schlüssel, in dieser Reihenfolge)"), Type: "text"},
		{Name: "layout", Labels: lm("Form", "Form"), Type: "select", Options: pagePropLayouts, Default: "table",
			OptionLabels: map[string]map[string]string{"table": lm("Table", "Tabelle"), "list": lm("List", "Liste"), "inline": lm("In one line", "In einer Zeile")}},
		{Name: "labels", Labels: lm("Show the names", "Namen anzeigen"), Type: "bool", Default: "true"},
		{Name: "empty", Labels: lm("Show empty properties", "Leere Eigenschaften anzeigen"), Type: "bool", Default: "false"},
		{Name: "title", Labels: lm("Heading", "Überschrift"), Type: "text"},
		{Name: "page", Labels: lm("Of another page (ID; empty: this page)", "Einer anderen Seite (ID; leer: diese Seite)"), Type: "number"},
	}
}

// shownProps are the properties the block shows, for the reader, in the
// order of the block.
func (m pageProps) shownProps(ctx context.Context, params map[string]string, elementID int64, lang string) ([]Shown, map[string]Ref, int64, bool) {
	id := elementID
	if v, err := strconv.ParseInt(strings.TrimSpace(params["page"]), 10, 64); err == nil && v > 0 {
		id = v
	}
	if id <= 0 {
		return nil, nil, 0, false
	}
	host := m.p.host
	cat, err := host.Content.ElementCategory(ctx, id, acl.View) // the reader may view the element
	if err != nil {
		return nil, nil, 0, false
	}
	var typ string
	// acl: checked above (ElementCategory)
	if err := host.DB.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, id).Scan(&typ); err != nil {
		return nil, nil, 0, false
	}
	items, err := m.p.visible(ctx, id, cat, typ, lang, false) // only the definitions the reader may see
	if err != nil {
		return nil, nil, 0, false
	}
	withEmpty := params["empty"] == "true"
	has := func(s Shown) bool {
		v := strings.TrimSpace(string(s.Value))
		return v != "" && v != "null" && v != `""` && v != "[]"
	}
	var out []Shown
	if params["show"] == "selected" {
		by := map[string]Shown{}
		for _, s := range items {
			by[s.Key] = s
		}
		for _, k := range splitKeys(params["keys"]) {
			if s, ok := by[k]; ok && (withEmpty || has(s)) {
				out = append(out, s)
			}
		}
	} else {
		for _, s := range items {
			if withEmpty || has(s) {
				out = append(out, s)
			}
		}
	}
	refs, err := m.p.refs(ctx, out, lang)
	if err != nil {
		refs = map[string]Ref{}
	}
	return out, refs, id, true
}

func (m pageProps) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	lang := mc.Lang
	items, refs, id, ok := m.shownProps(ctx, mc.Params, mc.ElementID, lang)
	if !ok {
		return "", nil
	}
	layout := pagePropLayouts[0]
	for _, l := range pagePropLayouts {
		if mc.Params["layout"] == l {
			layout = l
		}
	}
	labels := mc.Params["labels"] != "false"
	title := strings.TrimSpace(mc.Params["title"])
	var b strings.Builder
	// a region only with its own heading; otherwise a group named for screen readers
	name := title
	if name == "" {
		name = pick(lm("Properties", "Eigenschaften"), lang)
	}
	cfg, _ := json.Marshal(mc.Params)
	fmt.Fprintf(&b, `<div class="ewprop-block ewprop-block--%s" role="group" aria-label="%s" data-ew-widget="core.properties.page" data-element="%d" data-config="%s">`,
		layout, html.EscapeString(name), id, html.EscapeString(string(cfg)))
	if title != "" {
		fmt.Fprintf(&b, `<p class="ewprop-block-title"><strong>%s</strong></p>`, html.EscapeString(title))
	}
	if len(items) == 0 {
		fmt.Fprintf(&b, `<p class="ew-muted">%s</p></div>`, html.EscapeString(pick(lm("No properties to show.", "Keine Eigenschaften zum Anzeigen."), lang)))
		return b.String(), nil
	}
	// the values as text (the widget shows them formatted)
	b.WriteString(`<div class="ewprop-block-body">`)
	val := func(s Shown) string { return html.EscapeString(plain(s.Value, s.Type, refs)) }
	switch {
	case layout == "table" && labels:
		b.WriteString(`<table class="ew-table"><tbody>`)
		for _, s := range items {
			fmt.Fprintf(&b, `<tr><th scope="row">%s</th><td>%s</td></tr>`, html.EscapeString(s.Label), val(s))
		}
		b.WriteString(`</tbody></table>`)
	case layout == "inline":
		b.WriteString(`<p class="ewprop-inline">`)
		for i, s := range items {
			if i > 0 {
				b.WriteString(` · `)
			}
			if labels {
				fmt.Fprintf(&b, `<span class="ewprop-inline-label">%s:</span> `, html.EscapeString(s.Label))
			}
			b.WriteString(val(s))
		}
		b.WriteString(`</p>`)
	case labels:
		b.WriteString(`<dl class="ewprop-list">`)
		for _, s := range items {
			fmt.Fprintf(&b, `<dt>%s</dt><dd>%s</dd>`, html.EscapeString(s.Label), val(s))
		}
		b.WriteString(`</dl>`)
	default: // the values only
		b.WriteString(`<ul class="ewprop-values">`)
		for _, s := range items {
			fmt.Fprintf(&b, `<li>%s</li>`, val(s))
		}
		b.WriteString(`</ul>`)
	}
	b.WriteString(`</div></div>`)
	return b.String(), nil
}
