package confluence

import (
	"regexp"
	"strconv"
	"strings"
)

// Some apps offer a macro that holds Markdown inside a page. The wiki
// knows Markdown only as the format of a whole page, so markdownToStorage
// turns the text into the storage format and the usual conversion takes
// over. It covers what such macros commonly hold: headings, paragraphs,
// emphasis, code, lists, quotes, rules, links, images and simple tables.
// HTML inside the Markdown is not passed on: it stays visible as text.

var (
	mdHeading  = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	mdFence    = regexp.MustCompile("^\\s{0,3}(```+|~~~+)\\s*([A-Za-z0-9+#._-]*)\\s*$")
	mdItem     = regexp.MustCompile(`^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$`)
	mdRule     = regexp.MustCompile(`^\s{0,3}([-*_])(\s*[-*_]){2,}\s*$`)
	mdTableSep = regexp.MustCompile(`^\s*\|?\s*:?-{1,}:?\s*(\|\s*:?-{1,}:?\s*)*\|?\s*$`)
	mdCode     = regexp.MustCompile("`([^`\n]+)`")
	mdImage    = regexp.MustCompile(`!\[([^\]\n]*)\]\(((?:[^()\s]|\([^()\s]*\))+)(?:\s+"[^"\n]*")?\)`)
	mdLink     = regexp.MustCompile(`\[([^\]\n]+)\]\(((?:[^()\s]|\([^()\s]*\))+)(?:\s+"[^"\n]*")?\)`)
	mdAuto     = regexp.MustCompile(`<((?:https?://|mailto:)[^\s<>]+)>`)
	mdStrong   = regexp.MustCompile(`(\*\*|__)(\S(?:.*?\S)?)(\*\*|__)`)
	mdEm       = regexp.MustCompile(`(^|[^*\w])[*_](\S(?:[^*_\n]*\S)?)[*_]($|[^*\w])`)
	mdStrike   = regexp.MustCompile(`~~(\S(?:.*?\S)?)~~`)
)

// markdownToStorage converts Markdown into the storage format.
func markdownToStorage(text string) string {
	w := &wikiText{} // the same holder for finished pieces as the old markup
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\x00", ""), "\n")
	return w.restore(w.mdBlocks(lines, 0))
}

func (w *wikiText) mdBlocks(lines []string, depth int) string {
	var out strings.Builder
	var para []string
	flush := func() {
		if len(para) > 0 {
			out.WriteString("<p>" + w.mdInline(strings.Join(para, "\n")) + "</p>")
			para = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trim := strings.TrimSpace(line)
		switch {
		case trim == "":
			flush()
		case mdFence.MatchString(line):
			flush()
			m := mdFence.FindStringSubmatch(line)
			j := i + 1
			for j < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[j]), m[1][:3]) {
				j++
			}
			params := ""
			if m[2] != "" {
				params = ":language=" + m[2]
			}
			out.WriteString(wikiMacroXML("code", params, strings.Join(lines[i+1:min(j, len(lines))], "\n"), true))
			i = j
		case mdHeading.MatchString(trim):
			flush()
			m := mdHeading.FindStringSubmatch(trim)
			h := strconv.Itoa(len(m[1]))
			out.WriteString("<h" + h + ">" + w.mdInline(m[2]) + "</h" + h + ">")
		case mdRule.MatchString(line) && !mdItem.MatchString(line):
			flush()
			out.WriteString("<hr/>")
		case strings.HasPrefix(trim, ">") && depth < 10:
			flush()
			j := i
			var inner []string
			for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), ">") {
				inner = append(inner, strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(lines[j]), ">"), " "))
				j++
			}
			out.WriteString("<blockquote>" + w.mdBlocks(inner, depth+1) + "</blockquote>")
			i = j - 1
		case mdItem.MatchString(line) && depth < 10:
			flush()
			j := i
			for j < len(lines) && (mdItem.MatchString(lines[j]) || strings.HasPrefix(lines[j], "  ") && strings.TrimSpace(lines[j]) != "") {
				j++
			}
			out.WriteString(w.mdList(lines[i:j], depth))
			i = j - 1
		case strings.Contains(line, "|") && i+1 < len(lines) && mdTableSep.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-"):
			flush()
			j := i + 2
			for j < len(lines) && strings.Contains(lines[j], "|") && strings.TrimSpace(lines[j]) != "" {
				j++
			}
			out.WriteString("<table><tbody>" + w.mdRow(line, "th"))
			for _, l := range lines[i+2 : j] {
				out.WriteString(w.mdRow(l, "td"))
			}
			out.WriteString("</tbody></table>")
			i = j - 1
		default:
			para = append(para, trim)
		}
	}
	flush()
	return out.String()
}

func (w *wikiText) mdRow(line, cell string) string {
	line = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "|"), "|")
	var b strings.Builder
	b.WriteString("<tr>")
	for _, c := range strings.Split(line, "|") {
		b.WriteString("<" + cell + ">" + w.mdInline(strings.TrimSpace(c)) + "</" + cell + ">")
	}
	b.WriteString("</tr>")
	return b.String()
}

// mdList converts the lines of one list. Lines indented deeper than the
// first item belong to the item before them (a nested list or more text).
func (w *wikiText) mdList(lines []string, depth int) string {
	first := mdItem.FindStringSubmatch(lines[0])
	indent := len(first[1])
	el := "ul"
	if first[2][0] >= '0' && first[2][0] <= '9' {
		el = "ol"
	}
	var b strings.Builder
	b.WriteString("<" + el + ">")
	for i := 0; i < len(lines); {
		m := mdItem.FindStringSubmatch(lines[i])
		text := strings.TrimSpace(lines[i])
		if m != nil {
			text = m[3]
		}
		j := i + 1
		var inner []string
		for j < len(lines) {
			if mm := mdItem.FindStringSubmatch(lines[j]); mm != nil && len(mm[1]) <= indent {
				break
			}
			inner = append(inner, lines[j])
			j++
		}
		b.WriteString("<li>" + w.mdInline(text))
		if len(inner) > 0 {
			// take away the common indent of the nested lines
			cut := len(inner[0]) - len(strings.TrimLeft(inner[0], " \t"))
			for k := range inner {
				if len(inner[k]) >= cut {
					inner[k] = inner[k][cut:]
				} else {
					inner[k] = strings.TrimLeft(inner[k], " \t")
				}
			}
			b.WriteString(w.mdBlocks(inner, depth+1))
		}
		b.WriteString("</li>")
		i = j
	}
	b.WriteString("</" + el + ">")
	return b.String()
}

// mdInline converts the markup inside a paragraph, a heading or a cell.
func (w *wikiText) mdInline(s string) string {
	s = mdCode.ReplaceAllStringFunc(s, func(m string) string { return w.hold("<code>"+xmlEsc(m[1:len(m)-1])+"</code>", false) })
	s = mdImage.ReplaceAllStringFunc(s, func(m string) string {
		p := mdImage.FindStringSubmatch(m)
		if !urlForm.MatchString(p[2]) {
			return w.hold(`<ac:image ac:alt="`+xmlEsc(p[1])+`"><ri:attachment ri:filename="`+xmlEsc(p[2])+`"/></ac:image>`, false)
		}
		return w.hold(`<ac:image ac:alt="`+xmlEsc(p[1])+`"><ri:url ri:value="`+xmlEsc(p[2])+`"/></ac:image>`, false)
	})
	link := func(text, target string) string {
		if !urlForm.MatchString(target) && !strings.HasPrefix(target, "#") {
			return xmlEsc(text) // a relative address means nothing after the import
		}
		return `<a href="` + xmlEsc(target) + `">` + xmlEsc(text) + `</a>`
	}
	s = mdLink.ReplaceAllStringFunc(s, func(m string) string {
		p := mdLink.FindStringSubmatch(m)
		return w.hold(link(p[1], p[2]), false)
	})
	s = mdAuto.ReplaceAllStringFunc(s, func(m string) string { return w.hold(link(m[1:len(m)-1], m[1:len(m)-1]), false) })
	var plain strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\\`*_{}[]()#+-.!|~<>", s[i+1]) >= 0 {
			plain.WriteString(w.hold(xmlEsc(s[i+1:i+2]), false))
			i++
			continue
		}
		plain.WriteByte(s[i])
	}
	s = xmlEsc(plain.String())
	s = mdStrong.ReplaceAllString(s, "<strong>$2</strong>")
	for i := 0; i < 2; i++ {
		s = mdEm.ReplaceAllString(s, "$1<em>$2</em>$3")
	}
	s = mdStrike.ReplaceAllString(s, "<s>$1</s>")
	s = strings.ReplaceAll(s, "  \n", "<br/>")
	return strings.ReplaceAll(s, "\n", " ")
}
