package wordpress

import (
	"encoding/json"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
)

// The content of a post is HTML written by people and plugins, in one of
// two forms: the block editor marks every block with a comment
// (<!-- wp:name {settings} --> … <!-- /wp:name -->), the classic editor
// writes plain HTML with line breaks instead of paragraphs and shortcodes
// in square brackets ([gallery ids="1,2"]).
//
// The conversion writes only what the wiki keeps: elements and attributes
// from the list of the wiki, blocks of the wiki where one fits, and a
// marked block for everything without a counterpart. Nothing is executed
// and no address is called. What is dropped is counted.

// resolver knows what the addresses in the content point to.
type resolver interface {
	// link returns the address inside the import file for a link to a
	// post or page of the export, or "".
	link(href string) string
	// file returns the address inside the import file for a file of the
	// media library, or "".
	file(src string) string
	// fileByID does the same for the number of an attachment.
	fileByID(id string) string
	// altOf returns the alternative text the media library keeps for a
	// file, by its address inside the import file, or "".
	altOf(ref string) string
	// attached returns the pictures that belong to a post, in the order
	// of the media library.
	attached(post string) []string
	// shared returns the content of a block that several posts share
	// (a synced pattern), by its number.
	shared(id string) (string, bool)
	// tableByNumber returns a table of the table plugin by its number, as
	// HTML of the source, when the number is known.
	tableByNumber(number string) (string, bool)
	// form returns the form element a form of a form plugin became, named
	// by its number or its title, and whether all of it was converted.
	form(id, title string) (ref string, complete bool)
	// layoutForm returns the form element a form built inside a page
	// became, named by the post and the widget.
	layoutForm(page, widget string) (ref string, complete bool)
}

// use counts how often a block or shortcode occurs and which settings it
// carries (names only).
type use struct {
	count int
	attrs map[string]int
}

type converter struct {
	page     string // number of the post whose layout is converted
	widgetID string // id of the widget being converted
	wiki     *capabilities.List
	blocks   map[string]*Mapping
	res      resolver
	losses   map[string]int
	needs    map[string]bool
	inTable  int // depth of tables written into pages (a table can show a table)
	// embeds counts the blocks marked as something of another site
	embeds int
	uses   map[string]*use
	// inMissing counts the marked blocks around the place being written:
	// a block without a counterpart inside one is part of it and gets no
	// mark of its own
	inMissing int
	// post is the number of the post being converted
	post string
	// sharing holds the shared blocks being written, against a block that
	// contains itself
	sharing map[string]bool
}

func newConverter(wiki *capabilities.List, blocks map[string]*Mapping, res resolver) *converter {
	return &converter{wiki: wiki, blocks: blocks, res: res, losses: map[string]int{}, needs: map[string]bool{}, uses: map[string]*use{}}
}

func (c *converter) lose(what string) { c.losses[what]++ }

func (c *converter) used(name string, attrs []string) {
	u := c.uses[name]
	if u == nil {
		u = &use{attrs: map[string]int{}}
		c.uses[name] = u
	}
	u.count++
	for _, a := range attrs {
		if settingName.MatchString(a) {
			u.attrs[a]++
		}
	}
}

var (
	settingName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,40}$`)
	blockName   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}(/[a-z][a-z0-9-]{0,60})?$`)
	urlForm     = regexp.MustCompile(`^(https?://|mailto:)[^\s<>"]+$`)
	anchorForm  = regexp.MustCompile(`^#[^\s<>"#]{1,200}$`)
	newlines    = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

// safeURL reports whether an address is one the wiki keeps.
func safeURL(v string) bool { return len(v) <= 2000 && urlForm.MatchString(v) }

func esc(s string) string { return html.EscapeString(newlines.Replace(s)) }

// maxContentDepth limits the nesting the conversion follows.
const maxContentDepth = 200

// convert turns the content of a post into the HTML of the wiki.
func (c *converter) convert(content string) string {
	content = newlines.Replace(content)
	classic := !strings.Contains(content, "<!-- wp:")
	content = markShortcodes(content)
	if classic {
		content = autop(content)
	}
	nodes, err := xhtml.ParseFragment(strings.NewReader(content), &xhtml.Node{Type: xhtml.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		c.lose("content that cannot be read as HTML (kept as text)")
		return "<p>" + esc(content) + "</p>"
	}
	var b strings.Builder
	c.list(&b, nodes, false, 0)
	return strings.TrimSpace(b.String())
}

func siblings(n *xhtml.Node) []*xhtml.Node {
	var out []*xhtml.Node
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		out = append(out, k)
	}
	return out
}

// blockComment reads a comment of the block editor: the name of the
// block, its settings, and whether it opens, closes or stands alone.
func blockComment(data string) (name string, attrs map[string]any, kind string) {
	s := strings.TrimSpace(data)
	switch {
	case strings.HasPrefix(s, "/wp:"):
		return strings.TrimSpace(s[4:]), nil, "close"
	case !strings.HasPrefix(s, "wp:"):
		return "", nil, ""
	}
	s = s[3:]
	kind = "open"
	if strings.HasSuffix(s, "/") {
		kind, s = "alone", strings.TrimSpace(strings.TrimSuffix(s, "/"))
	}
	name = s
	if i := strings.IndexAny(s, " \n\t{"); i >= 0 {
		name = s[:i]
		if j := strings.Index(s[i:], "{"); j >= 0 {
			_ = json.Unmarshal([]byte(strings.TrimSpace(s[i+j:])), &attrs)
		}
	}
	name = strings.TrimPrefix(name, "core/")
	if !blockName.MatchString(name) {
		return "", nil, ""
	}
	return name, attrs, kind
}

// list renders nodes that stand next to each other. A comment of the
// block editor takes the nodes up to its closing comment as its content.
func (c *converter) list(b *strings.Builder, nodes []*xhtml.Node, inline bool, depth int) {
	if depth > maxContentDepth {
		c.lose("content nested too deeply (dropped)")
		return
	}
	for i := 0; i < len(nodes); i++ {
		n := nodes[i]
		switch n.Type {
		case xhtml.TextNode:
			b.WriteString(esc(n.Data))
		case xhtml.ElementNode:
			if run := c.columnRun(nodes[i:]); run > 0 && !inline {
				// columns written one after another, without a container
				c.columns(b, nodes[i:i+run], depth)
				i += run - 1
				continue
			}
			c.element(b, n, inline, depth)
		case xhtml.CommentNode:
			name, attrs, kind := blockComment(n.Data)
			switch kind {
			case "alone":
				c.block(b, name, attrs, nil, depth)
			case "open":
				end, open := -1, 0
				for j := i + 1; j < len(nodes) && end < 0; j++ {
					if nodes[j].Type != xhtml.CommentNode {
						continue
					}
					switch other, _, k := blockComment(nodes[j].Data); {
					case other != name:
					case k == "open":
						open++
					case k == "close" && open > 0:
						open--
					case k == "close":
						end = j
					}
				}
				if end < 0 {
					continue // no closing comment: the content follows as it is
				}
				c.block(b, name, attrs, nodes[i+1:end], depth)
				i = end
			}
		}
	}
}

// attrForms are the forms of the values the wiki keeps, by attribute.
var attrForms = map[string]*regexp.Regexp{
	"title":    regexp.MustCompile(`^[\p{L}\p{N}\s\-_',\[\]!\./\\\(\)]*$`),
	"lang":     regexp.MustCompile(`^[a-zA-Z]{2,20}$`),
	"dir":      regexp.MustCompile(`^(?i)(rtl|ltr)$`),
	"cite":     urlForm,
	"datetime": regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(T\d{2}:\d{2}(:\d{2})?(\.\d{1,6})?(Z|[+-]\d{2}:\d{2})?)?$`),
	"align":    regexp.MustCompile(`^(?i)(center|justify|left|right)$`),
	"valign":   regexp.MustCompile(`^(?i)(baseline|bottom|middle|top)$`),
	"colspan":  regexp.MustCompile(`^\d{1,4}$`),
	"rowspan":  regexp.MustCompile(`^\d{1,4}$`),
	"span":     regexp.MustCompile(`^\d{1,4}$`),
	"scope":    regexp.MustCompile(`^(?i)(row|col|rowgroup|colgroup)$`),
	"type":     regexp.MustCompile(`^(circle|disc|square|a|A|i|I|1)$`),
	"width":    regexp.MustCompile(`^\d{1,5}%?$`),
	"height":   regexp.MustCompile(`^\d{1,5}%?$`),
}

// removed are elements whose content is no text of the page.
var removed = map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "object": true, "embed": true, "applet": true,
	"head": true, "title": true, "meta": true, "link": true, "base": true, "select": true, "textarea": true, "button": true, "input": true, "svg": true, "math": true}

// columnList returns the list of nodes that holds the columns of a row:
// the comments of the column blocks, below the elements the editor puts
// around them.
func columnList(nodes []*xhtml.Node, names map[string]bool, depth int) []*xhtml.Node {
	for _, n := range nodes {
		if n.Type == xhtml.CommentNode {
			if name, _, kind := blockComment(n.Data); names[name] && kind == "open" {
				return nodes
			}
		}
	}
	if depth < 6 {
		for _, n := range nodes {
			if n.Type == xhtml.ElementNode {
				if found := columnList(siblings(n), names, depth+1); found != nil {
					return found
				}
			}
		}
	}
	return nil
}

// blockContainers can hold blocks; inside every other element a block of
// the wiki is written as an inline one.
var blockContainers = map[string]bool{"div": true, "blockquote": true, "li": true, "td": true, "th": true, "figure": true, "details": true,
	"ul": true, "ol": true, "table": true, "tbody": true, "thead": true, "tfoot": true, "tr": true, "dl": true, "dd": true}

var voidElements = map[string]bool{"br": true, "hr": true, "img": true, "col": true}

// lossName keeps a name of an element or attribute out of the list of
// losses when it could be content.
func lossName(name string) string {
	if settingName.MatchString(name) {
		return strings.ToLower(name)
	}
	return "(other)"
}

func attrOf(n *xhtml.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func (c *converter) element(b *strings.Builder, n *xhtml.Node, inline bool, depth int) {
	name := n.Data
	switch {
	case isShortcode(n):
		c.shortcode(b, n, inline && name == inlineShortcode, depth)
		return
	case removed[name]:
		c.lose("element " + lossName(name) + " (removed with its content)")
		return
	case name == "iframe" || name == "video" || name == "audio":
		// nothing of another site is shown, and no player is built,
		// without a decision: the address stays as a link
		src := attrOf(n, "src")
		if src == "" {
			for _, k := range siblings(n) {
				if k.Type == xhtml.ElementNode && k.Data == "source" && src == "" {
					src = attrOf(k, "src")
				}
			}
		}
		params := map[string]any{"source": "element " + name}
		link := ""
		if ref := c.res.file(src); ref != "" {
			params["file"], link = ref, `<a href="`+esc(ref)+`">`+esc(ref[strings.LastIndex(ref, "/")+1:])+`</a>`
		} else if safeURL(src) {
			params["address"], link = src, `<a href="`+esc(src)+`">`+esc(src)+`</a>`
		}
		for _, a := range []string{"title", "width", "height"} {
			if v := attrOf(n, a); v != "" && len(v) <= 300 {
				params[a] = v
			}
		}
		kind := map[string]string{"video": "video", "audio": "audio"}[name]
		if kind == "" {
			kind = embedKind(src) // a frame: what it shows is told by its address
		}
		c.embed(params, kind)
		c.lose("element " + name + " (kept as " + importfile.BlockMissing + " with a link)")
		c.out(b, importfile.BlockMissing, params, link, inline)
		return
	case !c.wiki.HTML.KeepsElement(name):
		c.lose("element " + lossName(name) + " (content kept)")
		c.list(b, siblings(n), inline, depth+1)
		return
	}
	if name == "p" && !inline {
		// a shortcode alone in its paragraph is a block of its own
		var only *xhtml.Node
		for _, k := range siblings(n) {
			switch {
			case k.Type == xhtml.TextNode && strings.TrimSpace(k.Data) == "":
			case isShortcode(k) && only == nil:
				only = k
			default:
				only = nil
				goto paragraph
			}
		}
		if only != nil {
			c.shortcode(b, only, false, depth+1)
			return
		}
	}
paragraph:
	attrs := map[string]string{}
	for _, a := range n.Attr {
		key, v := a.Key, a.Val
		switch {
		case key == "class" || key == "id" || strings.HasPrefix(key, "data-") || strings.HasPrefix(key, "aria-") || key == "role" || key == "rel" || key == "target" ||
			key == "srcset" || key == "sizes" || key == "loading" || key == "decoding":
			// names of the style sheets of the old site and hints for its browser
		case key == "style":
			c.lose("style on " + name)
		case !c.wiki.HTML.KeepsAttribute(name, key):
			c.lose("attribute " + lossName(key) + " on " + name)
		case key == "href":
			if ref := c.res.link(v); ref != "" {
				attrs[key] = ref
			} else if ref := c.res.file(v); ref != "" {
				attrs[key] = ref
			} else if safeURL(v) || anchorForm.MatchString(v) {
				attrs[key] = v
			}
		case key == "src":
			if ref := c.res.file(v); ref != "" {
				attrs[key] = ref
			} else if safeURL(v) {
				attrs[key] = v
				c.lose("image that is not in the media library of the export (address kept)")
			}
		case key == "alt":
			attrs[key] = v
		default:
			// the wiki keeps an attribute only with a value of its form
			if form := attrForms[key]; form != nil && form.MatchString(v) && (key != "cite" || safeURL(v)) {
				attrs[key] = v
			} else {
				c.lose("attribute " + lossName(key) + " on " + name + " (a value the wiki does not keep)")
			}
		}
	}
	switch name {
	case "a":
		if attrs["href"] == "" { // the wiki removes a link without an address it accepts
			if attrOf(n, "href") != "" {
				c.lose("link with an address the wiki does not keep (text kept)")
			}
			c.list(b, siblings(n), true, depth+1)
			return
		}
	case "img":
		if attrs["src"] == "" {
			c.lose("image with an address the wiki does not keep (removed)")
			return
		}
		if _, ok := attrs["alt"]; !ok {
			attrs["alt"] = ""
		}
	}
	inner := ""
	if !voidElements[name] {
		var in strings.Builder
		c.list(&in, siblings(n), !blockContainers[name], depth+1)
		inner = in.String()
		// a block inside a paragraph is not valid HTML
		if name == "p" && (strings.Contains(inner, "<div ") || strings.Contains(inner, "<figure")) {
			name = "div"
		}
	}
	if n.Data == "div" && len(attrs) == 0 && !inline {
		// an element that only groups blocks (editors and block libraries
		// nest several of them) says nothing without its class: its
		// content stands for it. An element with text of its own stays.
		groups := true
		for _, k := range siblings(n) {
			if k.Type == xhtml.TextNode && strings.TrimSpace(k.Data) != "" {
				groups = false
			}
		}
		if groups {
			b.WriteString(inner)
			return
		}
	}
	b.WriteString("<" + name)
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteString(" " + k + `="` + esc(attrs[k]) + `"`)
	}
	if voidElements[name] {
		b.WriteString(">")
		return
	}
	b.WriteString(">" + inner + "</" + name + ">")
}

// out writes a block of the wiki or of the import.
// scrub returns the settings of a block without the ones that hold a
// secret (see importfile.WithoutSecrets).
func (c *converter) scrub(v any) any {
	if set, ok := v.(layoutSettings); ok {
		v = map[string]any(set)
	}
	return importfile.WithoutSecrets(v, func() {
		c.lose("setting of a block, shortcode or widget that holds a key, a password or the address of a service (not carried over)")
	})
}

func (c *converter) out(b *strings.Builder, name string, params map[string]any, body string, inline bool) {
	tag := "div"
	if inline {
		tag = "span"
	}
	if strings.HasPrefix(name, "import-") {
		c.needs["block:"+name] = true
	} else {
		c.needs["macro:"+name] = true
	}
	data, _ := json.Marshal(c.scrub(params))
	b.WriteString("<" + tag + ` data-macro="` + name + `" data-params="` + esc(string(data)) + `">` + body + "</" + tag + ">")
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// firstElement finds the first element with the name below the nodes.
func firstElement(nodes []*xhtml.Node, name string, depth int) *xhtml.Node {
	if depth > maxContentDepth {
		return nil
	}
	for _, n := range nodes {
		if n.Type != xhtml.ElementNode {
			continue
		}
		if n.Data == name {
			return n
		}
		if found := firstElement(siblings(n), name, depth+1); found != nil {
			return found
		}
	}
	return nil
}

func plain(nodes []*xhtml.Node, depth int) string {
	var b strings.Builder
	var walk func([]*xhtml.Node, int)
	walk = func(ns []*xhtml.Node, d int) {
		if d > maxContentDepth {
			return
		}
		for _, n := range ns {
			switch n.Type {
			case xhtml.TextNode:
				b.WriteString(n.Data)
			case xhtml.ElementNode:
				if !removed[n.Data] {
					walk(siblings(n), d+1)
				}
			}
		}
	}
	walk(nodes, depth)
	return strings.Join(strings.Fields(b.String()), " ")
}

// block converts one block of the block editor. inner is what stands
// between its comments (the block as the old site showed it).
func (c *converter) block(b *strings.Builder, name string, attrs map[string]any, inner []*xhtml.Node, depth int) {
	c.used("wp:"+name, keysOf(attrs))
	m := c.blocks["wp:"+name]
	if m == nil && strings.HasPrefix(name, "core-embed/") { // the older names of embeds, one per site
		m = c.blocks["wp:embed"]
	}
	as := AsMissing
	if m != nil {
		as = m.As
	}
	if name == "block" {
		// a block several posts share: its content is written here. It
		// is a copy from now on; a change no longer reaches the others.
		ref := ""
		switch v := attrs["ref"].(type) {
		case float64:
			ref = strconv.FormatInt(int64(v), 10)
		case string:
			ref = v
		}
		if content, ok := c.res.shared(ref); ok && !c.sharing[ref] && len(c.sharing) < 10 {
			if c.sharing == nil {
				c.sharing = map[string]bool{}
			}
			c.sharing[ref] = true
			nodes, err := xhtml.ParseFragment(strings.NewReader(newlines.Replace(markShortcodes(content))), &xhtml.Node{Type: xhtml.ElementNode, Data: "body", DataAtom: atom.Body})
			if err == nil {
				c.list(b, nodes, false, depth+1)
			}
			delete(c.sharing, ref)
			c.lose("block shared by several posts (its content is copied into each of them)")
			return
		}
	}
	if name == "contact-form-7/contact-form-selector" || name == "wpforms/form-selector" {
		id := ""
		for _, key := range []string{"id", "formId", "hash"} {
			switch v := attrs[key].(type) {
			case float64:
				id = strconv.FormatInt(int64(v), 10)
			case string:
				if id == "" {
					id = v
				}
			}
		}
		title, _ := attrs["title"].(string)
		if c.formLink(b, "block "+name, id, title, attrs, false) {
			return
		}
	}
	if c.inMissing > 0 && (as == AsMissing || as == AsMacro || as == AsEmbed) {
		// part of a block that is kept as a whole
		c.list(b, inner, false, depth+1)
		return
	}
	render := func() string {
		var in strings.Builder
		c.list(&in, inner, false, depth+1)
		return in.String()
	}
	switch as {
	case AsHTML:
		b.WriteString(render())
	case AsDrop:
		c.lose("block " + name + " (only spacing or a break; dropped)")
	case AsGrid:
		// the columns become the parts of a grid, divided by a line. The
		// editor wraps them in one element; each column is a block in it.
		var parts []string
		names := map[string]bool{"column": true}
		if m != nil && m.Parts != "" {
			names = nameSet(m.Parts)
		}
		// columns of the same kind can lie inside a column: the end of a
		// column is the end comment at the same depth
		cols := columnList(inner, names, 0)
		for i := 0; i < len(cols); i++ {
			if n, _, kind := blockComment(cols[i].Data); cols[i].Type != xhtml.CommentNode || !names[n] || kind != "open" {
				continue
			}
			end, open := i+1, 1
			for ; end < len(cols); end++ {
				if cols[end].Type != xhtml.CommentNode {
					continue
				}
				if n, _, kind := blockComment(cols[end].Data); names[n] && kind == "open" {
					open++
				} else if names[n] && kind == "close" {
					if open--; open == 0 {
						break
					}
				}
			}
			n, _, _ := blockComment(cols[i].Data)
			c.used("wp:"+n, nil)
			var in strings.Builder
			for _, k := range cols[i+1 : min(end, len(cols))] {
				if k.Type == xhtml.ElementNode && k.Data == "div" {
					c.list(&in, siblings(k), false, depth+1) // the element around one column
				} else {
					c.list(&in, []*xhtml.Node{k}, false, depth+1)
				}
			}
			if s := strings.TrimSpace(in.String()); s != "" {
				parts = append(parts, s)
			}
			i = end
		}
		// a line inside a column would be read as the end of the part
		for _, part := range parts {
			if strings.Contains(part, "<hr") {
				parts = nil
			}
		}
		if len(parts) < 2 || c.wiki.Macro("grid") == nil {
			b.WriteString(render())
			return
		}
		c.out(b, "grid", map[string]any{"desktop": strconv.Itoa(min(len(parts), 5))}, strings.Join(parts, "<hr>"), false)
	case AsTitled:
		// a part with a title the visitor clicks on (a panel of an
		// accordion): the title stands in a button, which is no content
		// of a page of the wiki; it becomes a heading
		if btn := firstElement(inner, "button", 0); btn != nil {
			if title := strings.TrimSpace(plain(siblings(btn), 0)); title != "" {
				b.WriteString("<h3>" + esc(title) + "</h3>")
			}
		}
		b.WriteString(render())
	case AsButton:
		a := firstElement(inner, "a", 0)
		text, link := "", ""
		if a != nil {
			text, link = plain(siblings(a), 0), attrOf(a, "href")
			if ref := c.res.link(link); ref != "" {
				link = ref
			} else if !safeURL(link) {
				link = ""
			}
		}
		if text == "" || link == "" || c.wiki.Macro("button") == nil {
			b.WriteString(render())
			return
		}
		c.out(b, "button", map[string]any{"text": text, "link": link, "look": "primary"}, "", false)
	case AsRaw:
		// HTML a person wrote by hand: never shown as it is without a decision
		var raw strings.Builder
		for _, n := range inner {
			_ = xhtml.Render(&raw, n)
		}
		c.lose("block " + name + " (kept as " + importfile.BlockRawHTML + ")")
		c.out(b, importfile.BlockRawHTML, map[string]any{"source": "block " + name, "html": strings.TrimSpace(raw.String())}, "", false)
	case AsMacro:
		if m.Target == "" || c.wiki.Macro(m.Target) == nil {
			c.missing(b, "block "+name, attrs, render())
			return
		}
		params := map[string]any{}
		for k, v := range m.Set {
			params[k] = v
		}
		params["_import"] = map[string]any{"source": "block " + name, "params": attrs}
		c.lose("block " + name + " (converted to " + m.Target + "; settings of the source kept for later)")
		c.out(b, m.Target, params, "", false)
	case AsEmbed:
		// a page of another site is never embedded without a decision
		address, _ := attrs["url"].(string)
		link := ""
		params := map[string]any{"source": "block " + name, "params": attrs}
		if safeURL(address) {
			link = `<p><a href="` + esc(address) + `">` + esc(address) + `</a></p>`
			params["address"] = address
			kind, _ := attrs["type"].(string)
			c.embed(params, embedKind(kind+" "+name))
		}
		c.lose("block " + name + " (kept as " + importfile.BlockMissing + ")")
		c.out(b, importfile.BlockMissing, params, link, false)
	default:
		c.inMissing++
		body := render()
		c.inMissing--
		if m != nil && m.EditorsOnly {
			c.lose("block " + name + " (kept as " + importfile.BlockMissing + ", shown to editors only)")
			c.out(b, importfile.BlockMissing, map[string]any{"source": "block " + name, "params": attrs, "restricted": true}, body, false)
			return
		}
		c.missing(b, "block "+name, attrs, body)
	}
}

// columnOf returns the mapping of a node that is a column written as a
// shortcode without a container, or nil.
func (c *converter) columnOf(n *xhtml.Node) *Mapping {
	if !isShortcode(n) {
		return nil
	}
	if m := c.blocks["["+attrOf(n, "name")+"]"]; m != nil && m.As == AsColumn {
		return m
	}
	return nil
}

// columnRun returns how many nodes from the start form one row of such
// columns: two to six columns with nothing but space between them. A
// column whose name ends in "_last" closes the row.
func (c *converter) columnRun(nodes []*xhtml.Node) int {
	if len(nodes) == 0 || c.columnOf(nodes[0]) == nil || c.wiki.Macro("grid") == nil {
		return 0
	}
	cols, end := 0, 0
	for i, n := range nodes {
		if n.Type == xhtml.TextNode && strings.TrimSpace(n.Data) == "" {
			continue
		}
		if c.columnOf(n) == nil || cols == 6 {
			break
		}
		cols, end = cols+1, i+1
		if strings.HasSuffix(attrOf(n, "name"), "_last") {
			break
		}
	}
	if cols < 2 {
		return 0
	}
	return end
}

// columns writes a row of columns as the block grid.
func (c *converter) columns(b *strings.Builder, nodes []*xhtml.Node, depth int) {
	var parts []string
	for _, n := range nodes {
		if c.columnOf(n) == nil {
			continue
		}
		name := attrOf(n, "name")
		c.used("["+name+"]", sortedNames(shortcodeAttrs(n)))
		var in strings.Builder
		c.list(&in, siblings(n), false, depth+1)
		// a line inside a column would be read as the end of the part
		if part := strings.TrimSpace(in.String()); part != "" && !strings.Contains(part, "<hr") {
			parts = append(parts, part)
		} else if part != "" {
			parts = nil
			break
		}
	}
	if len(parts) < 2 {
		// not a row the grid can hold: the contents follow one another
		for _, n := range nodes {
			if c.columnOf(n) != nil {
				c.list(b, siblings(n), false, depth+1)
				c.lose("shortcode " + lossName(attrOf(n, "name")) + " (content kept, the columns are lost)")
			}
		}
		return
	}
	c.out(b, "grid", map[string]any{"desktop": strconv.Itoa(min(len(parts), 5))}, strings.Join(parts, "<hr>"), false)
	c.lose("columns written as shortcodes (became grid; their widths are lost)")
}

// embed marks a block that stands for something of another site the old
// site showed inside the page. The import can list these blocks before it
// writes and turn the ones a person approves into what they were; kind is
// "page", "video", "audio", "document", "map" or "feed". Only a block with
// an address outside is marked: a file of the export is no embed.
func (c *converter) embed(params map[string]any, kind string) {
	if _, ok := params["address"]; !ok {
		return
	}
	if kind == "" {
		kind = "page"
	}
	params["embed"] = kind
	c.embeds++
}

// embedKind guesses the kind of an embed from the name of what wrote it.
func embedKind(name string) string {
	name = strings.ToLower(name)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(name, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("youtube", "vimeo", "video", "player", "arve", "dailymotion", "embedyt", "lyte", "tiktok", "videopress"):
		return "video"
	case has("soundcloud", "spotify", "audio", "mixcloud", "podcast"):
		return "audio"
	case has("pdf", "flip", "doc", "scribd", "slideshare", "issuu"):
		return "document"
	case has("map"):
		return "map"
	case has("rss", "feed"):
		return "feed"
	}
	return "page"
}

func (c *converter) missing(b *strings.Builder, what string, params any, body string) {
	c.lose(what + " (kept as " + importfile.BlockMissing + ")")
	c.out(b, importfile.BlockMissing, map[string]any{"source": what, "params": params}, body, false)
}

// formLink writes the place of a form in a page: a marked block with a
// link to the form element the form became. It reports false when the
// form is not in the export.
func (c *converter) formLink(b *strings.Builder, source, id, title string, params any, inline bool) bool {
	ref, complete := c.res.form(id, title)
	if ref == "" {
		return false
	}
	href := importfile.RefPrefix + "ref/" + ref
	text := title
	if text == "" {
		text = "Form"
	}
	c.needs["type:content.forms"] = true
	c.lose(source + " (became a form element; the page links to it)")
	c.out(b, importfile.BlockMissing, map[string]any{"source": source, "params": params, "form": href, "complete": complete},
		`<a href="`+esc(href)+`">`+esc(text)+`</a>`, inline)
	return true
}

// shortcode converts one shortcode. The element was written by
// markShortcodes.
func (c *converter) shortcode(b *strings.Builder, n *xhtml.Node, inline bool, depth int) {
	name := attrOf(n, "name")
	attrs := map[string]string{}
	_ = json.Unmarshal([]byte(attrOf(n, "attrs")), &attrs)
	names := make([]string, 0, len(attrs))
	for k := range attrs {
		names = append(names, k)
	}
	c.used("["+name+"]", names)
	inner := siblings(n)
	switch name {
	case "caption", "wp_caption":
		// a picture with its caption
		var pic, text strings.Builder
		for _, k := range inner {
			if k.Type == xhtml.ElementNode && (k.Data == "img" || k.Data == "a") {
				c.element(&pic, k, true, depth+1)
			} else {
				c.list(&text, []*xhtml.Node{k}, true, depth+1)
			}
		}
		caption := strings.TrimSpace(text.String())
		if caption == "" {
			caption = esc(attrs["caption"])
		}
		if pic.Len() > 0 {
			b.WriteString("<figure>" + pic.String())
			if caption != "" {
				b.WriteString("<figcaption>" + caption + "</figcaption>")
			}
			b.WriteString("</figure>")
			return
		}
	case "gallery":
		var pics strings.Builder
		for _, id := range strings.Split(attrs["ids"]+","+attrs["include"], ",") {
			if ref := c.res.fileByID(strings.TrimSpace(id)); ref != "" {
				pics.WriteString(`<figure><img alt="` + esc(c.res.altOf(ref)) + `" src="` + esc(ref) + `"></figure>`)
			}
		}
		if attrs["ids"] == "" && attrs["include"] == "" {
			// without numbers the gallery shows the pictures of its post
			for _, ref := range c.res.attached(c.post) {
				pics.WriteString(`<figure><img alt="` + esc(c.res.altOf(ref)) + `" src="` + esc(ref) + `"></figure>`)
			}
		}
		if pics.Len() > 0 {
			c.lose("shortcode gallery (the pictures follow one after another; layout of the gallery lost)")
			b.WriteString(pics.String())
			return
		}
	}
	if name == "table" || name == "tablepress" {
		if content, ok := c.res.tableByNumber(attrs["id"]); ok && !inline && c.inTable < 3 {
			// the table is written where the page showed it; it is content
			// of the source and goes through the conversion like any other
			c.inTable++
			nodes, err := xhtml.ParseFragment(strings.NewReader(newlines.Replace(markShortcodes(content))), &xhtml.Node{Type: xhtml.ElementNode, Data: "body", DataAtom: atom.Body})
			if err == nil {
				c.list(b, nodes, false, depth+1)
			}
			c.inTable--
			if err == nil {
				c.lose("shortcode table (the table is written into the page; sorting, search and paging of the plugin are lost)")
				return
			}
		}
	}
	if (name == "contact-form-7" || name == "wpforms") && c.formLink(b, "shortcode "+name, attrs["id"], attrs["title"], attrs, inline) {
		return
	}
	if m := c.blocks["["+name+"]"]; m != nil && c.mapped(b, m, name, attrs, inner, inline, depth) {
		return
	}
	var in strings.Builder
	c.list(&in, inner, inline, depth+1)
	if m := c.blocks["["+name+"]"]; m != nil && m.EditorsOnly {
		// Security: the settings can name what only editors saw in the
		// source (a snippet of code, an address with a secret)
		c.lose("shortcode " + lossName(name) + " (kept as " + importfile.BlockMissing + ", shown to editors only)")
		c.out(b, importfile.BlockMissing, map[string]any{"source": "shortcode " + name, "params": attrs, "restricted": true}, in.String(), inline)
		return
	}
	c.lose("shortcode " + lossName(name) + " (kept as " + importfile.BlockMissing + ")")
	c.out(b, importfile.BlockMissing, map[string]any{"source": "shortcode " + name, "params": attrs}, in.String(), inline)
}
