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
	back, err := markdown.ToHTML(markdown.FromHTML(clean))
	if err != nil {
		return err
	}
	return differs("the conversion to Markdown changes", clean, policy.Sanitize(back))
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
type canon struct {
	w       strings.Builder
	ids     []string
	keepIDs []string
}

// onlyChild reports whether n is the only element below its parent, with
// no text beside it: a paragraph there is the same as its text (Markdown
// makes a paragraph of the text of a block).
func onlyChild(n *html.Node) bool {
	for s := n.Parent.FirstChild; s != nil; s = s.NextSibling {
		if s != n && (s.Type == html.ElementNode || s.Type == html.TextNode && strings.TrimSpace(s.Data) != "") {
			return false
		}
	}
	return true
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
		if tag == "p" && len(n.Attr) == 0 && strings.TrimSpace(textOf(n)) == "" && !hasElement(n) {
			return
		}
		// what carries nothing: a div without attributes, the code inside a
		// code block, a paragraph that is all its parent holds
		if tag == "div" && len(n.Attr) == 0 || tag == "code" && pre || tag == "p" && len(n.Attr) == 0 && onlyChild(n) {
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
		if tag == "li" {
			// a task as the editor writes it: the box Markdown renders
			switch v, _ := attrOf(n, "data-checked"); v {
			case "true":
				w.WriteString("<input checked= disabled= type=checkbox></input>")
			case "false":
				w.WriteString("<input disabled= type=checkbox></input>")
			}
		}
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
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		wrapLoose(ch)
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

// CommentMarkdown converts the HTML of a comment (the import) to the
// Markdown comments are stored in. err names what the cleaning of
// comments or the conversion would remove or change; the Markdown is still
// returned (the caller counts the loss).
func CommentMarkdown(src string) (string, error) {
	clean := commentPolicy.Sanitize(src)
	md := markdown.FromHTML(clean)
	if err := differs("the cleaning of comments removes", src, clean); err != nil {
		return md, err
	}
	return md, differs("the conversion to Markdown changes", clean, CommentSanitized(md))
}

// CheckCommentKept checks that the cleaning of comments keeps everything
// the Markdown of a comment says (the import checks a comment with it).
func CheckCommentKept(src string) error {
	out, err := markdown.CommentToHTML(src)
	if err != nil {
		return err
	}
	return differs("the cleaning of comments removes", out, commentPolicy.Sanitize(out))
}
