package main

import (
	"bytes"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// An issue written as a page of the wiki goes out as HTML e-mail with a
// text part. The host gives the page as cleaned HTML (Content.GetElement);
// the plugin prepares it for mail programs, which know no style sheets of
// the wiki: addresses become absolute (the address of the site), and each
// element gets a few inline styles from a fixed, small table. The host
// cleans the HTML of list mail again when it delivers it.

// mailStyles are the inline styles by element: readable in light and dark
// mail programs (dark text on the white of the message), with room.
var mailStyles = map[atom.Atom]string{
	atom.H1:         "font-size:26px;line-height:1.25;margin:0 0 16px;color:#172b4d",
	atom.H2:         "font-size:21px;line-height:1.3;margin:24px 0 12px;color:#172b4d",
	atom.H3:         "font-size:18px;line-height:1.35;margin:20px 0 10px;color:#172b4d",
	atom.H4:         "font-size:16px;line-height:1.4;margin:16px 0 8px;color:#172b4d",
	atom.P:          "margin:0 0 14px;line-height:1.6",
	atom.Ul:         "margin:0 0 14px;padding-left:24px;line-height:1.6",
	atom.Ol:         "margin:0 0 14px;padding-left:24px;line-height:1.6",
	atom.Blockquote: "margin:0 0 14px;padding:4px 0 4px 14px;border-left:4px solid #c1c7d0;color:#44546f",
	atom.Table:      "border-collapse:collapse;margin:0 0 14px",
	atom.Th:         "border:1px solid #c1c7d0;padding:6px 10px;text-align:left;background:#f4f5f7",
	atom.Td:         "border:1px solid #c1c7d0;padding:6px 10px",
	atom.A:          "color:#0c66e4;text-decoration:underline",
	atom.Img:        "max-width:100%;height:auto",
	atom.Pre:        "background:#f4f5f7;padding:10px;overflow:auto;font-family:monospace",
	atom.Code:       "font-family:monospace",
	atom.Hr:         "border:0;border-top:1px solid #c1c7d0;margin:20px 0",
}

// emailHTML prepares the cleaned HTML of a page for mail programs: the
// addresses absolute with base (the address of the site), inline styles,
// and everything in one column of at most 640 pixels.
func emailHTML(fragment, base string) string {
	base = strings.TrimRight(base, "/")
	nodes, err := html.ParseFragment(strings.NewReader(fragment), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return ""
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			columnsToTable(n)
			mailElement(n)
			var class, style, layout string
			isLayout := false
			kept := n.Attr[:0]
			for _, a := range n.Attr {
				switch {
				case a.Key == "class":
					class = a.Val
					continue
				case a.Key == "style":
					style = a.Val
					continue
				case a.Key == layoutMark:
					layout, isLayout = a.Val, true
					continue
				case a.Key == "id" || strings.HasPrefix(a.Key, "data-"):
					continue
				case (a.Key == "href" || a.Key == "src") && strings.HasPrefix(a.Val, "/") && !strings.HasPrefix(a.Val, "//"):
					a.Val = base + a.Val
				}
				kept = append(kept, a)
			}
			n.Attr = kept
			// the style of the element in a mail program, then the design
			// of the page (its classes and safe inline styles) over it; a
			// table of the layout keeps its own
			var styles []string
			if isLayout {
				styles = append(styles, layout)
			} else if s, ok := mailStyles[n.DataAtom]; ok {
				styles = append(styles, s)
			}
			if s := designStyles(class, style); s != "" {
				styles = append(styles, s)
			}
			if len(styles) > 0 {
				n.Attr = append(n.Attr, html.Attribute{Key: "style", Val: strings.Join(styles, ";")})
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	var b bytes.Buffer
	b.WriteString(`<div style="max-width:640px;margin:0 auto;font-family:Arial,Helvetica,sans-serif;font-size:16px;color:#172b4d;background:#ffffff">`)
	for _, n := range nodes {
		walk(n)
		if err := html.Render(&b, n); err != nil {
			return ""
		}
	}
	b.WriteString(`</div>`)
	return b.String()
}

// htmlText is the text part of an issue: paragraphs and headings as lines
// with a blank line between them, list entries with a dash, links as
// "text (address)" with absolute addresses.
func htmlText(fragment, base string) string {
	base = strings.TrimRight(base, "/")
	nodes, err := html.ParseFragment(strings.NewReader(fragment), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return ""
	}
	var b strings.Builder
	block := func() {
		s := b.String()
		if s != "" && !strings.HasSuffix(s, "\n\n") {
			if strings.HasSuffix(s, "\n") {
				b.WriteString("\n")
			} else {
				b.WriteString("\n\n")
			}
		}
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			t := strings.Join(strings.Fields(n.Data), " ")
			if t == "" {
				return
			}
			if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") && !strings.HasSuffix(s, " ") && (n.Data[0] == ' ' || n.Data[0] == '\n') {
				b.WriteString(" ")
			}
			b.WriteString(t)
			if last := n.Data[len(n.Data)-1]; last == ' ' || last == '\n' {
				b.WriteString(" ")
			}
			return
		case html.ElementNode:
			switch n.DataAtom {
			case atom.Script, atom.Style, atom.Head:
				return
			case atom.Br:
				b.WriteString("\n")
				return
			case atom.Li:
				if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") {
					b.WriteString("\n")
				}
				b.WriteString("- ")
			case atom.P, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Ul, atom.Ol, atom.Blockquote, atom.Table, atom.Pre, atom.Div, atom.Section:
				block()
			case atom.Tr:
				if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") {
					b.WriteString("\n")
				}
			case atom.Td, atom.Th:
				if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") {
					b.WriteString(" | ")
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && n.DataAtom == atom.A {
			for _, a := range n.Attr {
				if a.Key != "href" || a.Val == "" || strings.HasPrefix(a.Val, "#") {
					continue
				}
				href := a.Val
				if strings.HasPrefix(href, "/") && !strings.HasPrefix(href, "//") {
					href = base + href
				}
				b.WriteString(" (" + href + ")")
			}
		}
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.P, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Ul, atom.Ol, atom.Blockquote, atom.Table, atom.Pre:
				block()
			}
		}
	}
	for _, n := range nodes {
		walk(n)
	}
	lines := strings.Split(b.String(), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	out := strings.Join(lines, "\n")
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(out)
}
