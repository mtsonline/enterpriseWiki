package wordpress

import (
	"encoding/base64"
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// Page builders and many plugins write their layout as shortcodes into
// the content: a row with columns, a text, a button. The mapping names for
// each of them the way it is converted; this file holds the ways. Whatever
// a way cannot build falls back to the content of the shortcode, so the
// text is never lost.

// maxFormulaBytes limits one formula carried over.
const maxFormulaBytes = 20_000

var (
	headingTag = regexp.MustCompile(`\bh([2-6])\b`)
	numberForm = regexp.MustCompile(`^-?\d{1,9}(\.\d{1,6})?$`)
	idList     = regexp.MustCompile(`^[\d\s,]+$`)
)

// setting returns the first setting of the source that is set, from the
// names the mapping lists for a role.
func setting(m *Mapping, attrs map[string]string, role string) string {
	for _, name := range strings.Split(m.Params[role], "|") {
		if v := strings.TrimSpace(attrs[name]); name != "" && v != "" {
			return v
		}
	}
	return ""
}

// builderLink reads the address of a link. One page builder writes a link
// as "url:ADDRESS|title:…|target:…" with the address encoded.
func builderLink(v string) string {
	if strings.HasPrefix(v, "url:") || strings.Contains(v, "|url:") {
		for _, part := range strings.Split(v, "|") {
			if rest, ok := strings.CutPrefix(part, "url:"); ok {
				if u, err := url.QueryUnescape(rest); err == nil {
					return strings.TrimSpace(u)
				}
			}
		}
		return ""
	}
	return v
}

// address resolves a link of the source: to an element or a file of the
// import, or an address the wiki keeps; else "".
func (c *converter) address(v string) string {
	v = builderLink(v)
	if ref := c.res.link(v); ref != "" {
		return ref
	}
	if ref := c.res.file(v); ref != "" {
		return ref
	}
	if safeURL(v) {
		return v
	}
	return ""
}

// picture resolves a picture named by its number in the media library or
// by its address; "" when the file is not in the export.
func (c *converter) picture(v string) string {
	if itemID.MatchString(v) {
		return c.res.fileByID(v)
	}
	return c.res.file(v)
}

// partNodes returns the shortcodes inside that are parts, through the
// paragraphs an editor may have put around them.
func partNodes(nodes []*xhtml.Node, names map[string]bool, depth int) []*xhtml.Node {
	var out []*xhtml.Node
	if depth > 6 {
		return nil
	}
	for _, n := range nodes {
		if n.Type != xhtml.ElementNode {
			continue
		}
		switch {
		case isShortcode(n) && names[attrOf(n, "name")]:
			out = append(out, n)
		case n.Data == "p" || n.Data == "div":
			out = append(out, partNodes(siblings(n), names, depth+1)...)
		}
	}
	return out
}

func nameSet(list string) map[string]bool {
	set := map[string]bool{}
	for _, name := range strings.Split(list, "|") {
		if name != "" {
			set[name] = true
		}
	}
	return set
}

func shortcodeAttrs(n *xhtml.Node) map[string]string {
	attrs := map[string]string{}
	_ = json.Unmarshal([]byte(attrOf(n, "attrs")), &attrs)
	return attrs
}

// mapped converts a shortcode the mapping knows. It reports false when
// the shortcode stays a marked block.
// codeShortcodeLanguages are the shortcodes named like the language of
// their code; codeLanguage is the form of a language the wiki keeps.
var (
	codeShortcodeLanguages = map[string]bool{"php": true, "css": true, "js": true, "javascript": true, "html": true, "xml": true,
		"sql": true, "python": true, "bash": true, "java": true, "csharp": true, "cpp": true, "ruby": true, "perl": true}
	codeLanguage = regexp.MustCompile(`^[a-z0-9+#._-]{1,30}$`)
)

func (c *converter) mapped(b *strings.Builder, m *Mapping, name string, attrs map[string]string, inner []*xhtml.Node, inline bool, depth int) bool {
	render := func(nodes []*xhtml.Node) string {
		var in strings.Builder
		c.list(&in, nodes, inline, depth+1)
		return in.String()
	}
	safe := lossName(name)
	switch m.As {
	case AsHTML:
		b.WriteString(render(inner))
		c.lose("shortcode " + safe + " (content kept, layout of the page builder lost)")
	case AsColumn:
		// a column alone (its neighbours are handled as a row before)
		b.WriteString(render(inner))
		c.lose("shortcode " + safe + " (content kept, the columns are lost)")
	case AsDrop:
		c.lose("shortcode " + safe + " (only spacing or decoration; dropped)")
	case AsRestricted:
		// Security: the source shows this content to some people only.
		// Nobody but editors sees it until a person has decided.
		body := render(inner)
		c.lose("shortcode " + safe + " (limits who sees its content: shown to editors only until decided)")
		c.out(b, importfile.BlockMissing, map[string]any{"source": "shortcode " + name, "params": attrs, "restricted": true}, body, inline)
	case AsGrid:
		parts := []string{}
		cols := partNodes(inner, nameSet(m.Parts), 0)
		for _, col := range cols {
			c.used("["+attrOf(col, "name")+"]", sortedNames(shortcodeAttrs(col)))
			if s := strings.TrimSpace(render(siblings(col))); s != "" {
				parts = append(parts, s)
			}
		}
		usable := len(parts) >= 2 && !inline && c.wiki.Macro("grid") != nil
		for _, part := range parts {
			// a line inside a column would be read as the end of the part
			usable = usable && !strings.Contains(part, "<hr")
		}
		switch {
		case len(cols) == 0:
			b.WriteString(render(inner))
		case !usable:
			b.WriteString(strings.Join(parts, ""))
		default:
			c.out(b, "grid", map[string]any{"desktop": strconv.Itoa(min(len(parts), 5))}, strings.Join(parts, "<hr>"), false)
		}
		c.lose("shortcode " + safe + " (columns kept, widths and design of the page builder lost)")
	case AsParts:
		target := c.wiki.Macro(m.Target)
		panels := partNodes(inner, nameSet(m.Parts), 0)
		if target == nil || len(panels) == 0 || inline {
			b.WriteString(render(inner))
			c.lose("shortcode " + safe + " (content kept, one part after another)")
			return true
		}
		parts := []string{}
		for i, p := range panels {
			pa := shortcodeAttrs(p)
			c.used("["+attrOf(p, "name")+"]", sortedNames(pa))
			title := setting(m, pa, "title")
			if title == "" {
				title = strconv.Itoa(i + 1)
			}
			body := render(siblings(p))
			if strings.Contains(body, "<hr") {
				b.WriteString(render(inner))
				c.lose("shortcode " + safe + " (content kept, one part after another)")
				return true
			}
			parts = append(parts, "<h3>"+esc(title)+"</h3>"+body)
		}
		params := map[string]any{}
		if target.Param("label") != nil {
			params["label"] = setting(m, shortcodeAttrs(panels[0]), "title")
			if params["label"] == "" {
				params["label"] = name
			}
		}
		c.out(b, m.Target, params, strings.Join(parts, "<hr>"), false)
		c.lose("shortcode " + safe + " (became " + m.Target + "; design of the page builder lost)")
	case AsHeading:
		text := setting(m, attrs, "text")
		if text == "" && m.Params["text"] == "" {
			// the text of the heading is the content
			text, inner = strings.TrimSpace(plain(inner, 0)), nil
		}
		if text == "" {
			b.WriteString(render(inner))
			return true
		}
		level := "2"
		if v := setting(m, attrs, "level"); len(v) == 1 && v[0] >= '2' && v[0] <= '6' {
			level = v
		} else if t := headingTag.FindStringSubmatch(v); t != nil {
			level = t[1]
		}
		if inline {
			b.WriteString("<strong>" + esc(text) + "</strong>")
		} else {
			b.WriteString("<h" + level + ">" + esc(text) + "</h" + level + ">")
		}
		b.WriteString(render(inner))
	case AsCode:
		// what the editor read as tags is written back as text
		var code strings.Builder
		for _, n := range inner {
			switch {
			case n.Type == xhtml.TextNode:
				code.WriteString(n.Data)
			case n.Type == xhtml.CommentNode && strings.HasPrefix(n.Data, "?"):
				code.WriteString("<" + n.Data + ">") // the reader of HTML takes "<?php … ?>" for a comment
			default:
				_ = xhtml.Render(&code, n)
			}
		}
		text := strings.Trim(code.String(), "\n")
		if inline {
			b.WriteString("<code>" + esc(text) + "</code>")
		} else {
			// the info of the code block: the language (an attribute, or
			// the name of the shortcode itself), then "lines"
			lang := strings.ToLower(attrs["language"])
			if lang == "" {
				lang = strings.ToLower(attrs["lang"])
			}
			if lang == "" && codeShortcodeLanguages[name] {
				lang = name
			}
			info := ""
			if codeLanguage.MatchString(lang) {
				info = lang
			}
			if v := strings.ToLower(attrs["gutter"] + attrs["linenumbers"] + attrs["line_numbers"]); v == "true" || v == "1" || v == "on" {
				info = strings.TrimSpace(info + " lines")
			}
			b.WriteString("<pre")
			if info != "" {
				b.WriteString(` data-lang="` + info + `"`)
			}
			b.WriteString("><code>" + html.EscapeString(text) + "</code></pre>")
		}
	case AsTitled:
		if title := setting(m, attrs, "title"); title != "" && !inline {
			b.WriteString("<h3>" + esc(title) + "</h3>")
		} else if title != "" {
			b.WriteString("<strong>" + esc(title) + "</strong> ")
		}
		if pic := c.picture(setting(m, attrs, "image")); pic != "" {
			b.WriteString(`<img alt="` + esc(c.res.altOf(pic)) + `" src="` + esc(pic) + `">`)
		}
		b.WriteString(render(inner))
		if text, link := setting(m, attrs, "text"), c.address(setting(m, attrs, "link")); text != "" && link != "" {
			b.WriteString(`<p><a href="` + esc(link) + `">` + esc(text) + `</a></p>`)
		}
		c.lose("shortcode " + safe + " (title, content and link kept, design of the page builder lost)")
	case AsButton:
		text, link := setting(m, attrs, "text"), c.address(setting(m, attrs, "link"))
		if text == "" {
			text = strings.TrimSpace(plain(inner, 0))
		}
		switch {
		case text == "" || link == "":
			b.WriteString(render(inner))
			c.lose("shortcode " + safe + " (a button without a text or an address the wiki keeps; content kept)")
		case inline || c.wiki.Macro("button") == nil:
			b.WriteString(`<a href="` + esc(link) + `">` + esc(text) + `</a>`)
		default:
			c.out(b, "button", map[string]any{"text": text, "link": link, "look": "primary"}, "", false)
		}
	case AsImage:
		src := setting(m, attrs, "image")
		pic := c.picture(src)
		if pic == "" {
			// some builders put the picture into the content
			if body := render(inner); strings.Contains(body, "<img") {
				b.WriteString(body)
				return true
			}
			if safeURL(src) {
				pic = src
				c.lose("image that is not in the media library of the export (address kept)")
			} else {
				c.lose("shortcode " + safe + " (a picture that is not in the export; removed)")
				return true
			}
		}
		img := `<img alt="` + esc(setting(m, attrs, "alt")) + `" src="` + esc(pic) + `">`
		if link := c.address(setting(m, attrs, "link")); link != "" {
			img = `<a href="` + esc(link) + `">` + img + `</a>`
		}
		if inline {
			b.WriteString(img)
			return true
		}
		b.WriteString("<figure>" + img)
		if caption := setting(m, attrs, "title"); caption != "" {
			b.WriteString("<figcaption>" + esc(caption) + "</figcaption>")
		}
		b.WriteString("</figure>")
	case AsGallery:
		ids := setting(m, attrs, "ids")
		var pics strings.Builder
		if len(ids) <= 8000 && idList.MatchString(ids) {
			for _, id := range strings.Split(ids, ",") {
				if ref := c.res.fileByID(strings.TrimSpace(id)); ref != "" {
					pics.WriteString(`<figure><img alt="` + esc(c.res.altOf(ref)) + `" src="` + esc(ref) + `"></figure>`)
				}
			}
		}
		if pics.Len() == 0 {
			return false
		}
		b.WriteString(pics.String())
		c.lose("shortcode " + safe + " (the pictures follow one after another; layout of the gallery lost)")
	case AsEmbed:
		// a page of another site is never embedded without a decision
		src := setting(m, attrs, "address")
		if src == "" {
			src = strings.TrimSpace(plain(inner, 0))
		}
		params := map[string]any{"source": "shortcode " + name, "params": attrs}
		link := ""
		if ref := c.res.file(src); ref != "" {
			params["file"], link = ref, `<a href="`+esc(ref)+`">`+esc(ref[strings.LastIndex(ref, "/")+1:])+`</a>`
		} else if safeURL(src) {
			params["address"], link = src, `<a href="`+esc(src)+`">`+esc(src)+`</a>`
		}
		c.embed(params, embedKind(name))
		c.lose("shortcode " + safe + " (kept as " + importfile.BlockMissing + " with a link)")
		c.out(b, importfile.BlockMissing, params, link, inline)
	case AsRaw:
		// HTML or code a person wrote by hand: never shown as it is
		// without a decision
		raw := strings.TrimSpace(plain(inner, 0))
		if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil && len(raw) >= 8 {
			raw = string(decoded)
			if u, err := url.QueryUnescape(raw); err == nil {
				raw = u
			}
		} else {
			var sb strings.Builder
			for _, n := range inner {
				_ = xhtml.Render(&sb, n)
			}
			raw = strings.TrimSpace(sb.String())
		}
		c.lose("shortcode " + safe + " (kept as " + importfile.BlockRawHTML + ")")
		c.out(b, importfile.BlockRawHTML, map[string]any{"source": "shortcode " + name, "html": strings.ToValidUTF8(raw, "")}, "", inline)
	case AsMath:
		// the formula is text for the block math; it is never read as HTML
		tex := strings.TrimSpace(plain(inner, 0))
		if tex == "" || len(tex) > maxFormulaBytes || c.wiki.Macro("math") == nil {
			return false
		}
		display := "block"
		if inline {
			display = "inline"
		}
		c.out(b, "math", map[string]any{"tex": tex, "display": display, "_import": map[string]any{"source": "shortcode " + name, "params": attrs}}, "", inline)
		c.lose("shortcode " + safe + " (became math; how the old site drew the formula is not carried over)")
	case AsMacro:
		target := c.wiki.Macro(m.Target)
		if target == nil || (inline && !target.Inline) {
			return false
		}
		params := map[string]any{}
		for k, v := range m.Set {
			params[k] = v
		}
		for _, p := range target.Params {
			v := setting(m, attrs, p.Name)
			if v == "" {
				continue
			}
			switch p.Type {
			case "url":
				v = c.address(v)
			case "number":
				v = strings.TrimSuffix(v, "%")
				if !numberForm.MatchString(v) {
					v = ""
				}
			case "text":
				if len(v) > 300 {
					v = ""
				}
			default:
				v = "" // a kind of setting the conversion does not fill
			}
			if v != "" {
				params[p.Name] = v
			}
		}
		for _, p := range target.Params {
			if _, ok := params[p.Name]; p.Required && !ok {
				// without what the block needs the content stays as it is
				if title := setting(m, attrs, "title"); title != "" && !inline {
					b.WriteString("<h3>" + esc(title) + "</h3>")
				}
				b.WriteString(render(inner))
				c.lose("shortcode " + safe + " (a setting the block " + m.Target + " needs is missing; content kept)")
				return true
			}
		}
		body := ""
		if target.HasBody {
			body = render(inner)
		} else if strings.TrimSpace(plain(inner, 0)) != "" {
			return false // content the block has no place for
		}
		params["_import"] = map[string]any{"source": "shortcode " + name, "params": attrs}
		c.out(b, m.Target, params, body, inline)
		c.lose("shortcode " + safe + " (became " + m.Target + "; settings of the source kept for later)")
	default:
		return false
	}
	return true
}

func sortedNames(m map[string]string) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	return names
}
