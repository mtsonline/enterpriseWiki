package importfile

import (
	"encoding/json"
	"html"
	"regexp"
	"sort"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/markdown"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

var (
	shownPolicy   = core_html.Policy()
	linkExtras    = regexp.MustCompile(` (?:rel="[^"]*"|target="_blank")`)
	headingIDs    = regexp.MustCompile(`<(h[1-6]) id="([^"]*)">`)
	dataParams    = regexp.MustCompile(`data-params="([^"]*)"`)
	renderedCode  = regexp.MustCompile(`<pre( data-lines="")?><code class="language-([^"]+)">`)
	explicitAncor = regexp.MustCompile(`\{#([A-Za-z][A-Za-z0-9_-]*)\}`)
	plainCode     = regexp.MustCompile(`(?s)<pre><code>(.*?)</code></pre>`)
	noParams      = regexp.MustCompile(`(<(?:div|span) data-macro="[^"]*")>`)
	blockText     = regexp.MustCompile(`(<div data-macro="[^"]*" data-params="[^"]*">)<p>((?:[^<]|</?(?:a|strong|em|code|span|br|img|s|u|mark|sub|sup|kbd)\b[^>]*>)*)</p></div>`)
)

// Shown is a body as HTML in the form the import helper writes it before
// PageBody: the page rendered from Markdown and cleaned like the wiki
// shows it, then written back in the forms of the converter (code blocks
// with data-lang, parameters of blocks as JSON values, no anchors the
// title makes anyway, no line breaks between tags, no attributes the
// cleaning adds to links). For tests and reports of what a page holds;
// settings bodies come back as they are.
func Shown(b *Body) string {
	if b == nil {
		return ""
	}
	if b.Format != FormatMarkdown {
		return b.Source
	}
	out, err := markdown.ToHTML(b.Source)
	if err != nil {
		return "render error: " + err.Error()
	}
	out = linkExtras.ReplaceAllString(shownPolicy.Sanitize(out), "")
	own := map[string]bool{}
	for _, m := range explicitAncor.FindAllStringSubmatch(b.Source, -1) {
		own[m[1]] = true
	}
	out = headingIDs.ReplaceAllStringFunc(out, func(s string) string {
		m := headingIDs.FindStringSubmatch(s)
		if own[m[2]] {
			return s
		}
		return "<" + m[1] + ">"
	})
	out = renderedCode.ReplaceAllStringFunc(out, func(s string) string {
		m := renderedCode.FindStringSubmatch(s)
		lang := m[2]
		if m[1] != "" {
			lang += " lines"
		}
		return `<pre data-lang="` + lang + `"><code>`
	})
	out = dataParams.ReplaceAllStringFunc(out, func(s string) string {
		return `data-params="` + html.EscapeString(jsonParams(html.UnescapeString(dataParams.FindStringSubmatch(s)[1]))) + `"`
	})
	out = strings.ReplaceAll(out, "\n</code></pre>", "</code></pre>")
	out = strings.ReplaceAll(out, ">\n<", "><")
	// a code block without a language as the converter writes it: <pre>
	out = plainCode.ReplaceAllString(out, "<pre>$1</pre>")
	// a block always carries its parameters, also none
	out = noParams.ReplaceAllString(out, `$1 data-params="{}">`)
	// the text of a block: as the converter writes it, without a paragraph
	out = blockText.ReplaceAllString(out, "$1$2</div>")
	return strings.TrimSpace(strings.ReplaceAll(out, "/>", ">"))
}

// jsonParams writes parameters of a block as the converter does: a text
// that holds a JSON object, list, number or truth value is that value again.
func jsonParams(s string) string {
	var params map[string]string
	if json.Unmarshal([]byte(s), &params) != nil {
		return s
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(k)
		b.Write(key)
		b.WriteByte(':')
		v := params[k]
		var raw json.RawMessage
		if t := strings.TrimSpace(v); t != "" && strings.ContainsAny(t[:1], "{[tf") && json.Unmarshal([]byte(v), &raw) == nil {
			b.WriteString(v)
			continue
		}
		val, _ := json.Marshal(v)
		b.Write(val)
	}
	b.WriteByte('}')
	return b.String()
}
