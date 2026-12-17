package core_html

// The import refuses a body that storing would change (konzept-import-
// datei.md, section 5): pages are stored as Markdown, so an HTML body is
// cleaned and converted. CheckKept compares the content before and after
// both steps; a difference is a loss and is named, never made quietly.

import (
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
	a, err := canonical(before)
	if err != nil {
		return err
	}
	b, err := canonical(after)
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
// adds to links (rel, target) and the spelling b/strong, i/em are equal.
func canonical(s string) (string, error) {
	nodes, err := html.ParseFragment(strings.NewReader(s), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return "", err
	}
	var w strings.Builder
	for _, n := range nodes {
		writeCanonical(&w, n, false)
	}
	return strings.TrimSpace(w.String()), nil
}

var sameTag = map[string]string{"b": "strong", "i": "em"}

func writeCanonical(w *strings.Builder, n *html.Node, pre bool) {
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
		attrs := make([]string, 0, len(n.Attr))
		for _, a := range n.Attr {
			if tag == "a" && (a.Key == "rel" || a.Key == "target") {
				continue
			}
			attrs = append(attrs, a.Key+"="+html.EscapeString(a.Val))
		}
		slices.Sort(attrs)
		w.WriteString("<" + tag)
		for _, a := range attrs {
			w.WriteString(" " + a)
		}
		w.WriteString(">")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			writeCanonical(w, c, pre || tag == "pre")
		}
		w.WriteString("</" + tag + ">")
	}
}
