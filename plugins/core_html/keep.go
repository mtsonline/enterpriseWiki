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
// adds to links (rel, target), the spelling b/strong, i/em, the two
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

var sameTag = map[string]string{"b": "strong", "i": "em"}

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
