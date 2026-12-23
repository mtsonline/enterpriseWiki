// Package htmltidy brings the HTML the converters write into the form the
// wiki stores without a change. Editors of other systems leave marks that
// mean nothing or have no form in Markdown, the form of pages in the wiki:
// wrappers without attributes, formatting cut into pieces, line breaks
// inside the formatting, blocks inside inline elements. What is shown
// stays the same; nothing that carries content is removed.
package htmltidy

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Fragment returns src in the tidy form. src that cannot be read is
// returned as it is (the check of the wiki names it then).
func Fragment(src string) string {
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(src), body)
	if err != nil {
		return src
	}
	for _, n := range nodes {
		body.AppendChild(n)
	}
	// each step can make work for the ones before it (a wrapper removed
	// brings two pieces of formatting together), so they repeat until the
	// tree is stable; the bound only guards against a mistake
	for range 8 {
		changed := unwrapBare(body)
		changed = preBreaks(body) || changed
		changed = nestedMarks(body) || changed
		changed = bareDivs(body) || changed
		changed = emptyParagraphs(body) || changed
		changed = blankParagraphs(body) || changed
		changed = looseLists(body) || changed
		changed = liftBlocks(body) || changed
		changed = breaksOut(body) || changed
		changed = joinRuns(body) || changed
		changed = orderMarks(body) || changed
		if !changed {
			break
		}
	}
	var b strings.Builder
	for n := body.FirstChild; n != nil; n = n.NextSibling {
		if html.Render(&b, n) != nil {
			return src
		}
	}
	return b.String()
}

// marks are the inline formatting elements; the value is the name the
// two spellings share.
var marks = map[atom.Atom]atom.Atom{
	atom.Strong: atom.Strong, atom.B: atom.Strong, atom.Em: atom.Em, atom.I: atom.Em,
	atom.Del: atom.Del, atom.S: atom.Del, atom.Strike: atom.Del,
	atom.U: atom.U, atom.Sub: atom.Sub, atom.Sup: atom.Sup,
}

// mark is the kind of formatting of n, or 0: an element of marks without
// attributes (one with attributes carries more than the formatting).
func mark(n *html.Node) atom.Atom {
	if n == nil || n.Type != html.ElementNode || len(n.Attr) != 0 {
		return 0
	}
	return marks[n.DataAtom]
}

func isBlock(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch n.DataAtom {
	case atom.P, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Ul, atom.Ol, atom.Blockquote,
		atom.Pre, atom.Hr, atom.Table, atom.Div, atom.Figure, atom.Section, atom.Article, atom.Details, atom.Dl:
		return true
	}
	return false
}

// inPre reports whether n stands inside preformatted text, which stays
// untouched.
func inPre(n *html.Node) bool {
	for x := n; x != nil; x = x.Parent {
		if x.Type == html.ElementNode && x.DataAtom == atom.Pre {
			return true
		}
	}
	return false
}

// walk calls f for every element below n, children first. f may change
// the element it gets and what is below it.
func walk(n *html.Node, f func(*html.Node)) {
	for ch := n.FirstChild; ch != nil; {
		next := ch.NextSibling
		if ch.Type == html.ElementNode {
			walk(ch, f)
			f(ch)
		}
		ch = next
	}
}

// replaceByChildren puts the children of n in its place.
func replaceByChildren(n *html.Node) {
	p := n.Parent
	for ch := n.FirstChild; ch != nil; ch = n.FirstChild {
		n.RemoveChild(ch)
		p.InsertBefore(ch, n)
	}
	p.RemoveChild(n)
}

// unwrapBare removes span and font elements without attributes: they
// carry nothing.
func unwrapBare(root *html.Node) bool {
	changed := false
	walk(root, func(n *html.Node) {
		if (n.DataAtom == atom.Span || n.DataAtom == atom.Font) && len(n.Attr) == 0 && !inPre(n) {
			replaceByChildren(n)
			changed = true
		}
	})
	return changed
}

// preBreaks writes the line breaks of preformatted text as newlines, the
// form a code block has: its content is text, and an element in it would
// be dropped with the line break it stands for.
func preBreaks(root *html.Node) bool {
	changed := false
	walk(root, func(n *html.Node) {
		if n.DataAtom == atom.Br && n.Parent != nil && inPre(n) {
			n.Parent.InsertBefore(&html.Node{Type: html.TextNode, Data: "\n"}, n)
			n.Parent.RemoveChild(n)
			changed = true
		}
	})
	return changed
}

// nestedMarks removes formatting inside the same formatting (bold inside
// bold): it shows nothing more.
func nestedMarks(root *html.Node) bool {
	changed := false
	walk(root, func(n *html.Node) {
		m := mark(n)
		if m == 0 || inPre(n) {
			return
		}
		for x := n.Parent; x != nil && !isBlock(x); x = x.Parent {
			if mark(x) == m {
				replaceByChildren(n)
				changed = true
				return
			}
		}
	})
	return changed
}

// bareDivs removes div elements without attributes. The text of such a
// div is a block of its own (two of them are two lines, not one), so text
// directly in it becomes a paragraph first.
func bareDivs(root *html.Node) bool {
	changed := false
	walk(root, func(n *html.Node) {
		if n.DataAtom != atom.Div || len(n.Attr) != 0 || inPre(n) {
			return
		}
		var run *html.Node
		for ch := n.FirstChild; ch != nil; {
			next := ch.NextSibling
			switch {
			case isBlock(ch):
				run = nil
			case run == nil && ch.Type == html.TextNode && strings.TrimSpace(ch.Data) == "":
				// spaces between blocks
			default:
				if run == nil {
					run = &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P}
					n.InsertBefore(run, ch)
				}
				n.RemoveChild(ch)
				run.AppendChild(ch)
			}
			ch = next
		}
		replaceByChildren(n)
		changed = true
	})
	return changed
}

// emptyParagraphs removes paragraphs without attributes and content:
// they show nothing.
func emptyParagraphs(root *html.Node) bool {
	changed := false
	walk(root, func(n *html.Node) {
		if n.DataAtom == atom.P && len(n.Attr) == 0 && n.FirstChild == nil && n.Parent != nil {
			n.Parent.RemoveChild(n)
			changed = true
		}
	})
	return changed
}

// blankParagraphs writes a paragraph that holds nothing but spaces that
// do not break (the empty line of some editors, "<p>&nbsp;</p>") as a
// paragraph with a line break: the same empty line in the form the wiki
// keeps. As Markdown such a paragraph would vanish, and two lists it
// stood between would become one.
func blankParagraphs(root *html.Node) bool {
	changed := false
	walk(root, func(n *html.Node) {
		if n.DataAtom != atom.P || len(n.Attr) != 0 || n.FirstChild == nil {
			return
		}
		nbsp := false
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.TextNode {
				return
			}
			for _, r := range ch.Data {
				switch r {
				case '\u00a0':
					nbsp = true
				case ' ', '\t', '\n', '\r':
				default:
					return
				}
			}
		}
		if !nbsp {
			return // white space only: the wiki drops it like an empty paragraph
		}
		for n.FirstChild != nil {
			n.RemoveChild(n.FirstChild)
		}
		n.AppendChild(&html.Node{Type: html.ElementNode, Data: "br", DataAtom: atom.Br})
		changed = true
	})
	return changed
}

// looseLists puts what stands directly in a list without being an item (a
// list inside a list, as some editors write a deeper level) into the item
// before it, or into an item of its own: the form HTML asks for, and the
// only one Markdown has.
func looseLists(root *html.Node) bool {
	changed := false
	walk(root, func(n *html.Node) {
		if n.DataAtom != atom.Ul && n.DataAtom != atom.Ol {
			return
		}
		for ch := n.FirstChild; ch != nil; {
			next := ch.NextSibling
			if ch.Type == html.ElementNode && ch.DataAtom != atom.Li {
				item := ch.PrevSibling
				for item != nil && item.Type != html.ElementNode {
					item = item.PrevSibling
				}
				if item == nil || item.DataAtom != atom.Li {
					item = &html.Node{Type: html.ElementNode, Data: "li", DataAtom: atom.Li}
					n.InsertBefore(item, ch)
				}
				n.RemoveChild(ch)
				item.AppendChild(ch)
				changed = true
			}
			ch = next
		}
	})
	return changed
}

// liftBlocks takes blocks out of formatting: <strong>a<div>…</div>b</strong>
// becomes <strong>a</strong><div>…</div><strong>b</strong>. HTML does not
// allow a block there, and Markdown has no form for it; the formatting has
// no effect on a block of the wiki.
func liftBlocks(root *html.Node) bool {
	changed := false
	walk(root, func(n *html.Node) {
		if mark(n) == 0 || n.Parent == nil || inPre(n) {
			return
		}
		for {
			var block *html.Node
			for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
				if isBlock(ch) {
					block = ch
					break
				}
			}
			if block == nil {
				break
			}
			changed = true
			// what stands before the block stays in a piece of its own
			if block.PrevSibling != nil {
				head := &html.Node{Type: html.ElementNode, Data: n.Data, DataAtom: n.DataAtom}
				for ch := n.FirstChild; ch != block; ch = n.FirstChild {
					n.RemoveChild(ch)
					head.AppendChild(ch)
				}
				n.Parent.InsertBefore(head, n)
			}
			n.RemoveChild(block)
			n.Parent.InsertBefore(block, n)
		}
		if n.FirstChild == nil {
			n.Parent.RemoveChild(n)
		}
	})
	return changed
}

// breaksOut moves line breaks at the start and the end of formatting out
// of it (<strong>a<br></strong> becomes <strong>a</strong><br>) and
// removes formatting that holds nothing but line breaks and spaces: a
// line break looks the same bold or not.
func breaksOut(root *html.Node) bool {
	changed := false
	isBreak := func(x *html.Node) bool { return x != nil && x.Type == html.ElementNode && x.DataAtom == atom.Br }
	walk(root, func(n *html.Node) {
		if mark(n) == 0 || n.Parent == nil || inPre(n) {
			return
		}
		blank := func(x *html.Node) bool { return x != nil && x.Type == html.TextNode && strings.TrimSpace(x.Data) == "" }
		// spaces before a line break at the edge go out with it
		for isBreak(n.FirstChild) || blank(n.FirstChild) && isBreak(n.FirstChild.NextSibling) {
			x := n.FirstChild
			n.RemoveChild(x)
			n.Parent.InsertBefore(x, n)
			changed = true
		}
		for isBreak(n.LastChild) || blank(n.LastChild) && isBreak(n.LastChild.PrevSibling) {
			x := n.LastChild
			n.RemoveChild(x)
			n.Parent.InsertBefore(x, n.NextSibling)
			changed = true
		}
		empty := true
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.TextNode || strings.TrimSpace(ch.Data) != "" {
				empty = false
			}
		}
		if empty {
			// spaces stay (they may part two words), the formatting goes
			replaceByChildren(n)
			changed = true
		}
	})
	return changed
}

// joinRuns joins formatting that follows itself with nothing between
// (<strong>Tit</strong><strong>le</strong>) into one element.
func joinRuns(root *html.Node) bool {
	changed := false
	walk(root, func(n *html.Node) {
		if mark(n) == 0 || inPre(n) {
			return
		}
		for mark(n.NextSibling) == mark(n) {
			next := n.NextSibling
			for ch := next.FirstChild; ch != nil; ch = next.FirstChild {
				next.RemoveChild(ch)
				n.AppendChild(ch)
			}
			next.Parent.RemoveChild(next)
			changed = true
		}
	})
	return changed
}

// orderMarks writes bold that holds nothing but italic as italic that
// holds bold, the one order Markdown has for the two ("***text***").
func orderMarks(root *html.Node) bool {
	changed := false
	walk(root, func(n *html.Node) {
		in := n.FirstChild
		if mark(n) != atom.Strong || in == nil || in != n.LastChild || mark(in) != atom.Em || inPre(n) {
			return
		}
		n.Data, n.DataAtom, in.Data, in.DataAtom = in.Data, in.DataAtom, n.Data, n.DataAtom
		changed = true
	})
	return changed
}
