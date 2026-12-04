package wordpress

import (
	"encoding/json"
	"html"
	"regexp"
	"strings"
)

// Shortcodes and paragraphs of the classic editor.

// shortcodeTag finds something in square brackets that has the form of a
// shortcode: [name], [name key="value"], [/name].
var shortcodeTag = regexp.MustCompile(`\[(/?)([A-Za-z][A-Za-z0-9_-]{0,40})((?:\s[^\[\]]{0,1000})?)\]`)

// coreShortcodes are the shortcodes of WordPress itself.
var coreShortcodes = map[string]bool{"caption": true, "wp_caption": true, "gallery": true, "audio": true, "video": true, "playlist": true, "embed": true}

var (
	shortcodeAttr = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_-]{0,40})\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"']+))`)
	rawTextStart  = regexp.MustCompile(`(?i)^<(pre|code|script|style|textarea)[\s>]`)
)

// markShortcodes replaces every shortcode in the text of the content by
// an element (<wp-shortcode name="…" attrs="{…}">), so that the HTML can
// be read as a whole. A site knows which names are shortcodes; the file
// does not say. So a name counts as one when it is a shortcode of
// WordPress itself, carries settings (key=value) or has a closing tag;
// anything else in square brackets stays text. Tags, comments and the
// content of pre, code, script and style are not touched.
func markShortcodes(s string) string {
	if !strings.Contains(s, "[") {
		return s
	}
	closers := map[string]int{}
	for _, m := range shortcodeTag.FindAllStringSubmatch(s, -1) {
		if m[1] == "/" {
			closers[m[2]]++
		}
	}
	open := map[string]int{}
	text := func(t string) string {
		return shortcodeTag.ReplaceAllStringFunc(t, func(tag string) string {
			m := shortcodeTag.FindStringSubmatch(tag)
			name, rest := m[2], strings.TrimSpace(m[3])
			if m[1] == "/" {
				if open[name] > 0 {
					open[name]--
					return "</wp-shortcode>"
				}
				return tag
			}
			alone := strings.HasSuffix(rest, "/")
			rest = strings.TrimSpace(strings.TrimSuffix(rest, "/"))
			attrs := map[string]string{}
			for _, a := range shortcodeAttr.FindAllStringSubmatch(rest, -1) {
				attrs[a[1]] = html.UnescapeString(a[2] + a[3] + a[4])
			}
			if !coreShortcodes[name] && len(attrs) == 0 && closers[name] == 0 {
				return tag
			}
			data, _ := json.Marshal(attrs)
			el := `<wp-shortcode name="` + name + `" attrs="` + html.EscapeString(string(data)) + `">`
			if !alone && closers[name] > 0 {
				closers[name]--
				open[name]++
				return el
			}
			return el + "</wp-shortcode>"
		})
	}
	var b strings.Builder
	for len(s) > 0 {
		i := strings.Index(s, "<")
		if i < 0 {
			b.WriteString(text(s))
			break
		}
		b.WriteString(text(s[:i]))
		s = s[i:]
		end := -1
		switch {
		case strings.HasPrefix(s, "<!--"):
			if j := strings.Index(s, "-->"); j >= 0 {
				end = j + 3
			}
		case rawTextStart.MatchString(s):
			name := strings.ToLower(rawTextStart.FindStringSubmatch(s)[1])
			if j := strings.Index(strings.ToLower(s), "</"+name); j >= 0 {
				if k := strings.Index(s[j:], ">"); k >= 0 {
					end = j + k + 1
				}
			}
		default:
			if j := strings.Index(s, ">"); j >= 0 {
				end = j + 1
			}
		}
		if end < 0 { // a tag that never ends: the rest is copied as it is
			b.WriteString(s)
			break
		}
		b.WriteString(s[:end])
		s = s[end:]
	}
	// a shortcode that was opened and never closed still needs its end
	for name, n := range open {
		_ = name
		for ; n > 0; n-- {
			b.WriteString("</wp-shortcode>")
		}
	}
	return b.String()
}

// blockTags are the elements that never stand inside a paragraph.
const blockTags = `p|div|h[1-6]|ul|ol|li|dl|dt|dd|table|thead|tbody|tfoot|tr|td|th|caption|colgroup|col|blockquote|pre|figure|figcaption|hr|form|fieldset|section|article|aside|header|footer|nav|details|summary|address|iframe|video|audio|script|style`

var (
	blankLine   = regexp.MustCompile(`\n[ \t]*\n+`)
	blockStart  = regexp.MustCompile(`(?i)^<(/?(` + blockTags + `)\b|!--)`)
	beforeBlock = regexp.MustCompile(`(?i)\s*(<(?:` + blockTags + `)(?:\s[^>]*)?>)`)
	afterBlock  = regexp.MustCompile(`(?i)(</(?:` + blockTags + `)>|<hr\s*/?>)\s*`)
	blockEnds   = regexp.MustCompile(`(?is)^(.*?)((?:\s*</(?:` + blockTags + `)>)+)$`)
	preBlock    = regexp.MustCompile(`(?is)<pre[\s>].*?</pre>`)
	aloneCode   = regexp.MustCompile(`^(<wp-shortcode [^>]*>(</wp-shortcode>)?\s*)+$`)
)

// autop does what the classic editor leaves to the site when it shows a
// post: an empty line starts a new paragraph, a single line break stays
// a line break. An element that never stands inside a paragraph (a
// heading, a list, a table) ends the paragraph before it and is followed
// by a new one. The content of pre is
// left alone.
func autop(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	var kept []string
	s = preBlock.ReplaceAllStringFunc(s, func(pre string) string {
		kept = append(kept, pre)
		return "\n\n<pre data-kept=\"\"></pre>\n\n"
	})
	s = beforeBlock.ReplaceAllString(s, "\n\n$1")
	s = afterBlock.ReplaceAllString(s, "$1\n\n")
	var b strings.Builder
	n := 0
	for _, chunk := range blankLine.Split(s, -1) {
		chunk = strings.TrimSpace(chunk)
		switch {
		case chunk == "":
		case strings.HasPrefix(chunk, "<pre data-kept="):
			if n < len(kept) {
				b.WriteString(kept[n])
				n++
			}
		case blockStart.MatchString(chunk) || aloneCode.MatchString(chunk):
			b.WriteString(chunk + "\n")
		default:
			// text that ends a block (the last paragraph of a quotation)
			tail := ""
			if m := blockEnds.FindStringSubmatch(chunk); m != nil {
				chunk, tail = strings.TrimSpace(m[1]), m[2]
			}
			if chunk != "" {
				b.WriteString("<p>" + strings.ReplaceAll(chunk, "\n", "<br>\n") + "</p>")
			}
			b.WriteString(tail + "\n")
		}
	}
	return b.String()
}
