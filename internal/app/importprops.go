package app

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/internal/markdown"
)

// Properties of the elements of the full import (decisions of the project
// owner of 21.12.2026, vorschlag-import-eigenschaften.md): written after
// all lines, when every element and person is known. The type of a value
// is found from its HTML: only a mention is a person, only a date a date,
// only a link to a page an element, only the block status a status
// (decision of 22.12.2026: defined in the category with all its values
// and colours), anything else formatted text. One key in one category
// has one type: where its values differ, all are formatted text. Values
// the source did not show its readers are kept for the editors only,
// unless the answer show_fields names them.

// pendingProps are the properties of an element written by the run.
type pendingProps struct {
	ref   string
	id    int64 // 0 in the test run
	cat   int64
	typ   string
	props []importfile.Property
}

// keepProps notes the properties of an element written (or found written)
// for the end of the run.
func (w *importWriter) keepProps(l *importfile.Line, id, cat int64) {
	if len(l.Properties) > 0 {
		w.props = append(w.props, pendingProps{ref: l.Ref, id: id, cat: cat, typ: l.Type, props: l.Properties})
	}
}

// maxPropertyTypes bounds the keys named in the result of a test run.
const maxPropertyTypes = 500

// importDate is a date of a block or a time element.
var importDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// writeProperties writes the properties of the elements of the run.
func (w *importWriter) writeProperties() error {
	if len(w.props) == 0 {
		return nil
	}
	l, err := w.propLinker()
	if err != nil {
		return err
	}
	// the type of each value, then one type per key and category
	type keyOf struct {
		cat int64
		key string
	}
	types := map[keyOf]string{}
	found := make([][]string, len(w.props))
	// the values of a status key in a category, with their colours: the
	// choices of its definition there (decision of 22.12.2026)
	choices := map[keyOf][]content.ImportedChoice{}
	for i, pp := range w.props {
		found[i] = make([]string, len(pp.props))
		for j, x := range pp.props {
			t := l.detect(x.Value)
			found[i][j] = t
			k := keyOf{pp.cat, x.Key}
			if t == "status" {
				text, color := statusOf(x.Value)
				if !slices.ContainsFunc(choices[k], func(c content.ImportedChoice) bool { return strings.EqualFold(c.Value, text) }) {
					choices[k] = append(choices[k], content.ImportedChoice{Value: text, Color: color})
				}
			}
			if prev, ok := types[k]; ok && prev != t {
				t = "richtext"
			}
			types[k] = t
		}
	}
	for i, pp := range w.props {
		in := content.ImportedProperties{Run: w.run, ElementID: pp.id, CategoryID: pp.cat, Type: pp.typ, OwnCategory: true, Test: w.test}
		for j, x := range pp.props {
			if strings.TrimSpace(x.Value) == "" || x.Key == "" {
				w.res.Left["property.empty"]++
				continue
			}
			t := types[keyOf{pp.cat, x.Key}]
			if found[i][j] == "" {
				t = "richtext"
			}
			value, t := l.propValue(t, x.Value)
			hidden := x.Hidden && !slices.Contains(w.answers.ShowFields, x.Name)
			prop := content.ImportedProperty{Key: x.Key, Label: x.Name, Group: x.Group, Type: t, Value: value, Hidden: hidden}
			if t == "status" {
				prop.Choices = choices[keyOf{pp.cat, x.Key}]
				// a hidden field stays formatted text with its block: it has
				// no place in the definition until somebody shows it
				if hidden || len(prop.Choices) > maxStatusChoices {
					// more than a definition holds: kept as formatted text
					prop.Value, prop.Type = l.propValue("richtext", x.Value)
					prop.Choices = nil
				}
			}
			t = prop.Type
			in.Props = append(in.Props, prop)
			if len(w.res.PropertyTypes) < maxPropertyTypes {
				w.res.PropertyTypes[x.Key] = t
			}
			if x.Hidden {
				w.res.HiddenFields[x.Name]++
			}
		}
		if len(in.Props) == 0 {
			continue
		}
		if err := w.a.Content.ImportProperties(w.ctx, in); err != nil {
			if isFatal(err) {
				return err
			}
			w.refuse(0, pp.ref, "properties", "", err)
			continue
		}
		for _, x := range in.Props {
			if x.Hidden {
				w.res.Counts["property_hidden"]++
			} else {
				w.res.Counts["property"]++
			}
		}
	}
	return nil
}

// propLinker is the linker of the run (in the test run: the people only,
// nothing is created yet; elements are named by the kinds read).
func (w *importWriter) propLinker() (*importLinker, error) {
	if !w.test {
		return w.linker()
	}
	l := &importLinker{targets: map[string]importTarget{}, people: w.people, handles: map[int64]string{}}
	for ref, k := range w.kinds {
		if k == "element" {
			l.targets[ref] = importTarget{kind: "element"}
		}
	}
	return l, nil
}

// detect finds the type of a value from its HTML: "user", "element",
// "date" or "richtext" ("" for a value that is only one of the first three
// in form but cannot be carried over as such).
func (l *importLinker) detect(src string) string {
	n := onlyElement(src)
	if n == nil {
		return "richtext"
	}
	switch {
	case n.DataAtom == atom.A:
		m := importAddress.FindStringSubmatch(attrOf(n, "href"))
		if m == nil || m[0] != attrOf(n, "href") {
			return "richtext"
		}
		switch {
		case m[1] == "user" && l.people[m[2]] > 0:
			return "user"
		case m[1] == "ref" && l.targets[m[2]].kind == "element":
			return "element"
		}
		return ""
	case n.DataAtom == atom.Time && importDate.MatchString(attrOf(n, "datetime")):
		return "date"
	case n.DataAtom == atom.Span && attrOf(n, "data-macro") == "status":
		if text, _ := statusOf(src); text != "" {
			return "status"
		}
	case n.DataAtom == atom.Span && attrOf(n, "data-macro") == "date":
		var p struct {
			Value string `json:"value"`
		}
		if json.Unmarshal([]byte(attrOf(n, "data-params")), &p) == nil && importDate.MatchString(p.Value) {
			return "date"
		}
	}
	return "richtext"
}

// propValue is the value of a property of type t from its HTML; a value
// that does not fit t becomes formatted text.
func (l *importLinker) propValue(t, src string) (json.RawMessage, string) {
	n := onlyElement(src)
	switch {
	case t == "user" && n != nil:
		if m := importAddress.FindStringSubmatch(attrOf(n, "href")); m != nil && l.people[m[2]] > 0 {
			return mustJSONApp([]int64{l.people[m[2]]}), t
		}
	case t == "element" && n != nil:
		if m := importAddress.FindStringSubmatch(attrOf(n, "href")); m != nil && l.targets[m[2]].kind == "element" {
			return mustJSONApp([]int64{l.targets[m[2]].id}), t
		}
	case t == "status" && n != nil:
		if text, _ := statusOf(src); text != "" {
			return mustJSONApp(text), t
		}
	case t == "date" && n != nil:
		if d := attrOf(n, "datetime"); importDate.MatchString(d) {
			return mustJSONApp(d), t
		}
		var p struct {
			Value string `json:"value"`
		}
		if json.Unmarshal([]byte(attrOf(n, "data-params")), &p) == nil && importDate.MatchString(p.Value) {
			return mustJSONApp(p.Value), t
		}
	}
	// formatted text: the Markdown of the wiki, with its addresses
	md := markdown.Rewrite(markdown.FromHTML(src), l.text, l.params)
	return mustJSONApp(strings.TrimSpace(md)), "richtext"
}

// onlyElement is the one element a value consists of (inside one
// paragraph), or nil when there is text or more than one element.
func onlyElement(src string) *html.Node {
	nodes, err := html.ParseFragment(strings.NewReader(src), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return nil
	}
	var only *html.Node
	var walk func(list []*html.Node) bool
	walk = func(list []*html.Node) bool {
		for _, n := range list {
			switch {
			case n.Type == html.TextNode && strings.TrimSpace(n.Data) == "":
			case n.Type == html.ElementNode && n.DataAtom == atom.P:
				var kids []*html.Node
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					kids = append(kids, c)
				}
				if !walk(kids) {
					return false
				}
			case n.Type == html.ElementNode && only == nil:
				only = n
			default:
				return false
			}
		}
		return true
	}
	if !walk(nodes) {
		return nil
	}
	return only
}

// attrOf is the value of an attribute of n.
func attrOf(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func mustJSONApp(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// maxStatusChoices bounds the choices of a status the import defines (a
// definition holds at most 200; more are no status but free text).
const maxStatusChoices = 200

// statusColors are the colours of a status: those of the palette of the
// properties; a free colour (#rrggbb) stays, anything else becomes grey.
var statusColors = []string{"grey", "blue", "green", "yellow", "orange", "red", "purple", "teal"}

// statusOf is the text and colour of a value that is only the block
// status (the label of the source with its colour).
func statusOf(src string) (text, color string) {
	n := onlyElement(src)
	if n == nil || n.DataAtom != atom.Span || attrOf(n, "data-macro") != "status" {
		return "", ""
	}
	var p struct {
		Text  string `json:"text"`
		Color string `json:"color"`
	}
	_ = json.Unmarshal([]byte(attrOf(n, "data-params")), &p)
	text = strings.TrimSpace(textOf(n))
	if text == "" {
		text = strings.TrimSpace(p.Text)
	}
	color = strings.ToLower(strings.TrimSpace(p.Color))
	if !slices.Contains(statusColors, color) && !hexColor.MatchString(color) {
		color = "grey"
	}
	return text, color
}

// hexColor is a free colour.
var hexColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// textOf is the text inside n.
func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}
