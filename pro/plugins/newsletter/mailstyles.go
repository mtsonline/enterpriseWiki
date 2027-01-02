package main

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// The design of a page in the e-mail. The page carries classes of the
// wiki (the colors of the palette, boxes, columns) and a few inline styles
// the editor writes (alignment, free cell colors). Mail programs know no
// style sheets of the wiki, so the classes become inline styles with the
// values of the light design (the e-mail has a white background), columns
// become a table, and the inline styles of the page stay where they are
// safe. The host cleans the HTML again when it delivers the e-mail.

// palette are the pairs of the palette of the wiki: background and text
// (light design, base.css --ew-status-*).
var palette = map[string][2]string{
	"grey":   {"#eceef1", "#3b4048"},
	"blue":   {"#e1ecfb", "#0b4a9e"},
	"green":  {"#e3f4e8", "#17602d"},
	"yellow": {"#fdf3d6", "#6e4b00"},
	"red":    {"#fbe4e4", "#9c1c1c"},
	"orange": {"#fde9da", "#8a3a00"},
	"purple": {"#efe5fb", "#5b2a99"},
	"teal":   {"#dcf3f0", "#0b5c55"},
}

// classStyles are the inline styles of the classes of the wiki that carry
// design (core_macros/web/style.css and base.css, light design).
var classStyles = func() map[string]string {
	m := map[string]string{
		// boxes (block "panel"): accent border, background, text
		"ew-macro-panel":          "border-left:5px solid #1d7afc;background-color:#e9f2ff;color:#09326c;padding:12px 16px;border-radius:4px;margin:0 0 14px",
		"ew-macro-panel--note":    "border-left:5px solid #6b4fbb;background-color:#f1edfb;color:#2e1f63",
		"ew-macro-panel--tip":     "border-left:5px solid #22a06b;background-color:#dcfff1;color:#164b35",
		"ew-macro-panel--success": "border-left:5px solid #22a06b;background-color:#dcfff1;color:#164b35",
		"ew-macro-panel--warning": "border-left:5px solid #b38600;background-color:#fff7d6;color:#5c3c00",
		"ew-macro-panel--neutral": "border:1px solid #c1c7d0;background-color:#ffffff;color:#172b4d",
		"ew-panel-title":          "margin:0 0 6px;font-weight:700",
		"ew-panel-title--bar":     "margin:-12px -16px 12px;padding:6px 16px",
		"ew-macro-error":          "border-left:4px solid #b3261e;background-color:#fff7d6;color:#5c3c00;padding:8px 12px;border-radius:4px",
		"ew-toc":                  "border:1px solid #c1c7d0;border-radius:6px;padding:12px 16px;background-color:#ffffff",
		"ew-expand":               "border:1px solid #c1c7d0;border-radius:6px;padding:8px 12px",
		"ew-status":               "font-size:12px;font-weight:700;padding:1px 7px;border-radius:3px",
		"ew-variable":             "padding:0 6px;border:1px dashed #44546f;border-radius:3px;font-style:italic",
		// text colors, highlights and fonts (block "style")
		"ew-fg-red": "color:#a61f17", "ew-fg-orange": "color:#8f3f00", "ew-fg-green": "color:#17602d",
		"ew-fg-blue": "color:#0b56a3", "ew-fg-purple": "color:#5f2aa3", "ew-fg-grey": "color:#44546f",
		"ew-bg-yellow": "background-color:#fff3a3", "ew-bg-green": "background-color:#d5f5e0", "ew-bg-blue": "background-color:#dde9fd",
		"ew-bg-red": "background-color:#ffe1e1", "ew-bg-grey": "background-color:#e9ebef",
		"ew-font-serif": "font-family:Georgia,'Times New Roman',serif", "ew-font-mono": "font-family:monospace",
		"ew-size-small": "font-size:0.875em", "ew-size-large": "font-size:1.25em",
		"ew-muted": "color:#44546f",
	}
	for name, c := range palette {
		pair := "background-color:" + c[0] + ";color:" + c[1]
		m["ew-cell--"+name] = pair
		m["ew-status--"+name] = pair + ";border:1px solid " + c[1]
		m["ew-panel-title--"+name] = pair
	}
	return m
}()

// keptProperty are the inline styles of the page that stay in the e-mail,
// each with the form of its value (no url(), no expressions, no
// positioning that could cover other parts).
var keptProperty = map[string]*regexp.Regexp{
	"text-align":       regexp.MustCompile(`^(left|right|center|justify)$`),
	"vertical-align":   regexp.MustCompile(`^(top|middle|bottom|baseline)$`),
	"color":            cssColor,
	"background-color": cssColor,
	"font-weight":      regexp.MustCompile(`^(normal|bold|[1-9]00)$`),
	"font-style":       regexp.MustCompile(`^(normal|italic)$`),
	"text-decoration":  regexp.MustCompile(`^(none|underline|line-through)$`),
	"border":           regexp.MustCompile(`^[0-9.]+px (solid|dashed|dotted) (#[0-9a-fA-F]{3}|#[0-9a-fA-F]{6}|[a-z]{3,20})$`),
	"width":            regexp.MustCompile(`^[0-9.]+(px|%|em)$`),
}

var cssColor = regexp.MustCompile(`^(#[0-9a-fA-F]{3}|#[0-9a-fA-F]{6}|[a-z]{3,20})$`)

// keptStyles are the safe inline styles of a style attribute of the page.
func keptStyles(style string) string {
	var out []string
	for _, decl := range strings.Split(style, ";") {
		prop, val, ok := strings.Cut(decl, ":")
		if !ok {
			continue
		}
		prop, val = strings.ToLower(strings.TrimSpace(prop)), strings.TrimSpace(val)
		if re, ok := keptProperty[prop]; ok && re.MatchString(val) {
			out = append(out, prop+":"+val)
		}
	}
	return strings.Join(out, ";")
}

// designStyles are the inline styles of an element of the page: those of
// its classes, then its own safe inline styles (the later ones win).
func designStyles(class, style string) string {
	var out []string
	for _, c := range strings.Fields(class) {
		if s, ok := classStyles[c]; ok {
			out = append(out, s)
		}
	}
	if s := keptStyles(style); s != "" {
		out = append(out, s)
	}
	return strings.Join(out, ";")
}

// columnsToTable turns the columns of a page (block "columns": a div
// ew-columns with a div ew-column each) into a table of one row, which
// every mail program shows side by side.
func columnsToTable(n *html.Node) {
	if n.DataAtom != atom.Div || !hasClass(n, "ew-columns") {
		return
	}
	var cols []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.DataAtom == atom.Div && hasClass(c, "ew-column") {
			cols = append(cols, c)
		}
	}
	if len(cols) == 0 {
		return
	}
	width := "width:" + strconv.Itoa(100/len(cols)) + "%"
	tr := &html.Node{Type: html.ElementNode, Data: "tr", DataAtom: atom.Tr}
	for _, c := range cols {
		n.RemoveChild(c)
		c.Data, c.DataAtom = "td", atom.Td
		c.Attr = []html.Attribute{{Key: "valign", Val: "top"}, {Key: layoutMark, Val: width + ";padding:0 10px;vertical-align:top"}}
		tr.AppendChild(c)
	}
	tbody := &html.Node{Type: html.ElementNode, Data: "tbody", DataAtom: atom.Tbody}
	tbody.AppendChild(tr)
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		n.RemoveChild(c) // what is left between the columns: white space
		c = next
	}
	n.Data, n.DataAtom = "table", atom.Table
	n.Attr = []html.Attribute{{Key: "role", Val: "presentation"}, {Key: layoutMark, Val: "width:100%;border-collapse:collapse;margin:0 0 14px"}}
	n.AppendChild(tbody)
}

// asDiv are the elements of sections that mail programs and the cleaning
// of the wiki's e-mails do not know: they become a div with their design
// (a box of the block "panel" is an aside, for example); a summary of a
// block that folds becomes a paragraph in bold.
var asDiv = map[atom.Atom]bool{atom.Aside: true, atom.Section: true, atom.Article: true, atom.Header: true, atom.Footer: true,
	atom.Nav: true, atom.Main: true, atom.Details: true}

// mailElement gives an element a form mail programs know.
func mailElement(n *html.Node) {
	switch {
	case asDiv[n.DataAtom]:
		n.Data, n.DataAtom = "div", atom.Div
	case n.DataAtom == atom.Summary:
		n.Data, n.DataAtom = "p", atom.P
		n.Attr = append(n.Attr, html.Attribute{Key: layoutMark, Val: "margin:0 0 8px;font-weight:700"})
	}
}

// layoutMark carries the style of a table made for the layout (columns):
// its cells get no borders of a data table.
const layoutMark = "data-ew-mail-layout"

// hasClass tells whether the element carries the class.
func hasClass(n *html.Node, class string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, c := range strings.Fields(a.Val) {
				if c == class {
					return true
				}
			}
		}
	}
	return false
}
