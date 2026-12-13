package content

import (
	"bytes"
	"encoding/base64"
	"html"
	"regexp"
	"strings"

	xhtml "golang.org/x/net/html"
)

// E-mail addresses in content are hidden from robots that collect them
// (decision of the project owner, 11.12.2026; setting ui.plain_emails to
// switch it off): the HTML carries a link to an address and an address in
// the text only encoded; the browser puts them together when it shows the
// page (web/src/core/mails.ts), so readers and screen readers get the
// address as before. Without JavaScript (a robot, a feed reader) an address
// reads "name (at) example.com".

// mailRe is an e-mail address in text (deliberately plain: what looks like
// an address is hidden; nothing is lost, the browser shows it again).
var mailRe = regexp.MustCompile(`[A-Za-z0-9._%+\-]{1,64}@[A-Za-z0-9\-]{1,63}(?:\.[A-Za-z0-9\-]{1,63})+`)

// encodeMail encodes s for the browser: base64 of the reversed text (enough
// against collectors; it is no secret).
func encodeMail(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return base64.StdEncoding.EncodeToString([]byte(string(r)))
}

// shownMail is an address as a robot sees it.
func shownMail(addr string) string { return strings.Replace(addr, "@", " (at) ", 1) }

// HideMailsText hides the addresses of plain text ("name (at) example.com"),
// for summaries and feeds.
func HideMailsText(s string) string {
	if !strings.Contains(s, "@") {
		return s
	}
	return mailRe.ReplaceAllStringFunc(s, shownMail)
}

// HideMails hides the e-mail addresses of sanitized HTML: a mailto link
// keeps its text and gets its address encoded (href="#"), an address in
// the text becomes a span with the encoded address and the shown form.
// Text in script, style and textarea is not touched (content has none).
func HideMails(src string) string {
	if !strings.Contains(src, "@") && !strings.Contains(strings.ToLower(src), "mailto:") {
		return src
	}
	z := xhtml.NewTokenizer(strings.NewReader(src))
	var out bytes.Buffer
	changed := false
	raw := 0 // inside script, style or textarea
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			break
		}
		switch tt {
		case xhtml.TextToken:
			text := z.Raw()
			if raw > 0 || !bytes.Contains(text, []byte("@")) {
				out.Write(text)
				continue
			}
			// the raw text is HTML; addresses never contain & < >
			s := string(text)
			res := mailRe.ReplaceAllStringFunc(s, func(addr string) string {
				return `<span class="ew-mail" data-ew-mail="` + encodeMail(html.UnescapeString(addr)) + `">` + shownMail(addr) + `</span>`
			})
			if res != s {
				changed = true
			}
			out.WriteString(res)
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			rawTag := z.Raw()
			tok := z.Token()
			switch tok.Data {
			case "script", "style", "textarea":
				if tt == xhtml.StartTagToken {
					raw++
				}
			case "a":
				for i, a := range tok.Attr {
					if a.Key == "href" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(a.Val)), "mailto:") {
						tok.Attr[i].Val = "#"
						tok.Attr = append(tok.Attr, xhtml.Attribute{Key: "data-ew-mail", Val: encodeMail(strings.TrimSpace(a.Val))})
						out.WriteString(tagString(tok))
						changed = true
						rawTag = nil
						break
					}
				}
			}
			out.Write(rawTag)
		case xhtml.EndTagToken:
			if n, _ := z.TagName(); raw > 0 && (string(n) == "script" || string(n) == "style" || string(n) == "textarea") {
				raw--
			}
			out.Write(z.Raw())
		default:
			out.Write(z.Raw())
		}
	}
	if !changed {
		return src
	}
	return out.String()
}
