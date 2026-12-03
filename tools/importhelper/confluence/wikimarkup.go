package confluence

import (
	"html"
	"regexp"
	"strconv"
	"strings"
)

// Bodies written before version 4 of the source are in its old wiki markup
// (body type 0): "h1. Title", "*bold*", "[text|Page]", "{toc}". wikiToStorage
// turns that markup into the storage format, so that one conversion (see
// convert.go) handles both. It covers headings, paragraphs, lists, tables,
// quotes, rules, text effects, links, images and macros; markup it does not
// know stays as text, so nothing is lost.

// wikiBodyMacros have a body that ends with the same name in braces.
var wikiBodyMacros = setOf(`info note tip warning panel quote expand section column excerpt color center details
	toc-zone div span table-plus deck card cloak composition-setup multi-excerpt multiexcerpt html`)

var (
	wikiVerbatim  = regexp.MustCompile(`(?s)\{(code|noformat)(:[^}\n]*)?\}(.*?)\{(?:code|noformat)\}`)
	wikiMacro     = regexp.MustCompile(`\{([a-zA-Z][a-zA-Z0-9_-]{0,40})(:[^}\n]*)?\}`)
	wikiHeading   = regexp.MustCompile(`^h([1-6])\.\s+(.*)$`)
	wikiListItem  = regexp.MustCompile(`^([*#-]+)\s+(.*)$`)
	wikiMono      = regexp.MustCompile(`\{\{(.+?)\}\}`)
	wikiLink      = regexp.MustCompile(`\[([^\]\n]+)\]`)
	wikiImage     = regexp.MustCompile(`!([^!\s|][^!|\n]*)(\|[^!\n]*)?!`)
	wikiBold      = regexp.MustCompile(`(^|[\s(>])\*(\S(?:[^*\n]*\S)?)\*($|[\s.,;:!?)<])`)
	wikiItalic    = regexp.MustCompile(`(^|[\s(>])_(\S(?:[^_\n]*\S)?)_($|[\s.,;:!?)<])`)
	wikiCite      = regexp.MustCompile(`\?\?(.+?)\?\?`)
	wikiHolder    = regexp.MustCompile("\x00(\\d+)\x00")
	wikiOnlyBlock = regexp.MustCompile("^\x00(\\d+)\x00$")
)

// wikiText holds the pieces already turned into markup while the rest of
// the text is still read; a piece stands in the text as \x00<number>\x00.
type wikiText struct {
	pieces []string
	block  []bool // the piece is a block, not part of a line
}

func (w *wikiText) hold(markup string, block bool) string {
	w.pieces = append(w.pieces, markup)
	w.block = append(w.block, block)
	return "\x00" + strconv.Itoa(len(w.pieces)-1) + "\x00"
}

func (w *wikiText) restore(s string) string {
	for wikiHolder.MatchString(s) {
		s = wikiHolder.ReplaceAllStringFunc(s, func(m string) string {
			i, _ := strconv.Atoi(m[1 : len(m)-1])
			return w.pieces[i]
		})
	}
	return s
}

func xmlEsc(s string) string { return html.EscapeString(s) }

// wikiMacroXML writes a macro in the storage format. params is the part
// after the colon: "a=b|c=d"; a first part without "=" is the default one.
func wikiMacroXML(name, params, body string, plain bool) string {
	var b strings.Builder
	b.WriteString(`<ac:structured-macro ac:name="` + xmlEsc(strings.ToLower(name)) + `">`)
	for i, p := range strings.Split(strings.TrimPrefix(params, ":"), "|") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		key, value, ok := strings.Cut(p, "=")
		if !ok {
			if i > 0 {
				continue
			}
			key, value = "", p
		}
		b.WriteString(`<ac:parameter ac:name="` + xmlEsc(strings.TrimSpace(key)) + `">` + xmlEsc(strings.TrimSpace(value)) + `</ac:parameter>`)
	}
	switch {
	case plain:
		b.WriteString(`<ac:plain-text-body><![CDATA[` + strings.ReplaceAll(body, "]]>", "]]]]><![CDATA[>") + `]]></ac:plain-text-body>`)
	case body != "":
		b.WriteString(`<ac:rich-text-body>` + body + `</ac:rich-text-body>`)
	}
	b.WriteString(`</ac:structured-macro>`)
	return b.String()
}

// wikiToStorage converts old wiki markup into the storage format.
func wikiToStorage(text string) string {
	w := &wikiText{}
	return w.restore(w.blocks(strings.ReplaceAll(text, "\r\n", "\n"), 0))
}

// blocks converts a piece of markup that holds whole lines.
func (w *wikiText) blocks(text string, depth int) string {
	text = strings.ReplaceAll(text, "\x00", "")
	// code and text without formatting first: nothing inside is markup
	text = wikiVerbatim.ReplaceAllStringFunc(text, func(m string) string {
		p := wikiVerbatim.FindStringSubmatch(m)
		params := p[2]
		if p[1] == "code" && params != "" && !strings.Contains(params, "=") {
			params = ":language=" + strings.TrimPrefix(params, ":")
		}
		return "\n" + w.hold(wikiMacroXML(p[1], params, strings.Trim(p[3], "\n"), true), true) + "\n"
	})
	// macros with a body, the innermost pair first
	for depth < 20 {
		found := false
		for _, loc := range wikiMacro.FindAllStringSubmatchIndex(text, -1) {
			name := strings.ToLower(text[loc[2]:loc[3]])
			if !wikiBodyMacros[name] {
				continue
			}
			rest := text[loc[1]:]
			end := strings.Index(strings.ToLower(rest), "{"+name+"}")
			if end < 0 {
				continue
			}
			// another opening of the same macro before the end: that one is inner
			if next := wikiMacro.FindStringSubmatchIndex(rest[:end]); next != nil && nestedSame(rest[:end], name) {
				continue
			}
			params := ""
			if loc[4] >= 0 {
				params = text[loc[4]:loc[5]]
			}
			body := rest[:end]
			var markup string
			if name == "html" {
				markup = wikiMacroXML(name, params, body, true)
			} else {
				markup = wikiMacroXML(name, params, w.blocks(body, depth+1), false)
			}
			text = text[:loc[0]] + "\n" + w.hold(markup, true) + "\n" + rest[end+len(name)+2:]
			found = true
			break
		}
		if !found {
			break
		}
	}

	var out strings.Builder
	var para []string
	flush := func() {
		if len(para) > 0 {
			out.WriteString("<p>" + strings.Join(para, "<br/>") + "</p>")
			para = nil
		}
	}
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " \t")
		trim := strings.TrimSpace(line)
		switch {
		case trim == "":
			flush()
		case wikiOnlyBlock.MatchString(trim) && w.isBlock(trim):
			flush()
			out.WriteString(trim)
		case wikiHeading.MatchString(trim):
			flush()
			m := wikiHeading.FindStringSubmatch(trim)
			out.WriteString("<h" + m[1] + ">" + w.inline(m[2]) + "</h" + m[1] + ">")
		case strings.HasPrefix(trim, "bq. "):
			flush()
			out.WriteString("<blockquote><p>" + w.inline(trim[4:]) + "</p></blockquote>")
		case trim == "----":
			flush()
			out.WriteString("<hr/>")
		case wikiListItem.MatchString(trim) && !strings.HasPrefix(trim, "--"):
			flush()
			j := i
			for j < len(lines) && wikiListItem.MatchString(strings.TrimSpace(lines[j])) {
				j++
			}
			out.WriteString(w.list(lines[i:j]))
			i = j - 1
		case strings.HasPrefix(trim, "|"):
			flush()
			j := i
			for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
				j++
			}
			out.WriteString(w.table(lines[i:j]))
			i = j - 1
		default:
			para = append(para, w.inline(trim))
		}
	}
	flush()
	return out.String()
}

func nestedSame(between, name string) bool {
	for _, m := range wikiMacro.FindAllStringSubmatch(between, -1) {
		if strings.EqualFold(m[1], name) && m[2] != "" {
			return true
		}
	}
	return false
}

func (w *wikiText) isBlock(holder string) bool {
	i, _ := strconv.Atoi(strings.Trim(holder, "\x00"))
	return i < len(w.block) && w.block[i]
}

// list converts the lines of one list; the markers say the level and kind
// ("**" second level with bullets, "*#" numbered inside bullets).
func (w *wikiText) list(lines []string) string {
	var b strings.Builder
	var open []string // the list elements that are open
	for _, l := range lines {
		m := wikiListItem.FindStringSubmatch(strings.TrimSpace(l))
		marks := m[1]
		if len(marks) > 10 {
			marks = marks[:10]
		}
		// close the levels that are deeper or of another kind
		keep := 0
		for keep < len(open) && keep < len(marks) && (open[keep] == "ol") == (marks[keep] == '#') {
			keep++
		}
		for len(open) > keep {
			b.WriteString("</li></" + open[len(open)-1] + ">")
			open = open[:len(open)-1]
		}
		if len(open) == len(marks) && len(open) > 0 {
			b.WriteString("</li>")
		}
		for len(open) < len(marks) {
			el := "ul"
			if marks[len(open)] == '#' {
				el = "ol"
			}
			b.WriteString("<" + el + ">")
			open = append(open, el)
			if len(open) < len(marks) {
				b.WriteString("<li>")
			}
		}
		b.WriteString("<li>" + w.inline(m[2]))
	}
	for len(open) > 0 {
		b.WriteString("</li></" + open[len(open)-1] + ">")
		open = open[:len(open)-1]
	}
	return b.String()
}

// table converts the lines of one table: "||head||head||", "|cell|cell|".
func (w *wikiText) table(lines []string) string {
	var b strings.Builder
	b.WriteString("<table><tbody>")
	for _, l := range lines {
		l = strings.TrimSpace(l)
		// links hold "|" too: they are out of the way first
		l = wikiLink.ReplaceAllStringFunc(l, func(m string) string { return w.hold(w.link(m[1:len(m)-1]), false) })
		b.WriteString("<tr>")
		for l != "" {
			el := "td"
			if strings.HasPrefix(l, "||") {
				el, l = "th", l[2:]
			} else {
				l = strings.TrimPrefix(l, "|")
			}
			end := strings.Index(l, "|")
			cell := l
			if end >= 0 {
				cell, l = l[:end], l[end:]
			} else {
				l = ""
			}
			if strings.TrimSpace(cell) == "" && l == "" {
				break // the sign that closes the row
			}
			b.WriteString("<" + el + ">" + w.inline(strings.TrimSpace(cell)) + "</" + el + ">")
		}
		b.WriteString("</tr>")
	}
	b.WriteString("</tbody></table>")
	return b.String()
}

// link writes a link: "text|target|tip" or only the target. A target is
// an address, "#anchor", "^file", "~user", "SPACE:Page" or "Page".
func (w *wikiText) link(inner string) string {
	parts := strings.Split(inner, "|")
	text, target := "", strings.TrimSpace(parts[0])
	if len(parts) > 1 {
		text, target = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	}
	body := ""
	if text != "" {
		body = `<ac:plain-text-link-body><![CDATA[` + strings.ReplaceAll(text, "]]>", "]] >") + `]]></ac:plain-text-link-body>`
	}
	anchor := ""
	switch {
	case urlForm.MatchString(target):
		if text == "" {
			text = target
		}
		return `<a href="` + xmlEsc(target) + `">` + xmlEsc(text) + `</a>`
	case strings.HasPrefix(target, "~"):
		return `<ac:link><ri:user ri:username="` + xmlEsc(target[1:]) + `"/>` + body + `</ac:link>`
	case strings.HasPrefix(target, "^"):
		return `<ac:link><ri:attachment ri:filename="` + xmlEsc(target[1:]) + `"/>` + body + `</ac:link>`
	}
	if i := strings.Index(target, "#"); i >= 0 {
		target, anchor = target[:i], target[i+1:]
	}
	attrs := ""
	if anchor != "" {
		attrs = ` ac:anchor="` + xmlEsc(anchor) + `"`
	}
	if target == "" {
		return `<ac:link` + attrs + `>` + body + `</ac:link>`
	}
	file := ""
	if i := strings.Index(target, "^"); i >= 0 {
		target, file = target[:i], target[i+1:]
	}
	page := `ri:content-title="` + xmlEsc(target) + `"`
	if i := strings.Index(target, ":"); i > 0 && !strings.ContainsAny(target[:i], " /") {
		page = `ri:space-key="` + xmlEsc(target[:i]) + `" ri:content-title="` + xmlEsc(target[i+1:]) + `"`
	}
	if file != "" {
		return `<ac:link><ri:attachment ri:filename="` + xmlEsc(file) + `"><ri:page ` + page + `/></ri:attachment>` + body + `</ac:link>`
	}
	return `<ac:link` + attrs + `><ri:page ` + page + `/>` + body + `</ac:link>`
}

// inline converts the markup inside one line.
func (w *wikiText) inline(s string) string {
	s = wikiMono.ReplaceAllStringFunc(s, func(m string) string { return w.hold("<code>"+xmlEsc(m[2:len(m)-2])+"</code>", false) })
	s = wikiImage.ReplaceAllStringFunc(s, func(m string) string {
		p := wikiImage.FindStringSubmatch(m)
		attrs := ""
		for _, opt := range strings.Split(strings.TrimPrefix(p[2], "|"), ",") {
			k, v, _ := strings.Cut(strings.TrimSpace(opt), "=")
			switch k {
			case "width", "height", "alt", "title":
				attrs += ` ac:` + k + `="` + xmlEsc(v) + `"`
			}
		}
		if urlForm.MatchString(p[1]) {
			return w.hold(`<ac:image`+attrs+`><ri:url ri:value="`+xmlEsc(p[1])+`"/></ac:image>`, false)
		}
		return w.hold(`<ac:image`+attrs+`><ri:attachment ri:filename="`+xmlEsc(p[1])+`"/></ac:image>`, false)
	})
	s = wikiLink.ReplaceAllStringFunc(s, func(m string) string { return w.hold(w.link(m[1:len(m)-1]), false) })
	s = wikiMacro.ReplaceAllStringFunc(s, func(m string) string {
		p := wikiMacro.FindStringSubmatch(m)
		return w.hold(wikiMacroXML(p[1], p[2], "", false), false)
	})
	s = strings.ReplaceAll(s, `\\`, "\x01")
	// a backslash takes the meaning from the sign after it
	var plain strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && strings.IndexByte(`*_[]{}!|-+^~?\`, s[i+1]) >= 0 {
			plain.WriteString(w.hold(xmlEsc(s[i+1:i+2]), false))
			i++
			continue
		}
		plain.WriteByte(s[i])
	}
	s = xmlEsc(plain.String())
	for i := 0; i < 2; i++ { // twice: a match takes the space the next one needs
		s = wikiBold.ReplaceAllString(s, "$1<strong>$2</strong>$3")
		s = wikiItalic.ReplaceAllString(s, "$1<em>$2</em>$3")
	}
	s = wikiCite.ReplaceAllString(s, "<cite>$1</cite>")
	return strings.ReplaceAll(s, "\x01", "<br/>")
}
