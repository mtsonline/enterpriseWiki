package markdown

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	gast "github.com/yuin/goldmark/v2/ast"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// FromHTML converts (sanitized) HTML of the old editor to Markdown with
// macro directives. What Markdown cannot express (merged table cells,
// underline, figures with captions ...) stays as inline HTML, which GFM
// allows and the renderer sanitizes.
func FromHTML(src string) string {
	return FromHTMLKept(src, nil)
}

// FromHTMLKept converts like FromHTML and makes sure nothing changes on
// the way: same gets each block at the top of the fragment as HTML and as
// the Markdown written for it and reports whether the Markdown shows the
// same. A block for which it does not stays HTML as a whole. So a form
// this conversion does not know yet costs the form of one block, never
// its content. With same == nil nothing is checked.
func FromHTMLKept(src string, same func(html, md string) bool) string {
	nodes, err := html.ParseFragment(strings.NewReader(src), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return src
	}
	c := &conv{same: same}
	root := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	JoinRuns(root)
	c.root = root
	out := strings.TrimSpace(collapseBlank.ReplaceAllString(c.blocks(root, 3), "\n\n")) + "\n"
	return c.anchors(keptLineRe.ReplaceAllString(out, ""))
}

var collapseBlank = regexp.MustCompile(`\n{3,}`)

// keptLine stands on every empty line of a code block until the empty
// lines between blocks are collapsed: two empty lines in code are two
// empty lines, and code is never changed. The mark starts with a
// character that cannot come from a page (the HTML parser replaces it)
// and differs from the marks of the anchors ("\x00h…").
const keptLine = "\x00L"

// keptLineRe matches the mark with the indentation a list put before it:
// an empty line has no spaces at its end.
var keptLineRe = regexp.MustCompile("[ \t]*" + keptLine)

// conv converts one fragment. ids are the anchors of the headings written
// as Markdown, in their order, each behind a mark in the text until
// anchors decides which ones need {#anchor}.
//
// otherMarker tells list to write the other marker ("*" for "-", "1)" for
// "1."): a list that follows a list of the same kind is a list of its own
// only then, with one marker Markdown reads the two as one list.
//
// same and root are those of FromHTMLKept: the check of each block at the
// top of the fragment.
type conv struct {
	ids         []string
	otherMarker bool
	same        func(html, md string) bool
	root        *html.Node
}

// kept returns md, the Markdown written for nodes, or the nodes as HTML
// when the check of FromHTMLKept says that md does not show the same.
func (c *conv) kept(n *html.Node, md string, nodes ...*html.Node) string {
	// checked: the blocks at the top and the blocks directly in a block of
	// the wiki (a panel, a grid), so one of them stays HTML, not the whole
	if c.same == nil || n != c.root && (n.DataAtom != atom.Div || attr(n, "data-macro") == "") {
		return md
	}
	var src strings.Builder
	for _, x := range nodes {
		_ = html.Render(&src, x)
	}
	// the anchors are decided at the end (anchors); the check sees each
	// heading with its own
	shown := headingMarkRe.ReplaceAllStringFunc(md, func(m string) string {
		i, _ := strconv.Atoi(m[2 : len(m)-1])
		if i < len(c.ids) && c.ids[i] != "" {
			return " {#" + c.ids[i] + "}"
		}
		return ""
	})
	if c.same(src.String(), shown) {
		return md
	}
	raw := src.String()
	if len(nodes) > 0 && !isBlock(nodes[0]) {
		raw = "<p>" + raw + "</p>"
	}
	return noEmptyLines(raw) + "\n\n"
}

var emptyLine = regexp.MustCompile(`\n([ \t]*)\n`)

// headingMark stands at the end of the n-th heading until anchors.
func headingMark(n int) string { return "\x00h" + strconv.Itoa(n) + "\x00" }

var headingMarkRe = regexp.MustCompile("\x00h([0-9]+)\x00")

// anchors writes {#anchor} to the headings whose own anchor differs from
// the one Markdown would make from the title, so links to it keep
// working; headings without an own anchor get none. An anchor written can
// change the ones made later (a second "title" becomes "title-1"), so this
// repeats until every heading has its anchor.
func (c *conv) anchors(md string) string {
	own := make([]bool, len(c.ids))
	write := func() string {
		return headingMarkRe.ReplaceAllStringFunc(md, func(m string) string {
			i, _ := strconv.Atoi(m[2 : len(m)-1])
			if i < len(own) && own[i] {
				return " {#" + c.ids[i] + "}"
			}
			return ""
		})
	}
	for range len(c.ids) + 1 {
		out := write()
		got := headingIDs(out)
		if len(got) != len(c.ids) {
			// headings the conversion did not keep apart: write every own one
			for i, id := range c.ids {
				own[i] = id != ""
			}
			return write()
		}
		changed := false
		for i, id := range c.ids {
			if id != "" && got[i] != id && !own[i] {
				own[i], changed = true, true
			}
		}
		if !changed {
			return out
		}
	}
	return write()
}

// headingIDs are the anchors of the headings of md, in their order.
func headingIDs(md string) []string {
	b := []byte(md)
	var ids []string
	_ = gast.Walk(mdParser.Parse(b), func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		if h, ok := n.(*gast.Heading); ok && entering {
			id, _ := h.Attribute("id")
			ids = append(ids, string(id.Bytes(b)))
		}
		return gast.WalkContinue, nil
	})
	return ids
}

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val
		}
	}
	return ""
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

// blocks converts the children of n to block Markdown. colons is the fence
// length for macros at this level (outer macros get more).
func (c *conv) blocks(n *html.Node, colons int) string {
	var b strings.Builder
	var inline []*html.Node
	flush := func() {
		if len(inline) == 0 {
			return
		}
		txt := lastBreaks(strings.TrimSpace(c.inlines(inline)))
		if txt != "" {
			b.WriteString(c.kept(n, txt+"\n\n", inline...))
		}
		inline = nil
	}
	var before *html.Node // the list written last, with nothing after it
	other := false
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if !isBlock(ch) {
			if ch.Type != html.TextNode || strings.TrimSpace(ch.Data) != "" {
				before = nil
			}
			inline = append(inline, ch)
			continue
		}
		flush()
		isList := ch.DataAtom == atom.Ul || ch.DataAtom == atom.Ol
		other = isList && before != nil && before.DataAtom == ch.DataAtom && !other
		c.otherMarker = other
		b.WriteString(c.kept(n, c.block(ch, colons), ch))
		before = nil
		if isList {
			before = ch
		}
	}
	flush()
	return b.String()
}

func (c *conv) block(n *html.Node, colons int) string {
	if !expressible(n) {
		// an attribute Markdown has no form for: kept as HTML, never lost
		return rawHTML(n) + "\n\n"
	}
	switch n.DataAtom {
	case atom.P:
		t := lastBreaks(strings.TrimSpace(c.inlines(children(n))))
		if t == "" {
			return ""
		}
		if strings.HasPrefix(t, "<") {
			// a line that begins with HTML is an HTML block in Markdown,
			// not a paragraph: the paragraph stays HTML as a whole
			return rawHTML(n) + "\n\n"
		}
		return t + "\n\n"
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		lvl := int(n.Data[1] - '0')
		title := strings.TrimSpace(strings.ReplaceAll(oneLine(c.inlines(children(n))), "\n", " "))
		// a title that ends like an anchor stays text
		if m := headingAnchor.FindStringIndex(title); m != nil {
			i := strings.Index(title[m[0]:], "{") + m[0]
			title = title[:i] + `\` + title[i:]
		}
		c.ids = append(c.ids, attr(n, "id"))
		return strings.Repeat("#", lvl) + " " + title + headingMark(len(c.ids)-1) + "\n\n"
	case atom.Hr:
		return "---\n\n"
	case atom.Blockquote:
		inner := strings.TrimSpace(c.blocks(n, colons))
		return prefixLines(inner, "> ") + "\n\n"
	case atom.Pre:
		code, lang := textContent(n), ""
		if ch := firstElement(n); ch != nil && ch.DataAtom == atom.Code {
			lang = strings.TrimPrefix(attr(ch, "class"), "language-")
			if strings.ContainsAny(lang, " `") {
				lang = ""
			}
		}
		// the editor writes the whole info ("go lines") into data-lang
		if d := strings.Join(strings.Fields(attr(n, "data-lang")), " "); d != "" && !strings.Contains(d, "`") {
			lang = d
		} else if _, ok := attrOK(n, "data-lines"); ok && lang != "" {
			lang += " lines"
		}
		fence := "```"
		for strings.Contains(code, fence) {
			fence += "`"
		}
		lines := strings.Split(strings.TrimRight(code, "\n"), "\n")
		for i, l := range lines {
			if l == "" {
				lines[i] = keptLine
			}
		}
		return fence + lang + "\n" + strings.Join(lines, "\n") + "\n" + fence + "\n\n"
	case atom.Ul, atom.Ol:
		return c.list(n, colons) + "\n"
	case atom.Table:
		if t, ok := c.table(n); ok {
			return t + "\n"
		}
		return rawHTML(n) + "\n\n"
	case atom.Div:
		if name := attr(n, "data-macro"); name != "" {
			return c.directive(n, name, colons)
		}
		return c.blocks(n, colons)
	}
	// figure, details, dl, section ...: keep as HTML
	return rawHTML(n) + "\n\n"
}

func (c *conv) directive(n *html.Node, name string, colons int) string {
	params := macroParams(attr(n, "data-params"))
	if !nameRe.MatchString(name) || len(nameRe.FindString(name)) != len(name) {
		return ""
	}
	body := strings.TrimSpace(c.blocks(n, 3))
	if body == "" {
		return "::" + name + FormatAttrs(params) + "\n\n"
	}
	// the fence must be longer than every fence inside
	need := colons
	for _, line := range strings.Split(body, "\n") {
		if k := len(line) - len(strings.TrimLeft(line, ":")); k >= need && k >= 3 {
			need = k + 1
		}
	}
	fence := strings.Repeat(":", need)
	return fence + name + FormatAttrs(params) + "\n" + body + "\n" + fence + "\n\n"
}

func (c *conv) list(n *html.Node, colons int) string {
	var b strings.Builder
	other := c.otherMarker
	i := 1
	if s, err := strconv.Atoi(attr(n, "start")); err == nil && s > 0 {
		i = s
	}
	for li := n.FirstChild; li != nil; li = li.NextSibling {
		if li.Type != html.ElementNode || li.DataAtom != atom.Li {
			continue
		}
		marker := "- "
		if other {
			marker = "* "
		}
		if n.DataAtom == atom.Ol {
			marker = strconv.Itoa(i) + ". "
			if other {
				marker = strconv.Itoa(i) + ") "
			}
			i++
		}
		task := taskMarker(li)
		body := strings.TrimSpace(c.blocks(li, colons))
		if tightItem(li) {
			body = strings.ReplaceAll(body, "\n\n", "\n")
		}
		b.WriteString(marker + task + indentRest(body, strings.Repeat(" ", len(marker))) + "\n")
	}
	return b.String()
}

// tightItem reports whether the blocks of an item can follow each other
// without empty lines: its text (or one paragraph) and then only lists.
// Anything else needs the empty lines: a paragraph after a list would
// become part of the last item of that list, a second paragraph part of
// the first, and the empty lines of a code block would be lost.
func tightItem(li *html.Node) bool {
	text, lists := 0, false
	for ch := li.FirstChild; ch != nil; ch = ch.NextSibling {
		switch {
		case ch.Type == html.TextNode && strings.TrimSpace(ch.Data) == "":
		case ch.Type == html.ElementNode && (ch.DataAtom == atom.Ul || ch.DataAtom == atom.Ol):
			lists = true
			// the empty lines of an item further down count as well
			for _, sub := range elements(ch) {
				if sub.DataAtom == atom.Li && !tightItem(sub) {
					return false
				}
			}
		case lists:
			return false // something after a list
		case isBlock(ch):
			if ch.DataAtom != atom.P || text > 0 {
				return false
			}
			text = 2 // a paragraph: nothing more before the lists
		default:
			if text == 2 {
				return false
			}
			text = 1
		}
	}
	return true
}

// taskMarker returns "[ ] " or "[x] " for items of task lists: data-checked
// (editor) or a leading checkbox (rendered Markdown, which is removed).
func taskMarker(li *html.Node) string {
	mark := func(on bool) string {
		if on {
			return "[x] "
		}
		return "[ ] "
	}
	switch attr(li, "data-checked") {
	case "true":
		return mark(true)
	case "false":
		return mark(false)
	}
	in := li.FirstChild
	for in != nil && in.Type == html.TextNode && strings.TrimSpace(in.Data) == "" {
		in = in.NextSibling
	}
	if in != nil && in.Type == html.ElementNode && in.DataAtom == atom.P {
		// loose lists: <li><p><input ...> text</p></li>
		in = in.FirstChild
	}
	if in == nil || in.Type != html.ElementNode || in.DataAtom != atom.Input || attr(in, "type") != "checkbox" {
		return ""
	}
	_, checked := attrOK(in, "checked")
	in.Parent.RemoveChild(in)
	return mark(checked)
}

func attrOK(n *html.Node, k string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val, true
		}
	}
	return "", false
}

// table converts a simple table to GFM (no merged cells, no blocks inside).
func (c *conv) table(n *html.Node) (string, bool) {
	var rows [][]string
	var heads []int // cells of each row that are heading cells
	var walk func(*html.Node) bool
	walk = func(x *html.Node) bool {
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.ElementNode {
				continue
			}
			if !expressible(ch) {
				return false // attributes of rows and groups: the table stays HTML
			}
			switch ch.DataAtom {
			case atom.Thead, atom.Tbody, atom.Tfoot:
				if !walk(ch) {
					return false
				}
			case atom.Tr:
				var row []string
				for td := ch.FirstChild; td != nil; td = td.NextSibling {
					if td.Type != html.ElementNode {
						continue
					}
					if td.DataAtom != atom.Td && td.DataAtom != atom.Th {
						return false
					}
					// merged, coloured or otherwise marked cells: the table stays HTML
					if !expressible(td) {
						return false
					}
					for k := td.FirstChild; k != nil; k = k.NextSibling {
						// one paragraph is the text of the cell; more blocks
						// have no place in one line
						if isBlock(k) && (k.DataAtom != atom.P || firstElement(td) != k || len(elements(td)) > 1 || strings.TrimSpace(ownText(td)) != "") {
							return false
						}
					}
					if len(row) == 0 {
						heads = append(heads, 0)
					}
					if td.DataAtom == atom.Th {
						heads[len(heads)-1]++
					}
					cell := strings.TrimSpace(oneLine(c.inlines(children(td))))
					cell = strings.ReplaceAll(cell, "\n", " ") // "|" is escaped in the text already
					row = append(row, cell)
				}
				rows = append(rows, row)
			case atom.Caption, atom.Colgroup:
				return false
			}
		}
		return true
	}
	if !walk(n) || len(rows) == 0 {
		return "", false
	}
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	if cols == 0 {
		return "", false
	}
	line := func(r []string) string {
		for len(r) < cols {
			r = append(r, "")
		}
		return "| " + strings.Join(r, " | ") + " |\n"
	}
	// Markdown has a heading row and nothing else: a table without one, a
	// first row that is only partly headings and heading cells further
	// down (headings of rows) stay HTML
	if len(heads) != len(rows) || heads[0] != len(rows[0]) {
		return "", false
	}
	for _, h := range heads[1:] {
		if h > 0 {
			return "", false
		}
	}
	var b strings.Builder
	start := 1
	b.WriteString(line(rows[0]))
	b.WriteString("|" + strings.Repeat(" --- |", cols) + "\n")
	for _, r := range rows[start:] {
		b.WriteString(line(r))
	}
	return b.String(), true
}

// ---------------------------------------------------------------- inline

func children(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}
	return out
}

func (c *conv) inlines(ns []*html.Node) string {
	var b strings.Builder
	for _, n := range ns {
		b.WriteString(c.inline(n))
	}
	return b.String()
}

var spaceRe = regexp.MustCompile(`[ \t\r\n]+`)

func (c *conv) inline(n *html.Node) string {
	switch n.Type {
	case html.TextNode:
		return escapeText(spaceRe.ReplaceAllString(n.Data, " "))
	case html.ElementNode:
	default:
		return ""
	}
	if !expressible(n) {
		return rawHTML(n)
	}
	in := func() string { return c.inlines(children(n)) }
	wrap := func(m string) string {
		t := in()
		// spaces and line breaks at the edges stay outside the marks: a
		// mark does not open before a space or close after one, and a
		// backslash before the closing mark would make it text
		lead, core, trail := edges(t)
		if core == "" {
			return t
		}
		if !flanks(n, core) {
			// marks Markdown would not read as marks here (a word that
			// goes on after "**note:**"): the element stays HTML
			return lead + "<" + n.Data + ">" + core + "</" + n.Data + ">" + trail
		}
		return lead + m + core + m + trail
	}
	switch n.DataAtom {
	case atom.Strong, atom.B:
		return wrap("**")
	case atom.Em, atom.I:
		return wrap("*")
	case atom.S, atom.Del, atom.Strike:
		return wrap("~~")
	case atom.Code:
		if firstElement(n) != nil {
			// a link or formatting inside code: Markdown code is text only
			return c.inlineHTML(n)
		}
		t := textContent(n)
		fence := "`"
		for strings.Contains(t, fence) {
			fence += "`"
		}
		if strings.HasPrefix(t, "`") || strings.HasSuffix(t, "`") {
			return fence + " " + t + " " + fence
		}
		return fence + t + fence
	case atom.Br:
		return "\\\n"
	case atom.A:
		href := attr(n, "href")
		label := in()
		if href == "" {
			return label
		}
		title := attr(n, "title")
		if title != "" {
			return "[" + label + "](" + linkDest(href) + ` "` + strings.ReplaceAll(title, `"`, `\"`) + `")`
		}
		return "[" + label + "](" + linkDest(href) + ")"
	case atom.Img:
		return "![" + escapeText(attr(n, "alt")) + "](" + linkDest(attr(n, "src")) + imageTitle(n) + ")" +
			FormatImageSize(ImageSize(attr(n, "width")), ImageSize(attr(n, "height")))
	case atom.Span:
		if name := attr(n, "data-macro"); name != "" && nameRe.FindString(name) == name {
			// a directive begins only after a space or punctuation, and its
			// label is text: a block inside a word or with elements inside
			// stays HTML
			if firstElement(n) != nil || wordChar(neighbour(n, false)) {
				return c.inlineHTML(n)
			}
			params := macroParams(attr(n, "data-params"))
			label := textContent(n)
			if t, ok := params["text"]; ok && strings.TrimSpace(label) == "" {
				label = t
				delete(params, "text")
			}
			label = strings.ReplaceAll(label, "]", `\]`)
			return ":" + name + "[" + label + "]" + FormatAttrs(params)
		}
		return in()
	}
	if isBlock(n) {
		return rawHTML(n)
	}
	// u, sub, sup, mark, kbd, abbr ...: inline HTML
	return rawHTML(n)
}

var mdSpecial = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`, "]", `\]`, "<", `\<`, ">", `\>`, "~", `\~`, "|", `\|`)

// leading markers that would start a block (#, -, +, 1., :::)
var blockStart = regexp.MustCompile(`^(\s*)([#+-]|\d+\.|::)`)

// inline directives (:name[ or :name{) must not appear by accident
var inlineDir = regexp.MustCompile(`(^|[^\pL\pN_:/]):([a-z])`)

func escapeText(s string) string {
	s = mdSpecial.Replace(s)
	s = inlineDir.ReplaceAllString(s, `$1\:$2`)
	return blockStart.ReplaceAllString(s, `$1\$2`)
}

func linkDest(u string) string {
	if strings.ContainsAny(u, " ()<>") {
		return "<" + strings.NewReplacer("<", "%3C", ">", "%3E").Replace(u) + ">"
	}
	return u
}

func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func firstElement(n *html.Node) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			return c
		}
	}
	return nil
}

func rawHTML(n *html.Node) string {
	var b strings.Builder
	_ = html.Render(&b, n)
	return noEmptyLines(b.String())
}

// noEmptyLines writes the empty lines of HTML (in preformatted text, for
// example) with a character reference: in Markdown an empty line ends an
// HTML block, and what follows would be read as Markdown.
func noEmptyLines(raw string) string {
	for emptyLine.MatchString(raw) {
		raw = emptyLine.ReplaceAllString(raw, "\n$1&#10;")
	}
	return raw
}

func prefixLines(s, p string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l == "" {
			lines[i] = strings.TrimRight(p, " ")
		} else {
			lines[i] = p + l
		}
	}
	return strings.Join(lines, "\n")
}

func indentRest(s, pad string) string {
	lines := strings.Split(s, "\n")
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = pad + lines[i]
		}
	}
	return strings.Join(lines, "\n")
}

// markdownAttrs are the attributes Markdown keeps of an element (the
// others make it stay HTML). Elements not named here have none, or are
// kept as HTML anyway.
var markdownAttrs = map[atom.Atom][]string{
	atom.H1: {"id"}, atom.H2: {"id"}, atom.H3: {"id"}, atom.H4: {"id"}, atom.H5: {"id"}, atom.H6: {"id"},
	atom.Pre: {"data-lang", "data-lines"},
	atom.Ul:  {"data-type"}, atom.Ol: {"start", "data-type"}, atom.Li: {"data-checked", "data-type"},
	atom.Div: {"data-macro", "data-params"}, atom.Span: {"data-macro", "data-params"},
	// rel and target come from the cleaning again
	atom.A:     {"href", "title", "rel", "target"},
	atom.Img:   {"src", "alt", "title", "width", "height"},
	atom.Input: {"type", "checked", "disabled"},
}

// expressible reports whether Markdown keeps every attribute of n: those
// of markdownAttrs (a heading's anchor, an image's size within the
// bounds, a list's start as a number), the language of a code block.
func expressible(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return true
	}
	for _, a := range n.Attr {
		if !slices.Contains(markdownAttrs[n.DataAtom], a.Key) {
			if n.DataAtom == atom.Code && a.Key == "class" && n.Parent != nil && n.Parent.DataAtom == atom.Pre && codeLang.MatchString(a.Val) {
				continue
			}
			return false
		}
		switch {
		case n.DataAtom == atom.Img && (a.Key == "width" || a.Key == "height") && ImageSize(a.Val) == 0,
			n.DataAtom == atom.Ol && a.Key == "start" && !positive.MatchString(a.Val),
			(n.DataAtom == atom.Div || n.DataAtom == atom.Span) && attr(n, "data-macro") == "":
			return false
		}
	}
	return true
}

var (
	codeLang = regexp.MustCompile(`^language-[^\s` + "`" + `]+$`)
	positive = regexp.MustCompile(`^[1-9][0-9]{0,8}$`)
)

// imageTitle is the title of an image in Markdown (` "title"`), or "".
func imageTitle(n *html.Node) string {
	t := attr(n, "title")
	if t == "" {
		return ""
	}
	return ` "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(t) + `"`
}

// macroParams are the parameters of a block from data-params. Parameters
// of blocks are texts; a value that is no text (an object, a number, true)
// becomes its JSON text, so nothing of it is lost (for example _import of
// the import file).
func macroParams(s string) map[string]string {
	params := map[string]string{}
	var raw map[string]json.RawMessage
	if s == "" || json.Unmarshal([]byte(s), &raw) != nil {
		return params
	}
	for k, v := range raw {
		var text string
		if json.Unmarshal(v, &text) == nil {
			params[k] = text
			continue
		}
		var compact bytes.Buffer
		if json.Compact(&compact, v) == nil {
			params[k] = compact.String()
		}
	}
	return params
}

// lineBreak is a line break inside a paragraph as inline writes it.
const lineBreak = "\\\n"

// nbsp is the no-break space.
const nbsp = "\u00a0"

// edges splits converted inline text into the spaces and line breaks at
// its start, the text itself and the spaces and line breaks at its end.
// A no-break space counts as a space (editors write one when a word is
// typed after switching bold on); it keeps its character outside.
func edges(t string) (lead, core, trail string) {
	i := 0
	for {
		if strings.HasPrefix(t[i:], " ") {
			i++
		} else if strings.HasPrefix(t[i:], nbsp) {
			i += len(nbsp)
		} else if strings.HasPrefix(t[i:], lineBreak) {
			i += len(lineBreak)
		} else {
			break
		}
	}
	j := len(t)
	for j > i {
		if strings.HasSuffix(t[:j], " ") {
			j--
		} else if strings.HasSuffix(t[:j], nbsp) {
			j -= len(nbsp)
		} else if strings.HasSuffix(t[:j], lineBreak) {
			j -= len(lineBreak)
		} else {
			break
		}
	}
	return t[:i], t[i:j], t[j:]
}

// lastBreaks writes the line breaks at the end of a block as <br>: a
// backslash is a line break only before more text of the same paragraph,
// at the end Markdown shows it as a backslash. t is trimmed, so a line
// break there has lost its newline.
func lastBreaks(t string) string {
	n := 0
	for {
		rest := strings.TrimRight(t, " \n")
		// an odd number of backslashes: the last one is the line break,
		// an even number is text
		k := len(rest) - len(strings.TrimRight(rest, `\`))
		if k%2 == 0 {
			break
		}
		t = rest[:len(rest)-1]
		n++
	}
	if n == 0 {
		return t
	}
	return strings.TrimRight(t, " \n") + strings.Repeat("<br>", n)
}

// oneLine writes every line break as <br>, for what Markdown holds in one
// line (a heading, a cell of a table).
func oneLine(t string) string {
	return strings.ReplaceAll(t, lineBreak, "<br>")
}

// flanks reports whether Markdown reads marks around core as marks where
// n stands (CommonMark, left- and right-flanking delimiter runs): a mark
// before punctuation opens only after a space or punctuation, a mark
// after punctuation closes only before a space or punctuation.
func flanks(n *html.Node, core string) bool {
	first, _ := utf8.DecodeRuneInString(core)
	last, _ := utf8.DecodeLastRuneInString(core)
	open := !isPunct(first) || isEdge(neighbour(n, false))
	closes := !isPunct(last) || isEdge(neighbour(n, true))
	return open && closes
}

func isPunct(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) }

// isEdge reports whether r is nothing, a space or punctuation.
func isEdge(r rune) bool { return r == 0 || unicode.IsSpace(r) || isPunct(r) }

// neighbour is the character of the text directly after (or before) n in
// its block, 0 at the edge of the block. A line break counts as a space.
func neighbour(n *html.Node, after bool) rune {
	for x := n; x != nil && !isBlock(x) && x.DataAtom != atom.Li && x.DataAtom != atom.Td && x.DataAtom != atom.Th && x.DataAtom != atom.Body; x = x.Parent {
		for s := sibling(x, after); s != nil; s = sibling(s, after) {
			if s.Type == html.ElementNode && (s.DataAtom == atom.Br || isBlock(s)) {
				return ' '
			}
			t := textContent(s)
			if s.Type == html.ElementNode && t == "" {
				return '*' // an image, an empty block: written with punctuation
			}
			if t == "" {
				continue
			}
			if after {
				r, _ := utf8.DecodeRuneInString(t)
				return r
			}
			r, _ := utf8.DecodeLastRuneInString(t)
			return r
		}
	}
	return 0
}

func sibling(n *html.Node, after bool) *html.Node {
	if after {
		return n.NextSibling
	}
	return n.PrevSibling
}

// sameMark are the elements that mean the same in two spellings.
var sameMark = map[atom.Atom]atom.Atom{atom.B: atom.Strong, atom.I: atom.Em, atom.S: atom.Del, atom.Strike: atom.Del}

// joinable are the inline elements two of which, one directly after the
// other, show the same as one around both texts.
var joinable = map[atom.Atom]bool{atom.Strong: true, atom.Em: true, atom.Del: true, atom.U: true, atom.Sub: true, atom.Sup: true}

// JoinRuns joins inline formatting that follows itself without anything
// between (<strong>Tit</strong><strong>le</strong>, as editors of other
// systems write it) into one element. Markdown has no form for the two:
// "**Tit****le**" is not bold. Only elements without attributes are joined.
func JoinRuns(n *html.Node) {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type != html.ElementNode {
			continue
		}
		for mark(ch) != 0 && ch.NextSibling != nil && ch.NextSibling.Type == html.ElementNode && mark(ch.NextSibling) == mark(ch) {
			next := ch.NextSibling
			for k := next.FirstChild; k != nil; k = next.FirstChild {
				next.RemoveChild(k)
				ch.AppendChild(k)
			}
			n.RemoveChild(next)
		}
		JoinRuns(ch)
	}
}

// mark is the kind of inline formatting of n that JoinRuns joins, or 0.
func mark(n *html.Node) atom.Atom {
	a := n.DataAtom
	if s, ok := sameMark[a]; ok {
		a = s
	}
	if !joinable[a] || len(n.Attr) != 0 {
		return 0
	}
	return a
}

// wordChar reports whether an inline directive cannot begin after r (the
// characters inlineDir names).
func wordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == ':' || r == '/'
}

// inlineHTML writes n as an HTML element around its content as Markdown,
// for what Markdown has no own form.
func (c *conv) inlineHTML(n *html.Node) string {
	var b strings.Builder
	b.WriteString("<" + n.Data)
	for _, a := range n.Attr {
		b.WriteString(" " + a.Key + `="` + html.EscapeString(a.Val) + `"`)
	}
	b.WriteString(">" + oneLine(c.inlines(children(n))) + "</" + n.Data + ">")
	return b.String()
}

// elements are the elements directly below n.
func elements(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			out = append(out, c)
		}
	}
	return out
}

// ownText is the text directly below n, without the text of its elements.
func ownText(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}
