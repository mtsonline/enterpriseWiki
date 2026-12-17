package core_comments

// Comments are small pages (decision of the project owner of 17.12.2026):
// the same Markdown, the same blocks, rendered with the rights of the
// person reading. They are fitted into the page: their ids carry the id of
// the comment, their headings sit below the heading of the comments.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

// partAttr marks the text of one comment while all texts of a page are
// rendered together. The sanitizer never lets it into content.
const partAttr = "data-ewcm-part"

// render sets the HTML of the comments for the reader: the comments of
// one page in one pass (mentions looked up once, ids unique), then the
// images as on pages (one query for all).
func (p *Plugin) render(ctx context.Context, list []*Comment) error {
	lang := p.readerLang(ctx)
	byPage := map[int64][]*Comment{}
	var order []int64
	for _, c := range list {
		if c.DeletedAt != nil || c.src == "" {
			continue
		}
		if _, ok := byPage[c.ElementID]; !ok {
			order = append(order, c.ElementID)
		}
		byPage[c.ElementID] = append(byPage[c.ElementID], c)
	}
	var shown []*Comment
	var pieces []string
	for _, el := range order {
		cs := byPage[el]
		var b strings.Builder
		for i, c := range cs {
			fmt.Fprintf(&b, `<div %s="%d">%s</div>`, partAttr, i, core_html.Prepared(c.src, lang))
		}
		rc := content.RenderContext{ElementID: el, CategoryID: cs[0].cat, Lang: lang, Principal: identity.From(ctx), Service: p.host.Content}
		parts, err := splitParts(p.host.Content.RenderMacros(ctx, rc, b.String()), len(cs))
		if err != nil {
			return err
		}
		for i, c := range cs {
			shown = append(shown, c)
			pieces = append(pieces, fitted(parts[i], c.ID, lang))
		}
	}
	pieces = p.host.Content.ShownHTML(ctx, pieces, lang)
	for i, c := range shown {
		c.HTML = pieces[i]
	}
	return nil
}

// splitParts takes the rendered texts of the comments out of their marks.
func splitParts(src string, n int) ([]string, error) {
	ctxNode := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(src), ctxNode)
	if err != nil {
		return nil, err
	}
	parts := make([]string, n)
	seen := 0
	for _, node := range nodes {
		i := -1
		if node.Type == html.ElementNode {
			for _, a := range node.Attr {
				if a.Key == partAttr {
					i, _ = strconv.Atoi(a.Val)
				}
			}
		}
		if i < 0 || i >= n {
			continue
		}
		var b strings.Builder
		for ch := node.FirstChild; ch != nil; ch = ch.NextSibling {
			if err := html.Render(&b, ch); err != nil {
				return nil, err
			}
		}
		parts[i] = b.String()
		seen++
	}
	if seen != n {
		// never show a text in the wrong place
		return nil, fmt.Errorf("comments: %d texts for %d comments", seen, n)
	}
	return parts, nil
}

// refAttrs name ids of the same text.
var refAttrs = map[string]bool{"for": true, "aria-labelledby": true, "aria-describedby": true, "aria-controls": true, "aria-owns": true, "aria-details": true, "headers": true, "list": true}

// commentHeading is the level of a heading in a comment as shown.
var commentHeading = map[string]string{"h1": "h3", "h2": "h4", "h3": "h5", "h4": "h6", "h5": "h6"}

// sourceListNote is shown in a comment in place of a list from a source of
// an extension: the browser asks for such a list by the number of its block
// on the page, which a comment does not have.
var sourceListNote = map[string]string{
	"en": "This list is shown on pages only, not in comments.",
	"de": "Diese Liste erscheint nur auf Seiten, nicht in Kommentaren.",
}

// fitted fits the rendered text of comment id into the page:
//   - every id gets the prefix c<id>- (content.CommentIDPrefix), the links
//     and references of the text go with it: no id of a comment meets an id
//     of the page, of another comment or of the interface;
//   - headings go two levels down (h1 becomes h3, at most h6): the comments
//     are a section with a heading of level 2 (WCAG 1.3.1);
//   - what the browser loads by the number of a block on the page stays as
//     the server rendered it (live views of extensions), is left out (the
//     page navigation of a list: its first page shows) or says that it is
//     for pages (lists from sources). A comment has no such number; the
//     numbers of its blocks are removed, so they never meet those of the
//     page.
func fitted(src string, id int64, lang string) string {
	ctxNode := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(src), ctxNode)
	if err != nil {
		return ""
	}
	prefix := content.CommentIDPrefix(id)
	ids := map[string]bool{}
	var collect func(*html.Node)
	collect = func(n *html.Node) {
		if n.Type == html.ElementNode {
			for _, a := range n.Attr {
				if a.Key == "id" {
					ids[a.Val] = true
				}
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			collect(ch)
		}
	}
	for _, n := range nodes {
		collect(n)
	}
	note, ok := sourceListNote[lang]
	if !ok {
		note = sourceListNote["en"]
	}
	var fix func(*html.Node)
	fix = func(n *html.Node) {
		if n.Type == html.ElementNode {
			n.Attr = slices.DeleteFunc(n.Attr, func(a html.Attribute) bool {
				return a.Key == "data-macro-index" || a.Key == "data-element" || a.Key == "data-island"
			})
			if hasClass(n, "ew-pager") {
				n.Parent.RemoveChild(n)
				return
			}
			if hasClass(n, "ew-source-list") {
				n.Attr = slices.DeleteFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "data-source-list" })
				for n.FirstChild != nil {
					n.RemoveChild(n.FirstChild)
				}
				p := &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P, Attr: []html.Attribute{{Key: "class", Val: "ew-muted"}}}
				p.AppendChild(&html.Node{Type: html.TextNode, Data: note})
				n.AppendChild(p)
				return
			}
			if lower, ok := commentHeading[n.Data]; ok {
				n.Data, n.DataAtom = lower, atom.Lookup([]byte(lower))
			}
			for i, a := range n.Attr {
				switch {
				case a.Key == "id":
					n.Attr[i].Val = prefix + a.Val
				case a.Key == "href" && strings.HasPrefix(a.Val, "#") && ids[a.Val[1:]]:
					n.Attr[i].Val = "#" + prefix + a.Val[1:]
				case refAttrs[a.Key]:
					words := strings.Fields(a.Val)
					for j, w := range words {
						if ids[w] {
							words[j] = prefix + w
						}
					}
					n.Attr[i].Val = strings.Join(words, " ")
				}
			}
		}
		for ch := n.FirstChild; ch != nil; {
			next := ch.NextSibling
			fix(ch)
			ch = next
		}
	}
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	fix(root)
	var b strings.Builder
	for n := root.FirstChild; n != nil; n = n.NextSibling {
		if err := html.Render(&b, n); err != nil {
			return ""
		}
	}
	return b.String()
}

// hasClass reports whether n has the class c.
func hasClass(n *html.Node, c string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" && slices.Contains(strings.Fields(a.Val), c) {
			return true
		}
	}
	return false
}
