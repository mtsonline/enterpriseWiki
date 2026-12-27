package confluence

import (
	"encoding/json"
	"errors"
	"html"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/microcosm-cc/bluemonday"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// The conversion turns a body in storage format into the HTML the wiki
// stores for a page: the HTML its sanitizer keeps, and blocks (macros) as
//
//	<div data-macro="name" data-params='{"key":"value"}'>body</div>
//
// Rules:
//   - Only elements and attributes the list of capabilities names are
//     written; everything else is counted as a loss.
//   - A macro with a target in the mapping becomes that block. Parameters
//     without a place are not dropped: they travel in the parameter
//     "_import" of the block, so that a later import can still use them.
//   - A macro or element without a place becomes the block import-missing
//     with its name, its parameters and its converted body. Nothing of the
//     text is lost.
//   - Links, files and people become addresses under importfile.RefPrefix
//     that the wiki replaces while importing.

// resolver finds the targets of links inside one export.
type resolver interface {
	// page returns the ref of the page with this title in a space ("" =
	// the space of the page that is converted).
	page(space, title string) string
	// post returns the ref of the blog post with this title in a space.
	post(space, title string) string
	// blog returns the ref of the category with the blog posts of a space.
	blog(space string) string
	// byID returns the ref of the current page or blog post that has this
	// id in the source (or had it in an old version), or "".
	byID(id string) string
	// file returns the ref of a file of a page (pageRef "" = current page).
	file(pageRef, name string) string
	// statusColours returns the colours (CSS) the source keeps outside the
	// page for a status of an app, by the id of the macro and its text;
	// "" when the export does not hold them.
	// outline says the source draws the status as an outline.
	statusColours(macroID, text string) (background, colour string, outline bool)
	// user returns the ref of a person by key or by name.
	user(key, name string) string
	// space returns the ref of the category of a space.
	space(key string) string
	// categoryOf returns the ref of the category a page stands for: its
	// own category when it has child pages, else the one it lies in.
	// title "" is the page that is converted.
	categoryOf(space, title string) string
	// ownCategory returns the ref of the category the page with this ref
	// stands for ("" = the page that is converted), or "" when the page
	// has no pages below it.
	ownCategory(pageRef string) string
	// parentCategory returns the ref of the category the parent of the
	// page that is converted stands for (the space for a page at the top).
	parentCategory() string
	// current returns the ref of the page that is converted and
	// currentSpace the key of its space.
	// categoryIn returns the ref of the category the page with this ref
	// lies in.
	categoryIn(pageRef string) string
	current() string
	currentSpace() string
	// spaceKeys returns the keys of all spaces of the export, sorted.
	spaceKeys() []string
}

// converter converts bodies; it collects what the result needs and loses.
type converter struct {
	// kept remembers what the cleaning of the wiki said about an element,
	// an attribute and a value (keepsValue); policy is that cleaning
	kept   map[[3]string]bool
	policy *bluemonday.Policy
	// foreignList is set by list when a list was not converted because
	// it looks into spaces outside the export
	foreignList bool
	wiki        *capabilities.List
	macros      map[string]*MacroMapping
	res         resolver
	needs       map[string]bool
	losses      map[string]int
	// statuses of an app asked for their colours, and those that got them
	statusSeen, statusColoured int
	rawHTML                    bool
	anchors                    bool
	icons                      bool // a name of an icon of another set was carried over
	// props are the page properties found in the body that is converted
	props []importfile.Property
	// forms are the forms found in the body; formPrefix makes their refs
	// and is only set for bodies whose forms become elements
	forms      []formDef
	formPrefix string
	// variables are the variables a template declares
	variables []importfile.Variable
}

func newConverter(wiki *capabilities.List, mapping *Mapping, res resolver) *converter {
	return &converter{wiki: wiki, macros: mapping.bySource(), res: res, needs: map[string]bool{}, losses: map[string]int{}}
}

// node is an element of a body or a piece of text (name "").
type node struct {
	name  string
	attrs map[string]string
	kids  []*node
	text  string
}

func (n *node) attr(name string) string { return n.attrs[name] }

// child returns the first child element with one of the names.
func (n *node) child(names ...string) *node {
	for _, k := range n.kids {
		for _, name := range names {
			if k.name == name {
				return k
			}
		}
	}
	return nil
}

// plain returns the text of a node without markup.
func (n *node) plain() string {
	if n.name == "" {
		return n.text
	}
	var b strings.Builder
	for _, k := range n.kids {
		b.WriteString(k.plain())
	}
	return b.String()
}

var voidElements = setOf(`br hr img col`)

// parseBody builds the tree of a body. Broken markup is read as far as it
// goes: an end tag without a start is ignored, open elements are closed at
// the end.
func parseBody(body string) (*node, error) {
	sc := xmlscan.NewString(body)
	sc.SpacedCDATAEnd = true
	root := &node{name: "#root"}
	stack := []*node{root}
	top := func() *node { return stack[len(stack)-1] }
	for {
		tok, err := sc.Next()
		if errors.Is(err, io.EOF) {
			return root, nil
		}
		if err != nil {
			return nil, err
		}
		switch tok.Kind {
		case xmlscan.Text:
			top().kids = append(top().kids, &node{text: html.UnescapeString(string(tok.Raw))})
		case xmlscan.CDATA:
			top().kids = append(top().kids, &node{text: string(tok.Data)})
		case xmlscan.StartTag:
			n := &node{name: tok.Name, attrs: map[string]string{}}
			for _, a := range tok.Attrs {
				n.attrs[a.Name] = html.UnescapeString(a.Value)
			}
			top().kids = append(top().kids, n)
			if !tok.SelfClosing && !voidElements[tok.Name] {
				stack = append(stack, n)
			}
		case xmlscan.EndTag:
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].name == tok.Name {
					stack = stack[:i]
					break
				}
			}
		}
	}
}

// convert returns the HTML of the wiki for a body in storage format.
func (c *converter) convert(body string) (string, error) {
	root, err := parseBody(body)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	c.children(&b, root, false)
	return b.String(), nil
}

// newlines turns the line ends of other systems into the one HTML knows.
var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// langBody is the body of a page in one language ("" = no language named).
type langBody struct{ lang, html string }

var langCode = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})?$`)

// convertPage converts the body of a page. Macros that hold the content
// of the page in one language (at the top level of the page) become one
// body per language; content outside of them belongs to every language.
func (c *converter) convertPage(body string) ([]langBody, error) {
	root, err := parseBody(body)
	if err != nil {
		return nil, err
	}
	type segment struct{ lang, html string }
	var segments []segment
	var langs []string
	for _, k := range root.kids {
		lang := ""
		if k.name == "ac:structured-macro" || k.name == "ac:macro" {
			if mm := c.macros[k.attr("ac:name")]; mm != nil && mm.As == AsLanguage {
				if lang = mm.Lang; lang == "" {
					lang = c.macroParams(k)["language"]
				}
				lang = strings.ToLower(strings.ReplaceAll(lang, "_", "-"))
				if !langCode.MatchString(lang) {
					lang = ""
				}
			}
		}
		var b strings.Builder
		if lang == "" {
			c.render(&b, k, false)
		} else {
			if !slices.Contains(langs, lang) {
				langs = append(langs, lang)
			}
			if rb := k.child("ac:rich-text-body"); rb != nil {
				c.children(&b, rb, false)
			}
		}
		segments = append(segments, segment{lang, b.String()})
	}
	if len(langs) == 0 {
		langs = []string{""}
	}
	out := make([]langBody, 0, len(langs))
	for _, lang := range langs {
		var b strings.Builder
		for _, seg := range segments {
			if seg.lang == "" || seg.lang == lang {
				b.WriteString(seg.html)
			}
		}
		out = append(out, langBody{lang, b.String()})
	}
	return out, nil
}

func esc(s string) string { return html.EscapeString(newlines.Replace(s)) }

func (c *converter) lose(what string) { c.losses[what]++ }

// children renders the children of a node. inline says that the result is
// inside a line of text.
func (c *converter) children(b *strings.Builder, n *node, inline bool) {
	for _, k := range n.kids {
		c.render(b, k, inline)
	}
}

func (c *converter) inner(n *node, inline bool) string {
	if n == nil { // a macro without the body it should have
		return ""
	}
	var b strings.Builder
	c.children(&b, n, inline)
	return b.String()
}

// inlineParents are the elements whose content is a line of text.
var inlineParents = setOf(`p span a strong em b i u s sub sup code h1 h2 h3 h4 h5 h6 small del ins cite q abbr mark`)

func (c *converter) render(b *strings.Builder, n *node, inline bool) {
	switch {
	case n.name == "":
		b.WriteString(esc(n.text))
	case n.name == "ac:structured-macro" || n.name == "ac:macro":
		c.macro(b, n, inline)
	case n.name == "ac:link":
		c.link(b, n)
	case n.name == "ac:image":
		c.image(b, n)
	case n.name == "ac:task-list":
		b.WriteString(`<ul data-type="taskList">`)
		for _, task := range n.kids {
			if task.name != "ac:task" {
				continue
			}
			checked := "false"
			if st := task.child("ac:task-status"); st != nil && strings.TrimSpace(st.plain()) == "complete" {
				checked = "true"
			}
			b.WriteString(`<li data-checked="` + checked + `">`)
			if body := task.child("ac:task-body"); body != nil {
				c.children(b, body, true)
			}
			b.WriteString(`</li>`)
		}
		b.WriteString(`</ul>`)
	case n.name == "ac:layout":
		c.children(b, n, false)
	case n.name == "ac:layout-section":
		var cells []string
		for _, k := range n.kids {
			if k.name == "ac:layout-cell" {
				cells = append(cells, c.inner(k, false))
			}
		}
		if len(cells) < 2 {
			b.WriteString(strings.Join(cells, ""))
			return
		}
		if len(cells) > 5 {
			c.lose("layout with more than 5 cells")
		}
		grid := map[string]any{"desktop": itoa(min(len(cells), 5)), "_import": map[string]any{"source": "layout", "type": n.attr("ac:type")}}
		if w := layoutShares[n.attr("ac:type")]; w != "" && len(strings.Fields(w)) == len(cells) && c.gridHasWidths() {
			grid["widths"] = w
		}
		c.block(b, "grid", grid, strings.Join(cells, "<hr>"), false)
	case n.name == "ac:emoticon":
		b.WriteString(esc(emoticon(n)))
	case n.name == "ac:inline-comment-marker":
		c.anchors = true
		c.block(b, importfile.BlockCommentAnchor, map[string]any{"ref": n.attr("ac:ref")}, c.inner(n, true), true)
	case n.name == "time":
		if d := n.attr("datetime"); dateOnly.MatchString(d) {
			c.block(b, "date", map[string]any{"value": d}, "", true)
		} else {
			b.WriteString(esc(n.plain()))
		}
	case n.name == "at:declarations":
		// the variables of a template: listed at the line of the template
		for _, k := range n.kids {
			v := importfile.Variable{Name: k.attr("at:name")}
			switch k.name {
			case "at:string":
				v.Type = "text"
			case "at:textarea":
				v.Type = "textarea"
			case "at:list":
				v.Type = "list"
				for _, o := range k.kids {
					if o.name == "at:option" {
						v.Options = append(v.Options, o.attr("at:value"))
					}
				}
			default:
				continue
			}
			c.variables = append(c.variables, v)
		}
	case n.name == "at:var":
		c.lose("variable of a template (kept as " + importfile.BlockMissing + ")")
		c.block(b, importfile.BlockMissing, map[string]any{"source": "template variable", "name": n.attr("at:name")}, esc(n.attr("at:name")), true)
	case n.name == "ac:placeholder":
		c.lose("hint text of a template (kept as " + importfile.BlockMissing + ")")
		c.block(b, importfile.BlockMissing, map[string]any{"source": "template placeholder", "type": n.attr("ac:type")}, c.inner(n, true), true)
	case n.name == "ac:adf-attribute", n.name == "ac:adf-parameter", n.name == "ac:adf-mark":
		// say something about a node of the Cloud editor; read there
	case n.name == "ac:adf-content":
		c.children(b, n, inline)
	case n.name == "ac:adf-extension", n.name == "ac:adf-node":
		// content of the newer editor of the Cloud variant: the kinds the
		// wiki has a block for are converted; for the others the fallback
		// is what the storage format offers to everyone else
		node := n
		if n.name == "ac:adf-extension" {
			node = n.child("ac:adf-node")
		}
		if c.adf(b, node) {
			return
		}
		fb := n.child("ac:adf-fallback")
		kind := ""
		if node != nil {
			kind = node.attr("type")
		}
		if fb != nil && kind != "extension" && kind != "bodied-extension" && kind != "inline-extension" {
			c.lose("node of the Cloud editor replaced by its fallback")
			c.children(b, fb, inline)
			return
		}
		// the macro of an app of the Cloud variant, or a node without a
		// fallback: one marked block with what the node says about itself
		body := ""
		if fb != nil {
			body = c.inner(fb, inline)
		} else if node != nil {
			body = c.inner(node.child("ac:adf-content"), inline)
		}
		attrs := map[string]string{}
		if node != nil {
			attrs = adfAttrs(node)
		}
		c.lose("node of the Cloud editor of the kind " + identifier(kToken, kind) + " (kept as " + importfile.BlockMissing + ")")
		c.block(b, importfile.BlockMissing, map[string]any{"source": "node of the Cloud editor", "type": kind, "attributes": attrs}, body, inline)
	case htmlElements[n.name]:
		c.html(b, n, inline)
	case strings.HasPrefix(n.name, "ri:"), n.name == "ac:parameter", n.name == "ac:default-parameter":
		// part of a link, an image or a macro; rendered there
	default:
		c.missing(b, n, "element "+n.name, inline)
	}
}

var (
	dateOnly   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	digitsOnly = regexp.MustCompile(`^\d{1,5}$`)
	digitsID   = regexp.MustCompile(`^\d{1,20}$`)
	urlForm    = regexp.MustCompile(`^(https?://|mailto:)[^\s<>"]+$`)
	anchorName = regexp.MustCompile(`^[^\s<>"#]{1,200}$`)
)

// html renders an HTML element: the element and the attributes the wiki
// keeps. An element the wiki removes leaves its content.
func (c *converter) html(b *strings.Builder, n *node, inline bool) {
	if !c.wiki.HTML.KeepsElement(n.name) {
		c.lose("element " + n.name + " (content kept)")
		c.children(b, n, inline)
		return
	}
	name := n.name
	if name == "a" {
		if href := n.attrs["href"]; !(strings.HasPrefix(href, "#") && anchorName.MatchString(href[1:])) && !safeURL(href) {
			// the wiki removes a link without an address it accepts
			if href != "" {
				c.lose("link with an address that is not http, https or mailto (text kept)")
			}
			c.children(b, n, true)
			return
		}
	}
	if name == "a" && c.cloudLink(b, n, inline) {
		return
	}
	if name == "span" && c.colouredText(b, n) {
		return
	}
	in := inline || inlineParents[name]
	inner := ""
	if !voidElements[name] {
		inner = c.inner(n, in)
		// a block inside a paragraph is not valid HTML: the paragraph
		// becomes a plain container
		if name == "p" && strings.Contains(inner, "<div data-macro=") {
			name = "div"
		}
	}
	b.WriteString("<" + name)
	coloured := false
	if (name == "td" || name == "th") && c.wiki.HTML.KeepsAttribute(name, "data-ew-bg") {
		// the background of a cell: a colour of the palette of the wiki
		// by its name, else the free colour (the wiki sets the text colour)
		if class, free := cellColour(n); class != "" {
			b.WriteString(` class="` + class + `"`)
			coloured = true
		} else if free != "" {
			b.WriteString(` data-ew-bg="` + free + `"`)
			coloured = true
		}
	}
	names := make([]string, 0, len(n.attrs))
	for a := range n.attrs {
		names = append(names, a)
	}
	sort.Strings(names)
	written := map[string]bool{}
	for _, a := range names {
		v := n.attrs[a]
		switch {
		case a == "style":
			// the wiki keeps no styles; what has an attribute is carried over
			for _, prop := range sortedKeys(styleProps(v)) {
				val := styleProps(v)[prop]
				attr, ok := styleAttr(prop, val)
				if ok && c.wiki.HTML.KeepsAttribute(n.name, attr) && n.attrs[attr] == "" && !written[attr] {
					written[attr] = true
					if m := pixels.FindStringSubmatch(val); m != nil {
						val = m[1] // whole pixels or percent
						if m[3] == "%" {
							val += "%"
						}
					}
					if c.keepsValue(n.name, attr, val) {
						b.WriteString(" " + attr + `="` + esc(val) + `"`)
						continue
					}
					written[attr] = false
				}
				if coloured && prop == "background-color" {
					continue
				}
				c.lose("style " + styleName(prop) + " on " + n.name)
			}
			continue
		case a == "data-highlight-colour" && coloured:
			continue
		case !c.wiki.HTML.KeepsAttribute(n.name, a) || silentAttrs[a]:
			if !silentAttrs[a] {
				c.lose("attribute " + elementAttr(a) + " on " + n.name)
			}
			continue
		case a == "href" || a == "src":
			if strings.HasPrefix(v, "#") && anchorName.MatchString(v[1:]) {
				break
			}
			if !safeURL(v) {
				c.lose("address that is not http, https or mailto")
				continue
			}
			v = c.address(v)
		}
		if !c.keepsValue(n.name, a, v) {
			// the wiki keeps the attribute, but not with this value; it
			// would remove it and the page would count as changed
			c.lose("attribute " + elementAttr(a) + " on " + n.name + " with a value the wiki does not keep")
			continue
		}
		b.WriteString(" " + a + `="` + esc(v) + `"`)
	}
	if name == "img" {
		if _, ok := n.attrs["alt"]; !ok {
			b.WriteString(` alt=""`)
			c.lose("image without alternative text")
		}
	}
	b.WriteString(">")
	if voidElements[name] {
		return
	}
	b.WriteString(inner + "</" + name + ">")
}

// keepsValue reports whether the cleaning of the wiki keeps an attribute
// with this value. The list of what the wiki keeps names attributes only;
// for many of them the cleaning also has a rule for the value (a number,
// one of a few words, a text without certain characters). The answer
// comes from the cleaning itself, asked once for every element, attribute
// and value.
func (c *converter) keepsValue(element, attr, value string) bool {
	if c.kept == nil {
		c.kept = map[[3]string]bool{}
		c.policy = core_html.Policy()
	}
	key := [3]string{element, attr, value}
	if kept, known := c.kept[key]; known {
		return kept
	}
	if len(c.kept) >= maxKeptValues {
		clear(c.kept) // long tails of values: start again instead of growing
	}
	probe := "<" + element + " " + attr + `="` + esc(value) + `">`
	if element == "a" && attr != "href" {
		probe = `<a href="https://example.com/" ` + attr + `="` + esc(value) + `">`
	}
	if element == "img" && attr != "src" {
		probe = `<img src="https://example.com/x.png" ` + attr + `="` + esc(value) + `">`
	}
	kept := strings.Contains(c.policy.Sanitize(probe), " "+attr+`="`)
	c.kept[key] = kept
	return kept
}

// notPlainAlt matches what is outside the characters the cleaning of the wiki allows in
// the alternative text of an image today (letters, digits, white space
// and a few signs).
var notPlainAlt = regexp.MustCompile(`[^\p{L}\p{N}\s\-_',\[\]!./\\()]+`)

// altText returns the alternative text of an image in a form the wiki
// keeps. The cleaning of the wiki removes the whole text when it holds a
// character outside a short list (a colon, a question mark, quotes …);
// the image would then have no alternative text at all, which is worse
// for people who cannot see it than a text without these characters. So
// such characters become spaces, and the change is counted. Once the wiki
// keeps every text, the text stays as it is: the cleaning itself is asked.
func (c *converter) altText(alt string) string {
	if alt == "" || c.keepsValue("img", "alt", alt) {
		return alt
	}
	plain := strings.Join(strings.Fields(notPlainAlt.ReplaceAllString(alt, " ")), " ")
	if plain == "" || !c.keepsValue("img", "alt", plain) {
		c.lose("alternative text of an image the wiki does not keep (image without alternative text)")
		return ""
	}
	c.lose("alternative text of an image with characters the wiki does not keep (written without them)")
	return plain
}

// address returns an address the way the cleaning of the wiki writes it.
// The cleaning reads every address and writes it again, so a letter
// outside ASCII or a space becomes its percent form ("ä" is "%C3%A4").
// That is the same address; written like that from the start, the page
// does not count as changed. An address the cleaning would remove stays
// as it is (the caller has checked its form).
func (c *converter) address(v string) string {
	if isASCIIAddress(v) {
		return v // nothing the cleaning would write differently
	}
	if c.policy == nil {
		c.policy = core_html.Policy()
	}
	m := probeHref.FindStringSubmatch(c.policy.Sanitize(`<a href="` + esc(v) + `">x</a>`))
	if m == nil {
		return v
	}
	return html.UnescapeString(m[1])
}

var probeHref = regexp.MustCompile(`<a href="([^"]*)"`)

// isASCIIAddress says that an address has only characters that stand in
// an address as they are.
func isASCIIAddress(v string) bool {
	for i := 0; i < len(v); i++ {
		if ch := v[i]; ch <= ' ' || ch >= 0x7f || ch == '"' || ch == '<' || ch == '>' || ch == '\\' || ch == '^' || ch == '`' || ch == '{' || ch == '|' || ch == '}' {
			return false
		}
	}
	return true
}

// maxKeptValues limits the answers keepsValue remembers.
const maxKeptValues = 200_000

// cloudLinkAttrs are the attributes the Cloud editor adds to a link that
// it shows as more than a link.
var cloudLinkAttrs = []string{"data-card-appearance", "data-datasource", "data-layout", "data-width", "data-original-width", "data-original-height"}

// maxDatasourceBytes limits the description of a list a link carries.
const maxDatasourceBytes = 64 << 10

// cloudLink handles a link the Cloud editor shows as a card, as an
// embedded page or as a list of data (for example issues found by a
// query). The wiki has no counterpart yet, and an embedded page of
// another site must never appear without a decision. So the link stays a
// plain link inside a marked block that carries how the source showed it
// and, for a list, its description (query, columns). A link shown inline
// is just a link.
func (c *converter) cloudLink(b *strings.Builder, n *node, inline bool) bool {
	appearance, source := n.attrs["data-card-appearance"], n.attrs["data-datasource"]
	if source == "" && appearance != "block" && appearance != "embed" {
		return false
	}
	params := map[string]any{"source": "link of the Cloud editor"}
	if keepShape[kToken].MatchString(appearance) {
		params["appearance"] = appearance
	}
	if source != "" {
		var list any
		if len(source) <= maxDatasourceBytes && json.Unmarshal([]byte(source), &list) == nil {
			params["datasource"] = list
		} else {
			c.lose("description of the list of a link of the Cloud editor (not readable)")
		}
	}
	for _, a := range cloudLinkAttrs[2:] {
		if v := n.attrs[a]; v != "" && len(v) <= 40 {
			params[strings.TrimPrefix(a, "data-")] = v
		}
	}
	plain := &node{name: "a", attrs: map[string]string{}, kids: n.kids}
	for a, v := range n.attrs {
		plain.attrs[a] = v
	}
	for _, a := range cloudLinkAttrs {
		delete(plain.attrs, a)
	}
	var link strings.Builder
	c.html(&link, plain, true)
	c.lose("link of the Cloud editor shown as a card, an embedded page or a list (kept as " + importfile.BlockMissing + " with a plain link)")
	c.block(b, importfile.BlockMissing, params, link.String(), inline)
	return true
}

// silentAttrs mean nothing outside the source system: classes and ids of
// its style sheets and the ids its editor gives to paragraphs.
var silentAttrs = setOf(`class id local-id data-local-id ac:local-id ac:macro-id ac:schema-version`)

var (
	styleProp = regexp.MustCompile(`^[a-z-]{1,40}$`)
	pixels    = regexp.MustCompile(`^(\d{1,5})(\.\d{1,4})?(px|%)?$`)
	alignment = setOf(`left right center justify`)
)

// styleProps reads the properties of a style attribute.
func styleProps(style string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(style, ";") {
		name, value, ok := strings.Cut(part, ":")
		name, value = strings.ToLower(strings.TrimSpace(name)), strings.ToLower(strings.TrimSpace(value))
		if ok && name != "" && value != "" {
			out[name] = value
		}
	}
	return out
}

// styleAttr names the attribute that says the same as a style property.
func styleAttr(prop, value string) (string, bool) {
	switch {
	case prop == "text-align" && alignment[value]:
		return "align", true
	case (prop == "width" || prop == "height") && pixels.MatchString(value):
		return prop, true
	}
	return "", false
}

// styleName is the name of a style property for the list of losses.
func styleName(prop string) string {
	if styleProp.MatchString(prop) {
		return prop
	}
	return unknownAttr
}

// adfAttrs reads the attributes of a node of the Cloud editor.
func adfAttrs(n *node) map[string]string {
	out := map[string]string{}
	for _, k := range n.kids {
		if k.name == "ac:adf-attribute" {
			out[k.attr("key")] = strings.TrimSpace(k.plain())
		}
	}
	return out
}

// adfPanelTypes: kind of panel of the Cloud editor -> type of the panel
// of the wiki. "note" is the purple panel for remarks, "warning" the
// yellow one, "error" the red one.
var adfPanelTypes = map[string]string{"info": "info", "note": "info", "success": "success", "warning": "note", "error": "warning", "tip": "tip"}

// adf converts a node of the Cloud editor the wiki has a block for:
// panels and lists of decisions. It reports whether it wrote the node.
func (c *converter) adf(b *strings.Builder, n *node) bool {
	if n == nil {
		return false
	}
	attrs := adfAttrs(n)
	content := func(of *node) string { return c.inner(of.child("ac:adf-content"), false) }
	switch n.attr("type") {
	case "panel":
		typ, ok := adfPanelTypes[attrs["panel-type"]]
		if !ok || c.wiki.Macro("panel") == nil {
			return false // a panel with its own colour and icon: the fallback
		}
		out := map[string]any{"type": typ}
		if typ != attrs["panel-type"] {
			out["_import"] = map[string]any{"source": "panel of the Cloud editor", "params": attrs}
			c.lose("kind of panel of the Cloud editor (nearest type of the wiki used)")
		}
		c.block(b, "panel", out, content(n), false)
		return true
	case "decision-list":
		if c.wiki.Macro("decision") == nil {
			return false
		}
		items := 0
		for _, item := range n.kids {
			if item.name != "ac:adf-node" || item.attr("type") != "decision-item" {
				continue
			}
			status := "open"
			if strings.EqualFold(adfAttrs(item)["state"], "DECIDED") {
				status = "decided"
			}
			text := content(item)
			title := strings.Join(strings.Fields(item.child("ac:adf-content").plainOrEmpty()), " ")
			if r := []rune(title); len(r) > 120 {
				title = string(r[:120]) + "…"
			}
			c.block(b, "decision", map[string]any{"status": status, "title": title}, text, false)
			items++
		}
		return items > 0
	}
	return false
}

// plainOrEmpty is plain for a node that may be missing.
func (n *node) plainOrEmpty() string {
	if n == nil {
		return ""
	}
	return n.plain()
}

// colouredText writes a span that colours plain text as the block "style"
// of the wiki, with the nearest colour the wiki offers. The exact colour
// travels with the block.
func (c *converter) colouredText(b *strings.Builder, n *node) bool {
	target := c.wiki.Macro("style")
	props := styleProps(n.attrs["style"])
	fg, bg := props["color"], props["background-color"]
	if target == nil || fg == "" && bg == "" || len(props) > 2 {
		return false
	}
	for _, k := range n.kids {
		if k.name != "" {
			return false // the block holds text only
		}
	}
	text := n.plain()
	if strings.TrimSpace(text) == "" {
		return false
	}
	out := map[string]any{"text": text}
	exact := map[string]string{}
	set := func(param, value string) {
		if value == "" {
			return
		}
		name := colourName(value)
		exact[param] = value
		if p := target.Param(param); name != "" && p != nil && slices.Contains(p.Options, name) {
			out[param] = name
		}
	}
	set("color", fg)
	set("background", bg)
	if len(out) == 1 {
		// black, white or a colour without a counterpart: plain text
		c.lose("style color on span")
		b.WriteString(esc(text))
		return true
	}
	out["_import"] = map[string]any{"source": "span", "style": exact}
	c.lose("exact text colour (nearest colour of the wiki used)")
	c.block(b, "style", out, "", true)
	return true
}

var (
	rgbColour = regexp.MustCompile(`^rgba?\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})`)
	hexColour = regexp.MustCompile(`^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$`)
	hexShort  = regexp.MustCompile(`^#([0-9a-f])([0-9a-f])([0-9a-f])$`)
)

// statusColour names the colour of a status of the wiki nearest to a CSS
// colour (the wiki has grey, blue, green, yellow and red).
func statusColour(css string) string {
	switch colourName(css) {
	case "red":
		return "red"
	case "orange", "yellow":
		return "yellow"
	case "green":
		return "green"
	case "blue", "purple":
		return "blue"
	}
	return "grey"
}

// colourName names the colour of the wiki nearest to a CSS colour: red,
// orange, yellow, green, blue, purple or grey; "" for black, white and
// values it cannot read.
func colourName(css string) string {
	css = strings.ToLower(strings.TrimSpace(css))
	var r, g, bl int
	switch {
	case rgbColour.MatchString(css):
		m := rgbColour.FindStringSubmatch(css)
		r, _ = strconv.Atoi(m[1])
		g, _ = strconv.Atoi(m[2])
		bl, _ = strconv.Atoi(m[3])
	case hexColour.MatchString(css), hexShort.MatchString(css):
		m := hexColour.FindStringSubmatch(css)
		if m == nil {
			m = hexShort.FindStringSubmatch(css)
			for i := 1; i <= 3; i++ {
				m[i] += m[i]
			}
		}
		parse := func(h string) int { v, _ := strconv.ParseInt(h, 16, 32); return int(v) }
		r, g, bl = parse(m[1]), parse(m[2]), parse(m[3])
	default:
		switch css {
		case "red", "orange", "yellow", "green", "blue", "purple", "grey":
			return css
		case "gray":
			return "grey"
		}
		return ""
	}
	hi, lo := max(r, g, bl), min(r, g, bl)
	if hi-lo < 40 { // no colour: black, grey or white
		if hi < 70 || lo > 215 {
			return ""
		}
		return "grey"
	}
	// hue in degrees
	var hue float64
	d := float64(hi - lo)
	switch hi {
	case r:
		hue = 60 * float64(g-bl) / d
	case g:
		hue = 120 + 60*float64(bl-r)/d
	default:
		hue = 240 + 60*float64(r-g)/d
	}
	if hue < 0 {
		hue += 360
	}
	switch {
	case hue < 15 || hue >= 340:
		return "red"
	case hue < 45:
		return "orange"
	case hue < 70:
		return "yellow"
	case hue < 170:
		return "green"
	case hue < 260:
		return "blue"
	default:
		return "purple"
	}
}

// block writes a block of the wiki.
func (c *converter) block(b *strings.Builder, name string, params map[string]any, body string, inline bool) {
	tag := "div"
	if inline {
		tag = "span"
	}
	if strings.HasPrefix(name, "import-") {
		c.needs["block:"+name] = true
	} else {
		c.needs["macro:"+name] = true
	}
	// Security: settings that hold a key or a password never travel
	clean := importfile.WithoutSecrets(params, func() {
		c.lose("setting of a macro that holds a key, a password or the address of a service (not carried over)")
	})
	data, _ := json.Marshal(clean) // a map of strings and maps of strings
	b.WriteString("<" + tag + ` data-macro="` + name + `" data-params="` + esc(string(data)) + `">` + body + "</" + tag + ">")
}

// missing writes the block for something without a place in the wiki.
func (c *converter) missing(b *strings.Builder, n *node, what string, inline bool) {
	// the list of losses must not hold content: a name that is not a
	// known one is not printed
	c.lose("element " + elementName(n.name) + " (kept as " + importfile.BlockMissing + ")")
	c.block(b, importfile.BlockMissing, map[string]any{"source": what, "attributes": n.attrs}, c.inner(n, inline), inline)
}

// macroParams reads the parameters of a macro: text, or the address of
// what a parameter refers to.
func (c *converter) macroParams(n *node) map[string]string {
	params := map[string]string{}
	for _, k := range n.kids {
		name, ok := "", false
		switch k.name {
		case "ac:parameter":
			name, ok = k.attr("ac:name"), true
		case "ac:default-parameter":
			ok = true
		}
		if !ok {
			continue
		}
		value := strings.TrimSpace(k.plain())
		if ref := c.target(k); ref != "" {
			value = ref
		} else if a := k.child("a"); a != nil && safeURL(a.attrs["href"]) {
			// a parameter that holds a link written as HTML (user macros
			// do that): the address is the value, not the text of the link
			value = a.attrs["href"]
		}
		params[name] = value
	}
	return params
}

// target returns the import address of the first reference inside a node
// (page, file, person, space), or "".
func (c *converter) target(n *node) string {
	for _, k := range n.kids {
		switch k.name {
		case "ri:page":
			if ref := c.res.page(k.attr("ri:space-key"), k.attr("ri:content-title")); ref != "" {
				return importfile.RefPrefix + "ref/" + ref
			}
		case "ri:blog-post":
			if ref := c.res.post(k.attr("ri:space-key"), k.attr("ri:content-title")); ref != "" {
				return importfile.RefPrefix + "ref/" + ref
			}
		case "ri:attachment":
			pageRef, other := "", false
			if p := k.child("ri:page"); p != nil {
				pageRef, other = c.res.page(p.attr("ri:space-key"), p.attr("ri:content-title")), true
			} else if p := k.child("ri:blog-post"); p != nil {
				pageRef, other = c.res.post(p.attr("ri:space-key"), p.attr("ri:content-title")), true
			} else if e := k.child("ri:content-entity"); e != nil {
				// the page the file hangs on, named by its id
				pageRef, other = c.res.byID(e.attr("ri:content-id")), true
			}
			if other && pageRef == "" {
				// the file of a page outside the export: never the file
				// with the same name of the current page
				continue
			}
			if ref := c.res.file(pageRef, k.attr("ri:filename")); ref != "" {
				return importfile.RefPrefix + "file/" + ref
			}
		case "ri:content-entity":
			if ref := c.res.byID(k.attr("ri:content-id")); ref != "" {
				return importfile.RefPrefix + "ref/" + ref
			}
		case "ri:user":
			if ref := c.res.user(k.attr("ri:userkey")+k.attr("ri:account-id"), k.attr("ri:username")); ref != "" {
				return importfile.RefPrefix + "user/" + ref
			}
		case "ri:space":
			if ref := c.res.space(k.attr("ri:space-key")); ref != "" {
				return importfile.RefPrefix + "ref/" + ref
			}
		case "ri:url":
			if v := k.attr("ri:value"); safeURL(v) {
				return v
			}
		default:
			if r := c.target(k); r != "" {
				return r
			}
		}
	}
	return ""
}

// safeURL reports whether an address is one the wiki keeps as it is.
func safeURL(v string) bool { return len(v) <= 2000 && urlForm.MatchString(v) }

// limitsReaders matches names of macros that say they limit who sees
// their content (an "authors only" block, a "hide from" container). It is
// only used for macros no mapping knows.
var limitsReaders = regexp.MustCompile(`(?i)only|hid(e|den)|restrict|privat|secret|confidential|internal|visib|protect|permission|admin|staff|anonym|logged|authori[sz]|authors?[-_]|editors?[-_]`)

var codeLang = regexp.MustCompile(`^[A-Za-z0-9+#._-]{1,30}$`)

// macro converts one macro of the source.
func (c *converter) macro(b *strings.Builder, n *node, inline bool) {
	name := n.attr("ac:name")
	params := c.macroParams(n)
	body, plainBody := "", ""
	// a macro with parts renders its body part by part (see parts)
	withParts := false
	if mm := c.macros[name]; mm != nil && mm.Parts != nil && mm.As == "" && c.wiki.Macro(mm.Target) != nil {
		withParts = true
	}
	if rb := n.child("ac:rich-text-body"); rb != nil && !withParts {
		body = c.inner(rb, false)
	} else if pb := n.child("ac:plain-text-body"); pb != nil {
		plainBody = pb.plain()
		body = esc(plainBody)
	}

	switch name {
	case "code", "noformat":
		// a code block of the wiki text: <pre data-lang><code>
		// the info of the block: the language, then "lines" for line numbers
		info := ""
		if lang := strings.ToLower(params["language"]); codeLang.MatchString(lang) && lang != "none" {
			if to, ok := codeLanguages[lang]; ok {
				lang = to
			}
			info = lang
		}
		if params["linenumbers"] == "true" {
			info = strings.TrimSpace(info + " lines")
		}
		var code strings.Builder
		code.WriteString("<pre")
		if info != "" {
			code.WriteString(` data-lang="` + info + `"`)
		}
		code.WriteString("><code>" + body + "</code></pre>")
		title := strings.TrimSpace(params["title"])
		switch {
		case params["collapse"] == "true" && c.wiki.Macro("expand") != nil:
			// collapsed code opens on a click, under its title
			if title == "" {
				title = "Code"
			}
			c.block(b, "expand", map[string]any{"title": title}, code.String(), false)
		case title != "":
			b.WriteString("<p><strong>" + esc(title) + "</strong></p>" + code.String())
		default:
			b.WriteString(code.String())
		}
		for p, v := range params {
			switch p {
			case "language", "linenumbers", "title", "collapse":
			default:
				if v != "" {
					c.lose("parameter " + name + "/" + p)
				}
			}
		}
		return
	case "view-file", "viewpdf":
		if !c.pdf(b, n, params) {
			// no PDF, or the file is not in the export: the wiki has no
			// preview for other files yet
			c.lose("macro " + identifier(kMacroName, name) + " for a file that is no PDF of the export (kept as " + importfile.BlockMissing + ")")
			c.block(b, importfile.BlockMissing, map[string]any{"source": "macro " + name, "params": params}, "", false)
		}
		return
	case "html", "html-include":
		c.rawHTML = true
		c.block(b, importfile.BlockRawHTML, map[string]any{"source": name, "html": plainBody, "address": params["url"]}, "", false)
		return
	case "section":
		var cells, widths []string
		for _, k := range descendants(n.child("ac:rich-text-body"), "column") {
			cells = append(cells, c.inner(k.child("ac:rich-text-body"), false))
			widths = append(widths, c.macroParams(k)["width"])
		}
		if len(cells) < 2 {
			// a section without columns, or with one, is a plain container
			b.WriteString(body)
			return
		}
		if len(cells) > 5 {
			c.lose("section with more than 5 columns (the grid wraps after 5)")
		}
		grid := map[string]any{"desktop": itoa(min(len(cells), 5)), "_import": map[string]any{"source": "section", "widths": widths, "params": params}}
		if w := gridShares(widths); w != "" && len(cells) <= 5 && c.gridHasWidths() {
			grid["widths"] = w
		}
		c.block(b, "grid", grid, strings.Join(cells, "<hr>"), false)
		return
	case "details":
		names, keys := c.details(n, params)
		if c.wiki.Macro("pageproperties") != nil && len(names) > 0 {
			// the rows are properties of the element now; at their place
			// the block of the wiki shows them (hidden: nothing is shown)
			if params["hidden"] != "true" {
				c.block(b, "pageproperties", map[string]any{"show": "all", "layout": "table",
					"_import": map[string]any{"source": "details", "group": params["id"], "names": names, "keys": keys}}, "", false)
			}
			return
		}
	case "mail-form":
		if c.formPrefix != "" && c.form(b, n, params, body) {
			return
		}
	case "roadmap":
		if c.roadmap(b, params, inline) {
			return
		}
	case "column":
		// a column outside a section has no effect in the source either
		b.WriteString(body)
		return
	}

	// a query that holds the filters of a list is split into filters
	var filters map[string]any
	var cqlFilters []cqlFilter
	var cqlOrder *cqlSort
	cqlComplete := true
	mm := c.macros[name]
	_, isList := listMacros[name]
	isList = isList && mm != nil && mm.Target != "" && c.wiki.Macro(mm.Target) != nil && mm.State != StateMissing
	if q := params["cql"]; q != "" {
		cqlFilters, cqlOrder, cqlComplete = parseCQL(q)
		// without a block that sorts, the order is a part that is lost
		filters = map[string]any{"filters": cqlFilters, "complete": cqlComplete && (cqlOrder == nil || isList)}
		if !cqlComplete && !isList {
			c.lose("query of a list that is not understood in full (kept as text)")
		}
	}
	if mm != nil && mm.As != "" && c.special(b, n, mm, params, body, plainBody, inline) {
		return
	}
	if mm == nil || mm.Target == "" || c.wiki.Macro(mm.Target) == nil || mm.State == StateMissing {
		c.lose("macro " + identifier(kMacroName, name) + " (kept as " + importfile.BlockMissing + ")")
		missing := map[string]any{"source": "macro " + name, "params": params}
		if mm == nil && strings.TrimSpace(body) != "" && limitsReaders.MatchString(name) {
			// Security: nobody has described this macro, and its name says
			// that it limits who sees its content. Until someone decides,
			// only editors see the content.
			missing["restricted"] = true
			c.lose("unknown macro whose name says that it limits who sees its content (shown to editors only until decided)")
		}
		if filters != nil {
			missing["query"] = filters
		}
		c.block(b, importfile.BlockMissing, missing, body, inline && body == "")
		return
	}
	target := c.wiki.Macro(mm.Target)
	out := map[string]any{}
	lost := map[string]string{}
	for p, v := range params {
		to, ok := mm.Params[p]
		switch {
		case !ok && v == "":
			// a parameter without a value says nothing: nothing is lost
		case !ok:
			lost[p] = v
			c.lose("parameter " + identifier(kMacroName, name) + "/" + identifier(kParamName, p))
		case to != DroppedParam:
			if values := mm.Values[p]; values != nil {
				key := strings.ToLower(v)
				if _, known := values[key]; !known {
					key = "*"
				}
				if to2, known := values[key]; known {
					if to2 != v {
						lost[p] = v
					}
					v = to2
				}
			}
			out[to] = c.paramValue(target.Param(to), to, v)
		}
	}
	for k, v := range mm.Set {
		if _, given := out[k]; !given {
			out[k] = v
		}
	}
	if name == "panel" {
		c.panelLook(target, params, out)
	}
	if name == "status-handy" && target.Param("color") != nil {
		// the app keeps the colours of its statuses in its own tables;
		// when the export holds them, the status gets the nearest colour
		// of the wiki, and the exact colours travel with the block
		bg, fg, outline := c.res.statusColours(params["id"], params["Status"])
		c.statusSeen++
		if bg != "" {
			c.statusColoured++
			out["color"] = statusColour(bg)
			lost["background"] = bg
			if fg != "" {
				lost["colour"] = fg
			}
			if outline {
				lost["outline"] = "true"
			}
		}
	}
	for to, d := range mm.Derived {
		key := strings.ToLower(params[d.From])
		if _, known := d.Values[key]; !known {
			key = "*"
		}
		if v, known := d.Values[key]; known {
			out[to] = v
		}
	}
	if mm.BodyTo != "" {
		if plainBody == "" { // a formatted body: its text
			if rb := n.child("ac:rich-text-body"); rb != nil {
				plainBody = strings.Join(strings.Fields(rb.plain()), " ")
			}
		}
		out[mm.BodyTo] = strings.TrimSpace(plainBody)
		body = ""
	}
	if mm.Parts != nil {
		body = c.parts(n, mm.Parts, out, target)
		if body == "" {
			// no part at all: the macro built its content itself (a list
			// of pages, for example); an empty block would hide that
			c.lose("macro " + identifier(kMacroName, name) + " without parts (kept as " + importfile.BlockMissing + ")")
			c.block(b, importfile.BlockMissing, map[string]any{"source": "macro " + name, "params": params}, "", false)
			return
		}
	}
	// blocks that show a part of the page tree: the page they start at
	// became a category
	if target.Param("category") != nil && out["category"] == nil && treeMacros[name] {
		if ref := c.treeRoot(params["root"] + params["rootPage"] + params["page"] + params[""]); ref != "" {
			out["category"] = importfile.RefPrefix + "ref/" + ref
		}
	}
	// the posts of a space lie in a category of their own; the source of
	// the list is written in the text form of the wiki ("category:<id>")
	if name == "blog-posts" && target.Param("source") != nil && out["source"] == nil {
		if ref := c.res.blog(""); ref != "" {
			out["source"] = "category:" + importfile.RefPrefix + "ref/" + ref
		}
	}
	// a list of pages: where it looks and what it asks, in the text forms
	// of the wiki
	if isList {
		complete, usable := c.list(name, target, params, cqlFilters, cqlOrder, cqlComplete, out)
		switch {
		case !usable:
			// nothing of the question was understood: a list of every
			// page would stand where the source showed a few
			missing := map[string]any{"source": "macro " + name, "params": params}
			if c.foreignList {
				c.foreignList = false
				c.lose("list " + identifier(kMacroName, name) + " of pages in a space outside the export (kept as " + importfile.BlockMissing + " until that space is imported as well)")
				missing["reason"] = "space outside the export"
			} else {
				c.lose("list " + identifier(kMacroName, name) + " whose question is not understood (kept as " + importfile.BlockMissing + ")")
			}
			if filters != nil {
				filters["complete"] = false
				missing["query"] = filters
			}
			c.block(b, importfile.BlockMissing, missing, "", false)
			return
		case !complete:
			c.lose("list " + identifier(kMacroName, name) + " whose question the wiki cannot ask in full (it can show more pages than in the source; the question travels with the block)")
			if filters == nil {
				filters = map[string]any{}
			}
			filters["complete"] = false
		default:
			filters = nil // everything is said in the parameters of the block
		}
	}
	if mm.State == StateDesign {
		// the wiki has the block, but not yet everything that was decided
		// for it: all parameters of the source travel with the block, so
		// that a later version of the wiki can still use them
		c.lose("macro " + identifier(kMacroName, name) + " (converted to " + mm.Target + "; the planned extension of the wiki is not there yet)")
		out["_import"] = map[string]any{"source": name, "params": params, "open": true}
	} else if len(lost) > 0 {
		out["_import"] = map[string]any{"source": name, "params": lost}
	}
	if filters != nil {
		out["_import_query"] = filters
	}
	if !target.HasBody {
		if strings.TrimSpace(body) != "" {
			c.lose("body of macro " + identifier(kMacroName, name))
			out["_import_body"] = body
		}
		body = ""
	}
	c.block(b, mm.Target, out, body, target.Inline)
}

// parts builds the body of a block with parts from the part macros inside
// a macro: every part starts with its title as a heading, the parts are
// separated by a horizontal line. A block that needs a name for screen
// readers gets the title of its first part.
func (c *converter) parts(n *node, pm *PartsMapping, out map[string]any, target *capabilities.Macro) string {
	var parts []string
	first := ""
	var walk func(*node)
	walk = func(parent *node) {
		for _, k := range parent.kids {
			isMacro := k.name == "ac:structured-macro" || k.name == "ac:macro"
			switch {
			case isMacro && slices.Contains(pm.Macros, k.attr("ac:name")):
				title := c.macroParams(k)[pm.Title]
				if first == "" {
					first = title
				}
				inner := ""
				if rb := k.child("ac:rich-text-body"); rb != nil {
					inner = c.inner(rb, false)
				}
				// tabs and accordions name their parts by the heading; a
				// part without a title gets its number
				if title == "" && (target.Name == "tabs" || target.Name == "accordion") {
					title = strconv.Itoa(len(parts) + 1)
				}
				if title != "" {
					inner = "<h3>" + esc(title) + "</h3>" + inner
				}
				if pm.Link != "" {
					inner += c.partLink(k, pm.Link)
				}
				parts = append(parts, inner)
			case k.name == "p" || k.name == "div" || k.name == "ac:rich-text-body":
				walk(k) // editors wrap the part macros in paragraphs
			case k.name == "" && strings.TrimSpace(k.text) == "":
			case isMacro || k.name == "" || htmlElements[k.name]:
				if strings.TrimSpace(k.plain()) != "" {
					c.lose("content between the parts of " + identifier(kMacroName, n.attr("ac:name")))
				}
			}
		}
	}
	if rb := n.child("ac:rich-text-body"); rb != nil {
		walk(rb)
	}
	if target.Param("label") != nil && out["label"] == nil && first != "" {
		out["label"] = first
	}
	return strings.Join(parts, "<hr>")
}

// layoutShares are the shares of the cells of the page layouts of the
// source with cells of different widths, in the form of the grid ("1 2").
var layoutShares = map[string]string{"two_left_sidebar": "1 2", "two_right_sidebar": "2 1", "three_with_sidebars": "1 2 1"}

func (c *converter) gridHasWidths() bool {
	g := c.wiki.Macro("grid")
	return g != nil && g.Param("widths") != nil
}

var columnWidth = regexp.MustCompile(`^(\d{1,4})(?:\.\d+)?\s*(px|%)?$`)

// gridShares turns the widths of the columns of a section (all in pixels
// or all in percent) into the shares of the grid: whole numbers from 1 to
// 5, the narrowest column keeping at least a fifth of the row (the rule
// of the wiki). "" when the widths are not all given or do not fit.
func gridShares(widths []string) string {
	nums, unit := make([]float64, len(widths)), ""
	for i, w := range widths {
		m := columnWidth.FindStringSubmatch(strings.ToLower(strings.TrimSpace(w)))
		if m == nil || i > 0 && m[2] != unit {
			return ""
		}
		unit = m[2]
		n, _ := strconv.Atoi(m[1])
		if n == 0 {
			return ""
		}
		nums[i] = float64(n)
	}
	lo := slices.Min(nums)
	shares, same, least, sum := make([]string, len(nums)), true, 5, 0
	for i, n := range nums {
		s := min(int(n/lo+0.5), 5)
		shares[i], least, sum = strconv.Itoa(s), min(least, s), sum+s
		same = same && s == 1
	}
	if same || float64(least)/float64(sum)*5 < 1 {
		return ""
	}
	return strings.Join(shares, " ")
}

// codeLanguages are names of languages of the source that the code block
// of the wiki knows under another name.
var codeLanguages = map[string]string{
	"js": "javascript", "c#": "csharp", "cs": "csharp", "py": "python", "sh": "bash", "shell": "bash",
	"yml": "yaml", "html/xml": "xml", "html": "xml", "ts": "typescript", "rb": "ruby", "ps": "powershell",
	"powershell": "powershell", "actionscript3": "actionscript", "text": "plaintext", "plain": "plaintext",
}

// pdf shows an attached PDF with the block of the wiki for PDF files.
// Other kinds of files (office documents) have no preview block yet.
func (c *converter) pdf(b *strings.Builder, n *node, params map[string]string) bool {
	if c.wiki.Macro("pdf") == nil {
		return false
	}
	for _, k := range n.kids {
		if k.name != "ac:parameter" || k.attr("ac:name") != "name" {
			continue
		}
		att := k.child("ri:attachment")
		if att == nil || !strings.HasSuffix(strings.ToLower(att.attr("ri:filename")), ".pdf") {
			return false
		}
		ref := c.target(k)
		if !strings.HasPrefix(ref, importfile.RefPrefix+"file/") {
			return false
		}
		out := map[string]any{"medium": ref}
		if page := params["page"]; digits.MatchString(page) {
			out["page"] = page
		}
		lost := map[string]string{}
		for p, v := range params {
			if p != "name" && p != "page" && v != "" {
				lost[p] = v
			}
		}
		if len(lost) > 0 {
			out["_import"] = map[string]any{"source": "view-file", "params": lost}
		}
		c.block(b, "pdf", out, "", false)
		return true
	}
	return false
}

// partLink writes the link a part leads to as its last paragraph. The
// parameter holds a link of the storage format or an address.
func (c *converter) partLink(part *node, param string) string {
	for _, k := range part.kids {
		if k.name != "ac:parameter" || k.attr("ac:name") != param {
			continue
		}
		var b strings.Builder
		if l := k.child("ac:link"); l != nil {
			c.link(&b, l)
		} else if v := c.macroParams(part)[param]; safeURL(v) {
			b.WriteString(`<a href="` + esc(c.address(v)) + `">` + esc(v) + `</a>`)
		}
		if b.Len() == 0 {
			return ""
		}
		return "<p>" + b.String() + "</p>"
	}
	return ""
}

// pages builds the parts of a block from the pages a body links to: each
// part is named like its page and shows it (block include).
func (c *converter) pages(n *node) (body, first string) {
	var parts []string
	var walk func(*node)
	walk = func(parent *node) {
		for _, k := range parent.kids {
			if k.name != "ac:link" {
				walk(k)
				continue
			}
			title := linkTitle(k)
			if title == "" {
				continue
			}
			if first == "" {
				first = title
			}
			var b strings.Builder
			b.WriteString("<h3>" + esc(title) + "</h3>")
			if ref := c.target(k); strings.HasPrefix(ref, importfile.RefPrefix+"ref/") {
				c.block(&b, "include", map[string]any{"page": ref}, "", false)
			} else {
				c.link(&b, k) // outside the export: the link is kept, marked
			}
			parts = append(parts, b.String())
		}
	}
	if rb := n.child("ac:rich-text-body"); rb != nil {
		walk(rb)
	}
	return strings.Join(parts, "<hr>"), first
}

// special converts the macros that do not simply become a block. It
// reports whether it wrote the macro.
func (c *converter) special(b *strings.Builder, n *node, mm *MacroMapping, params map[string]string, body, plainBody string, inline bool) bool {
	name := mm.Source
	safe := identifier(kMacroName, name)
	switch mm.As {
	case AsUnwrap:
		if mm.State != StateMapped {
			c.lose("macro " + safe + " (content kept, its effect is lost)")
		}
		b.WriteString(body)
	case AsHidden, AsRestricted:
		key := "hidden"
		if mm.As == AsRestricted {
			key = "restricted"
			c.lose("macro " + safe + " (limits who sees its content: shown to editors only until decided)")
		} else if mm.State != StateMapped {
			c.lose("macro " + safe + " (kept in the page, not shown)")
		}
		c.block(b, importfile.BlockMissing, map[string]any{"source": "macro " + name, "params": params, key: true}, body, inline && body == "")
	case AsPages:
		target := c.wiki.Macro(mm.Target)
		parts, first := c.pages(n)
		if target == nil || parts == "" {
			c.lose("macro " + safe + " without links to pages (kept as " + importfile.BlockMissing + ")")
			c.block(b, importfile.BlockMissing, map[string]any{"source": "macro " + name, "params": params}, body, false)
			return true
		}
		out := map[string]any{}
		if target.Param("label") != nil {
			out["label"] = first
		}
		lost := map[string]string{}
		for p, v := range params {
			if _, ok := mm.Params[p]; !ok && v != "" {
				lost[p] = v
				c.lose("parameter " + safe + "/" + identifier(kParamName, p))
			}
		}
		if len(lost) > 0 {
			out["_import"] = map[string]any{"source": name, "params": lost}
		}
		c.block(b, mm.Target, out, parts, false)
	case AsPart:
		// outside its container a part is plain content
		c.lose("macro " + safe + " outside its container (content kept)")
		b.WriteString(body)
	case AsElement:
		b.WriteString("<" + mm.Element + ">" + body + "</" + mm.Element + ">")
		if len(params) > 0 {
			c.lose("parameters of macro " + safe)
		}
	case AsText:
		b.WriteString(esc(mm.Text))
	case AsCode:
		b.WriteString("<pre")
		lang := strings.ToLower(params["language"])
		if lang == "" {
			lang = mm.Lang
		}
		if codeLang.MatchString(lang) && lang != "none" {
			b.WriteString(` data-lang="` + lang + `"`)
		}
		b.WriteString("><code>" + esc(plainBody) + "</code></pre>")
		if mm.State != StateMapped {
			c.lose("macro " + safe + " (its text is kept as code, not shown as in the source)")
		}
	case AsMarkdown:
		root, err := parseBody(markdownToStorage(plainBody))
		if err != nil {
			return false
		}
		c.children(b, root, false)
	case AsDiagram:
		// the diagram can live on another page: named by title and space,
		// or by the number the page had in the source
		pageRef := ""
		if params["page"] != "" {
			pageRef = c.res.page(params["space"], params["page"])
		} else if digitsID.MatchString(params["pageId"]) {
			pageRef = "e-" + params["pageId"]
		}
		file := ""
		for _, p := range mm.Preview {
			if v := params[p]; v != "" {
				if file = c.res.file(pageRef, v+".png"); file == "" && pageRef != "" {
					file = c.res.file("", v+".png")
				}
				break
			}
		}
		img := ""
		if file != "" {
			img = `<img src="` + importfile.RefPrefix + "file/" + file + `" alt="">`
			c.lose("macro " + safe + " (shown as its picture; the diagram itself stays attached and cannot be edited in the wiki)")
		} else {
			c.lose("macro " + safe + " (kept as " + importfile.BlockMissing + "; no picture of the diagram in the export)")
		}
		c.block(b, importfile.BlockMissing, map[string]any{"source": "macro " + name, "params": params, "diagram": true}, img, false)
	case AsLanguage:
		// outside the top level of a page the languages cannot become
		// translations of the page: the content stays, marked
		lang := mm.Lang
		if lang == "" {
			lang = params["language"]
		}
		c.lose("macro " + safe + " inside other content (kept as " + importfile.BlockMissing + ")")
		c.block(b, importfile.BlockMissing, map[string]any{"source": "macro " + name, "params": params, "lang": lang}, body, false)
	default:
		return false
	}
	return true
}

// details reads the page properties of the source: a table with the name
// in the first cell of a row and the value in the second, or a row of
// names above a row of values. They become properties of the element; the
// box itself is converted like every other macro.
func (c *converter) details(n *node, params map[string]string) (names, keys []string) {
	table := findElement(n.child("ac:rich-text-body"), "table", 0)
	if table == nil {
		return nil, nil
	}
	var rows [][]*node
	var collect func(*node)
	collect = func(parent *node) {
		for _, k := range parent.kids {
			switch k.name {
			case "tbody", "thead":
				collect(k)
			case "tr":
				var cells []*node
				for _, cell := range k.kids {
					if cell.name == "th" || cell.name == "td" {
						cells = append(cells, cell)
					}
				}
				rows = append(rows, cells)
			}
		}
	}
	collect(table)
	// the values are rendered a second time here: count their losses once
	losses, needs, seen, coloured := c.losses, c.needs, c.statusSeen, c.statusColoured
	c.losses, c.needs = map[string]int{}, map[string]bool{}
	defer func() { c.losses, c.needs, c.statusSeen, c.statusColoured = losses, needs, seen, coloured }()
	add := func(name, value *node) {
		if key := strings.Join(strings.Fields(name.plain()), " "); key != "" {
			c.props = append(c.props, importfile.Property{Group: params["id"], Name: key, Value: strings.TrimSpace(c.inner(value, true)), Hidden: params["hidden"] == "true"})
			// the key the property gets in the wiki; reports name their
			// columns by it
			importfile.SetPropertyKeys(c.props)
			names = append(names, key)
			keys = append(keys, c.props[len(c.props)-1].Key)
		}
	}
	across := len(rows) >= 2 && len(rows[0]) > 0
	for _, cell := range rows[0:min(1, len(rows))] {
		for _, k := range cell {
			across = across && k.name == "th"
		}
	}
	if across && len(rows[0]) != 1 {
		for i, name := range rows[0] {
			if i < len(rows[1]) {
				add(name, rows[1][i])
			}
		}
		return names, keys
	}
	for _, cells := range rows {
		if len(cells) >= 2 {
			add(cells[0], cells[1])
		}
	}
	return names, keys
}

func findElement(n *node, name string, depth int) *node {
	if n == nil || depth > 50 {
		return nil
	}
	for _, k := range n.kids {
		if k.name == name {
			return k
		}
		if found := findElement(k, name, depth+1); found != nil {
			return found
		}
	}
	return nil
}

// treeMacros show pages below a page.
var treeMacros = setOf(`children pagetree pagetreesearch`)

// treeRoot returns the ref of the category a block that shows a part of
// the page tree starts at. The source names a page: by title ("Page" or
// "KEY:Page"), by a link, or by a word: "@self" (the page itself),
// "@parent", "@home" (the home page of the space) and "@none" (all pages
// of the space).
func (c *converter) treeRoot(root string) string {
	root = strings.TrimSpace(root)
	switch strings.ToLower(root) {
	case "", "@self":
		return c.res.categoryOf("", "")
	case "@parent":
		return c.res.parentCategory()
	case "@home", "@none":
		return c.res.space(c.res.currentSpace())
	}
	if page, ok := strings.CutPrefix(root, importfile.RefPrefix+"ref/"); ok {
		// a link to a page: the category the page stands for, or the one
		// it lies in when nothing is below it (as for a page by title)
		if own := c.res.ownCategory(page); own != "" {
			return own
		}
		return c.res.categoryIn(page)
	}
	if strings.HasPrefix(root, "@") || strings.HasPrefix(root, importfile.RefPrefix) {
		return c.res.categoryOf("", "")
	}
	space, title := "", root
	if i := strings.Index(root, ":"); i > 0 && c.res.space(root[:i]) != "" {
		space, title = root[:i], root[i+1:]
	}
	return c.res.categoryOf(space, title)
}

// paramValue fits a value to a parameter of the wiki: options are matched
// without regard to case; a parameter that names a person, a page or a
// category gets the address the import replaces.
func (c *converter) paramValue(p *capabilities.Param, name, v string) string {
	if strings.HasPrefix(v, importfile.RefPrefix) {
		return v
	}
	switch name {
	case "user":
		if ref := c.res.user("", v); ref != "" && v != "" {
			return importfile.RefPrefix + "user/" + ref
		}
	case "page":
		space, title := "", v
		if i := strings.Index(v, ":"); i > 0 && c.res.space(v[:i]) != "" {
			space, title = v[:i], v[i+1:]
		}
		if ref := c.res.page(space, title); ref != "" {
			return importfile.RefPrefix + "ref/" + ref
		}
	case "category":
		if ref := c.res.space(v); ref != "" {
			return importfile.RefPrefix + "ref/" + ref
		}
	}
	if p != nil && p.Type == "custom:icon" {
		// the name of an icon of another set: without the marks of its set
		// and in the form of the names of the wiki; the import of the wiki
		// finds the icon by this name or by its search words
		if n := iconName(v); n != "" {
			if n != v {
				c.icons = true
			}
			return n
		}
		return v
	}
	if p == nil || len(p.Options) == 0 {
		return v
	}
	for _, o := range p.Options {
		if strings.EqualFold(o, v) {
			return o
		}
	}
	if slices.Contains(p.Options, "red") && slices.Contains(p.Options, "blue") {
		// a colour written as CSS where the wiki offers names: the nearest
		if h := hexColour6(v); h != "" {
			if name := colourName(h); slices.Contains(p.Options, name) {
				return name
			}
			return ""
		}
	}
	if slices.Contains(p.Options, "s") && slices.Contains(p.Options, "m") && slices.Contains(p.Options, "l") {
		if size := sizeOption(v); size != "" && slices.Contains(p.Options, size) {
			return size
		}
	}
	return v
}

var (
	iconSetMarks = regexp.MustCompile(`^(fa[srlbd]?|glyphicon|aui-icon|aui-iconfont|icon|mdi|bi|ti)[ -]+`)
	iconForm     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	sizeForm     = regexp.MustCompile(`^(\d{1,3})(?:\.\d+)?\s*(px|pt|em|rem|x)?$`)
)

// iconName brings the name of an icon of a common set into the form of
// the names of the wiki: lower case, without the marks of the set
// ("fa fa-phone", "aui-iconfont-edit" -> "phone", "edit"); "" when the
// rest is not a name.
func iconName(v string) string {
	n := strings.ToLower(strings.TrimSpace(v))
	for iconSetMarks.MatchString(n) {
		n = iconSetMarks.ReplaceAllString(n, "")
	}
	n = strings.ReplaceAll(strings.ReplaceAll(n, "_", "-"), " ", "-")
	if !iconForm.MatchString(n) {
		return ""
	}
	return n
}

// sizeOption turns a size written as a length or a factor into one of
// the sizes s, m, l and xl ("" when it is not understood).
func sizeOption(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.TrimPrefix(strings.TrimPrefix(v, "fa-"), "icon-")
	switch v {
	case "xs", "sm", "small":
		return "s"
	case "md", "medium", "normal":
		return "m"
	case "lg", "large":
		return "l"
	case "xl", "xxl", "huge":
		return "xl"
	}
	m := sizeForm.FindStringSubmatch(v)
	if m == nil {
		return ""
	}
	n, _ := strconv.Atoi(m[1])
	switch m[2] {
	case "em", "rem", "x":
		n *= 16
	case "pt":
		n = n * 4 / 3
	}
	switch {
	case n < 16:
		return "s"
	case n < 24:
		return "m"
	case n < 40:
		return "l"
	}
	return "xl"
}

// descendants returns the macros with this name directly inside a body
// (white space and paragraphs around them are skipped).
func descendants(n *node, macro string) []*node {
	if n == nil {
		return nil
	}
	var out []*node
	for _, k := range n.kids {
		if (k.name == "ac:structured-macro" || k.name == "ac:macro") && k.attr("ac:name") == macro {
			out = append(out, k)
		}
	}
	return out
}

// link converts a link of the storage format.
func (c *converter) link(b *strings.Builder, n *node) {
	text := ""
	if lb := n.child("ac:link-body"); lb != nil {
		text = c.inner(lb, true)
	} else if pl := n.child("ac:plain-text-link-body"); pl != nil {
		text = esc(pl.plain())
	}
	href := c.target(n)
	anchor := n.attr("ac:anchor")
	if href == "" && anchor != "" && len(n.kids) == 0 || href == "" && anchor != "" && n.child("ri:page", "ri:attachment", "ri:user", "ri:space", "ri:url", "ri:blog-post", "ri:content-entity") == nil {
		href = "#"
	}
	if href == "" {
		// the target is not part of the export: the text stays, the
		// target travels in the block
		if text == "" {
			text = esc(linkTitle(n))
		}
		c.lose("link to something outside the export (kept as " + importfile.BlockMissing + ")")
		c.block(b, importfile.BlockMissing, map[string]any{"source": "link", "target": linkTarget(n)}, text, true)
		return
	}
	if anchor != "" && anchorName.MatchString(anchor) {
		href = strings.TrimSuffix(href, "#") + "#" + anchor
	}
	if text == "" {
		text = esc(linkTitle(n))
	}
	if strings.HasPrefix(href, importfile.RefPrefix+"user/") && !strings.HasPrefix(text, "@") {
		text = "@" + text
	}
	b.WriteString(`<a href="` + esc(c.address(href)) + `">` + text + `</a>`)
}

// linkTitle is the text of a link without a body: what it points to.
func linkTitle(n *node) string {
	for _, k := range n.kids {
		for _, a := range []string{"ri:content-title", "ri:filename", "ri:username", "ri:space-key", "ri:value"} {
			if v := k.attr(a); v != "" {
				return v
			}
		}
	}
	return n.attr("ac:anchor")
}

func linkTarget(n *node) map[string]string {
	out := map[string]string{}
	for _, k := range n.kids {
		if strings.HasPrefix(k.name, "ri:") {
			out["kind"] = strings.TrimPrefix(k.name, "ri:")
			for a, v := range k.attrs {
				out[strings.TrimPrefix(a, "ri:")] = v
			}
			// the page a file hangs on
			for _, in := range k.kids {
				if strings.HasPrefix(in.name, "ri:") {
					out["container-kind"] = strings.TrimPrefix(in.name, "ri:")
					for a, v := range in.attrs {
						out["container-"+strings.TrimPrefix(a, "ri:")] = v
					}
				}
			}
		}
	}
	return out
}

// image converts an image of the storage format.
func (c *converter) image(b *strings.Builder, n *node) {
	src := c.target(n)
	if src == "" {
		c.lose("image whose file is not in the export (kept as " + importfile.BlockMissing + ")")
		c.block(b, importfile.BlockMissing, map[string]any{"source": "image", "target": linkTarget(n), "attributes": n.attrs}, "", true)
		return
	}
	img := `<img src="` + esc(c.address(src)) + `" alt="` + esc(c.altText(n.attr("ac:alt"))) + `"`
	if _, ok := n.attrs["ac:alt"]; !ok {
		c.lose("image without alternative text")
	}
	for _, a := range []string{"width", "height"} {
		if v := n.attr("ac:" + a); digitsOnly.MatchString(v) {
			img += " " + a + `="` + v + `"`
		}
	}
	if v := n.attr("ac:title"); v != "" {
		if c.keepsValue("img", "title", v) {
			img += ` title="` + esc(v) + `"`
		} else {
			c.lose("attribute title on img with a value the wiki does not keep")
		}
	}
	img += ">"
	for a := range n.attrs {
		switch a {
		case "ac:alt", "ac:width", "ac:height", "ac:title", "ac:original-width", "ac:original-height", "ac:custom-width":
		default:
			c.lose("attribute " + elementAttr(a) + " on ac:image")
		}
	}
	if capt := n.child("ac:caption"); capt != nil {
		b.WriteString("<figure>" + img + "<figcaption>" + c.inner(capt, true) + "</figcaption></figure>")
		return
	}
	b.WriteString(img)
}

func elementAttr(a string) string {
	if htmlAttrs[a] || prefixedAttr.MatchString(a) {
		return a
	}
	return unknownAttr
}

// emoticons maps the names of the classic emoticons to characters.
var emoticons = map[string]string{
	"smile": "🙂", "sad": "🙁", "cheeky": "😛", "laugh": "😀", "wink": "😉", "thumbs-up": "👍", "thumbs-down": "👎",
	"information": "ℹ️", "tick": "✅", "cross": "❌", "warning": "⚠️", "plus": "➕", "minus": "➖", "question": "❓",
	"light-on": "💡", "light-off": "💡", "yellow-star": "⭐", "red-star": "⭐", "green-star": "⭐", "blue-star": "⭐",
	"heart": "❤️", "broken-heart": "💔",
}

func emoticon(n *node) string {
	if fb := n.attr("ac:emoji-fallback"); fb != "" && !strings.HasPrefix(fb, ":") {
		return fb
	}
	if ch, ok := emoticons[n.attr("ac:name")]; ok {
		return ch
	}
	if sn := n.attr("ac:emoji-shortname"); sn != "" {
		return sn
	}
	return ":" + n.attr("ac:name") + ":"
}

func itoa(n int) string { return strconv.Itoa(n) }
