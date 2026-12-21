package core_html

// The import refuses a body that storing would change (konzept-import-
// datei.md, section 5): pages are stored as Markdown, so an HTML body is
// cleaned and converted. CheckKept compares the content before and after
// both steps; a difference is a loss and is named, never made quietly.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/markdown"
)

var _ content.KeepChecker = (*Type)(nil)

// CheckKept implements content.KeepChecker: it reports what the cleaning
// removes from the body, or what the conversion to Markdown changes.
func (t *Type) CheckKept(raw json.RawMessage) error {
	b, err := Decode(raw)
	if err != nil {
		return err
	}
	if b.Format == "markdown" {
		out, err := markdown.ToHTML(b.Source)
		if err != nil {
			return err
		}
		return differs("the cleaning removes", out, policy.Sanitize(out))
	}
	clean := policy.Sanitize(b.Source)
	if err := differs("the cleaning removes", b.Source, clean); err != nil {
		return err
	}
	back, err := markdown.ToHTML(keptMarkdown(clean))
	if err != nil {
		return err
	}
	return differs("the conversion to Markdown changes", clean, policy.Sanitize(back))
}

// keptMarkdown converts cleaned HTML to Markdown. Where the Markdown of a
// block would not show the same as the block (a form the conversion does
// not know), the block stays HTML: storing never changes content. Most
// pages convert as a whole; only when the whole differs is each block
// checked.
func keptMarkdown(clean string) string {
	same := func(src, md string) bool {
		back, err := markdown.ToHTML(md)
		return err == nil && differs("", src, policy.Sanitize(back)) == nil
	}
	if md := markdown.FromHTML(clean); same(clean, md) {
		return md
	}
	return markdown.FromHTMLKept(clean, same)
}

// differs compares two HTML fragments by their content and names the
// first difference with a little of the text around it.
func differs(what, before, after string) error {
	a, ids, err := canonical(before, nil)
	if err != nil {
		return err
	}
	// an anchor the title makes where the content had none is no change
	b, _, err := canonical(after, ids)
	if err != nil {
		return err
	}
	if a == b {
		return nil
	}
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	cut := func(s string) string {
		from, to := max(0, i-30), min(len(s), i+50)
		return strings.ToValidUTF8(s[from:to], "")
	}
	return fmt.Errorf("%s: %q becomes %q", what, cut(a), cut(b))
}

// canonical writes a fragment so that only content counts: whitespace
// between blocks, the order of attributes, the attributes the cleaning
// adds to links (rel, target), the spelling b/strong, i/em, s/del, the two
// forms of task lists and code blocks (as the editor writes them and as
// Markdown renders them) and the parameters of a block as texts (a
// value that is no text is kept as its JSON text) are equal.
func canonical(s string, keepIDs []string) (string, []string, error) {
	nodes, err := html.ParseFragment(strings.NewReader(s), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return "", nil, err
	}
	c := &canon{keepIDs: keepIDs}
	root := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	// formatting that follows itself is one (Markdown has only this form)
	markdown.JoinRuns(root)
	// spaces at the edges of formatting stand outside it (so Markdown
	// writes them; "<b> bold</b>" shows what " <b>bold</b>" shows)
	edgeSpacesOut(root)
	unwrapBare(root)
	wrapLoose(root)
	for n := root.FirstChild; n != nil; n = n.NextSibling {
		c.write(n, false)
	}
	return strings.TrimSpace(c.w.String()), c.ids, nil
}

// canon writes one fragment. ids are the anchors of its headings in
// order ("" for none); with keepIDs, the anchor of the i-th heading is
// left out where keepIDs[i] is "" (made from the title, not lost).
// box is the box of a task that waits for the paragraph of its item.
type canon struct {
	w       strings.Builder
	ids     []string
	keepIDs []string
	box     string
}

// firstElementOf is the first element below n.
func firstElementOf(n *html.Node) *html.Node {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode {
			return ch
		}
	}
	return nil
}

// leadsItem reports whether no text stands before p in its item.
func leadsItem(p *html.Node) bool {
	for s := p.PrevSibling; s != nil; s = s.PrevSibling {
		if s.Type == html.TextNode && strings.TrimSpace(s.Data) != "" {
			return false
		}
	}
	return true
}

// onlyChild reports whether n is the only element below its parent, with
// no text beside it: a paragraph there is the same as its text (Markdown
// makes a paragraph of the text of a block).
func onlyChild(n *html.Node) bool {
	for s := n.Parent.FirstChild; s != nil; s = s.NextSibling {
		if s == n || s.Type == html.ElementNode && emptyParagraph(s) {
			continue // an empty paragraph shows nothing
		}
		if s.Type == html.ElementNode || s.Type == html.TextNode && strings.TrimSpace(s.Data) != "" {
			return false
		}
	}
	return true
}

// emptyParagraph reports whether n is a paragraph without attributes,
// text and elements.
func emptyParagraph(n *html.Node) bool {
	return n.Data == "p" && len(n.Attr) == 0 && strings.TrimSpace(textOf(n)) == "" && !hasElement(n)
}

var sameTag = map[string]string{"b": "strong", "i": "em", "s": "del", "strike": "del"}

func (c *canon) write(n *html.Node, pre bool) {
	w := &c.w
	switch n.Type {
	case html.TextNode:
		text := n.Data
		if !pre {
			text = strings.Join(strings.Fields(text), " ")
			if text == "" {
				return
			}
		} else if n.NextSibling == nil {
			text = strings.TrimRight(text, "\n")
		}
		w.WriteString(html.EscapeString(text))
	case html.ElementNode:
		tag := n.Data
		if s, ok := sameTag[tag]; ok {
			tag = s
		}
		// an empty paragraph shows nothing
		if emptyParagraph(n) {
			return
		}
		// what carries nothing: a div without attributes, the code inside a
		// code block, a paragraph that is all its parent holds
		// thead and tbody: the heading row of a table is its first row of
		// heading cells, wherever it stands
		if (tag == "div" || tag == "span" || tag == "thead" || tag == "tbody") && len(n.Attr) == 0 || tag == "code" && pre || tag == "p" && len(n.Attr) == 0 && onlyChild(n) {
			for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
				c.write(ch, pre)
			}
			return
		}
		heading := len(tag) == 2 && tag[0] == 'h' && tag[1] >= '1' && tag[1] <= '6'
		if heading {
			id, _ := attrOf(n, "id")
			c.ids = append(c.ids, id)
		}
		attrs := make([]string, 0, len(n.Attr))
		label := ""
		for _, a := range n.Attr {
			switch {
			case heading && a.Key == "id" && c.keepIDs != nil && len(c.ids) <= len(c.keepIDs) && c.keepIDs[len(c.ids)-1] == "",
				a.Key == "data-params" && strings.TrimSpace(a.Val) == "{}",
				tag == "a" && (a.Key == "rel" || a.Key == "target"),
				tag == "ul" && a.Key == "data-type" && a.Val == "taskList",
				tag == "li" && a.Key == "data-checked",
				tag == "pre" && (a.Key == "data-lang" || a.Key == "data-lines"),
				tag == "code" && a.Key == "class" && pre && strings.HasPrefix(a.Val, "language-"):
				continue
			}
			val := a.Val
			if a.Key == "data-params" {
				val = canonicalParams(val)
				if tag == "span" && n.FirstChild == nil {
					// the text of an inline block as a parameter is its label
					val, label = labelOf(val)
				}
			}
			attrs = append(attrs, a.Key+"="+html.EscapeString(val))
		}
		if tag == "pre" {
			attrs = append(attrs, "code="+html.EscapeString(codeInfo(n)))
		}
		slices.Sort(attrs)
		w.WriteString("<" + tag)
		for _, a := range attrs {
			w.WriteString(" " + a)
		}
		w.WriteString(">")
		box := ""
		if tag == "li" {
			// a task as the editor writes it: the box Markdown renders
			switch v, _ := attrOf(n, "data-checked"); v {
			case "true":
				box = "<input checked= disabled= type=checkbox></input>"
			case "false":
				box = "<input disabled= type=checkbox></input>"
			}
		}
		if tag == "p" && c.box != "" {
			// the text of the task is a paragraph: the box stands in it
			box, c.box = c.box, ""
		}
		if first := firstElementOf(n); box != "" && tag == "li" && first != nil && first.Data == "p" && !onlyChild(first) && leadsItem(first) {
			c.box, box = box, ""
		}
		w.WriteString(box)
		w.WriteString(html.EscapeString(label))
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			c.write(ch, pre || tag == "pre")
		}
		w.WriteString("</" + tag + ">")
	}
}

// attrOf is the value of an attribute.
func attrOf(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

// codeInfo is the language and the line numbers of a code block in one
// form: "go lines" from data-lang (the editor) or from the class of the
// code and data-lines (rendered Markdown).
func codeInfo(pre *html.Node) string {
	if v, ok := attrOf(pre, "data-lang"); ok && strings.TrimSpace(v) != "" {
		return strings.Join(strings.Fields(v), " ")
	}
	info := ""
	for c := pre.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "code" {
			if v, _ := attrOf(c, "class"); strings.HasPrefix(v, "language-") {
				info = strings.TrimPrefix(v, "language-")
			}
		}
	}
	if _, ok := attrOf(pre, "data-lines"); ok && info != "" {
		info += " lines"
	}
	return info
}

// canonicalParams writes the parameters of a block as texts, sorted: a
// value that is no text becomes its JSON text, as Markdown keeps it.
func canonicalParams(s string) string {
	var raw map[string]json.RawMessage
	if json.Unmarshal([]byte(s), &raw) != nil {
		return s
	}
	out := map[string]string{}
	for k, v := range raw {
		var text string
		if json.Unmarshal(v, &text) == nil {
			out[k] = text
			continue
		}
		var c bytes.Buffer
		if json.Compact(&c, v) != nil {
			return s
		}
		out[k] = c.String()
	}
	b, err := json.Marshal(out)
	if err != nil {
		return s
	}
	return string(b)
}

// labelOf takes the parameter text out of the canonical parameters of an
// inline block: Markdown writes it as the label (:name[text]{…}).
func labelOf(params string) (string, string) {
	var p map[string]string
	if json.Unmarshal([]byte(params), &p) != nil || p["text"] == "" {
		return params, ""
	}
	label := p["text"]
	delete(p, "text")
	b, err := json.Marshal(p)
	if err != nil {
		return params, ""
	}
	return string(b), label
}

// blockTags are the elements that stand as blocks of their own.
var blockTags = map[string]bool{"p": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"ul": true, "ol": true, "blockquote": true, "pre": true, "hr": true, "table": true, "div": true, "figure": true,
	"section": true, "article": true, "details": true, "dl": true}

// wrapLoose puts text and inline elements that stand between blocks into
// a paragraph, as Markdown does with them (outside code blocks).
func wrapLoose(n *html.Node) {
	if n.Type != html.ElementNode || n.Data == "pre" {
		return
	}
	blocks, loose := false, false
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		switch {
		case ch.Type == html.ElementNode && blockTags[ch.Data]:
			blocks = true
		case ch.Type == html.ElementNode, ch.Type == html.TextNode && strings.TrimSpace(ch.Data) != "":
			loose = true
		}
	}
	if blocks && loose {
		wrapRuns(n)
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		wrapLoose(ch)
	}
}

// wrapRuns makes a paragraph of each run of text and inline elements
// directly below n.
func wrapRuns(n *html.Node) {
	var run *html.Node
	for ch := n.FirstChild; ch != nil; {
		next := ch.NextSibling
		if ch.Type == html.ElementNode && blockTags[ch.Data] {
			run = nil
		} else if ch.Type == html.ElementNode || ch.Type == html.TextNode {
			if run == nil {
				if ch.Type == html.TextNode && strings.TrimSpace(ch.Data) == "" {
					ch = next
					continue
				}
				run = &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P}
				n.InsertBefore(run, ch)
			}
			n.RemoveChild(ch)
			run.AppendChild(ch)
		}
		ch = next
	}
}

// textOf is the text below n.
func textOf(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		b.WriteString(textOf(ch))
	}
	return b.String()
}

// hasElement reports whether an element stands below n.
func hasElement(n *html.Node) bool {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode {
			return true
		}
	}
	return false
}

// unwrapBare puts the children of every div without attributes in its
// place: such a div carries nothing (Markdown keeps only its content).
func unwrapBare(n *html.Node) {
	for ch := n.FirstChild; ch != nil; {
		next := ch.NextSibling
		unwrapBare(ch)
		if ch.Type == html.ElementNode && ch.Data == "div" && len(ch.Attr) == 0 {
			// the text of a div is a block of its own: two such divs are
			// two paragraphs, as the conversion writes them
			wrapRuns(ch)
			for k := ch.FirstChild; k != nil; {
				kn := k.NextSibling
				ch.RemoveChild(k)
				n.InsertBefore(k, ch)
				k = kn
			}
			n.RemoveChild(ch)
		}
		ch = next
	}
}

// markTags are the inline formatting whose edge spaces edgeSpacesOut moves.
var markTags = map[string]bool{"strong": true, "b": true, "em": true, "i": true, "del": true, "s": true, "strike": true, "u": true}

// edgeSpacesOut moves the spaces (also no-break spaces) at the start and
// the end of inline formatting in front of and behind it.
func edgeSpacesOut(n *html.Node) {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		edgeSpacesOut(ch)
		if ch.Type != html.ElementNode || !markTags[ch.Data] {
			continue
		}
		if f := ch.FirstChild; f != nil && f.Type == html.TextNode {
			if t := strings.TrimLeft(f.Data, " \u00a0"); len(t) < len(f.Data) {
				n.InsertBefore(&html.Node{Type: html.TextNode, Data: f.Data[:len(f.Data)-len(t)]}, ch)
				f.Data = t
			}
		}
		if l := ch.LastChild; l != nil && l.Type == html.TextNode {
			if t := strings.TrimRight(l.Data, " \u00a0"); len(t) < len(l.Data) {
				after := &html.Node{Type: html.TextNode, Data: l.Data[len(t):]}
				if ch.NextSibling != nil {
					n.InsertBefore(after, ch.NextSibling)
				} else {
					n.AppendChild(after)
				}
				l.Data = t
				ch = after
			}
		}
	}
}
