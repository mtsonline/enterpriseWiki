package content

import (
	"bytes"
	"html"
	"net/url"
	"strings"

	xhtml "golang.org/x/net/html"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// External images in content: a browser that loads an image from another
// server tells that server who reads the page and when. Only the servers
// of media.image_allow (or all, media.image_allow_all) are allowed, by the
// Content-Security-Policy and here: an image from elsewhere is replaced by
// a note with a link to it, so the reader sees what is missing and may
// open it on purpose (decision of the project owner, 09.12.2026).

// extImageText is the note, by language (English for the others).
var extImageText = map[string][2]string{
	"en": {"External image not shown (its server is not allowed)", "Open the image"},
	"de": {"Externes Bild nicht angezeigt (sein Server ist nicht freigegeben)", "Bild öffnen"},
}

// externalImages replaces the images of html that come from a server that
// is not allowed by a note with a link. html is sanitized already; the
// rest stays as it is.
func externalImages(cfg *config.Config, src, lang string) string {
	if !strings.Contains(src, "<img") {
		return src
	}
	text, ok := extImageText[lang]
	if !ok {
		text = extImageText["en"]
	}
	z := xhtml.NewTokenizer(strings.NewReader(src))
	var out bytes.Buffer
	changed := false
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			break
		}
		raw := z.Raw()
		if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken {
			out.Write(raw)
			continue
		}
		tok := z.Token()
		if tok.Data != "img" {
			out.Write(raw)
			continue
		}
		var imgSrc, alt string
		bad := false
		for _, a := range tok.Attr {
			switch a.Key {
			case "src":
				imgSrc = a.Val
				bad = bad || !cfg.ImageAllowed(a.Val)
			case "srcset":
				for _, c := range strings.Split(a.Val, ",") {
					if f := strings.Fields(c); len(f) > 0 && !cfg.ImageAllowed(f[0]) {
						bad = true
					}
				}
			case "alt":
				alt = a.Val
			}
		}
		if !bad {
			out.Write(raw)
			continue
		}
		changed = true
		out.WriteString(`<span class="ew-ext-img" role="note">`)
		out.WriteString(html.EscapeString(text[0]))
		if alt != "" {
			out.WriteString(": " + html.EscapeString(alt))
		}
		if u, err := url.Parse(strings.TrimSpace(imgSrc)); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
			out.WriteString(` <a href="` + html.EscapeString(u.String()) + `" rel="nofollow noreferrer noopener" target="_blank">` + html.EscapeString(text[1]) + `</a>`)
		}
		out.WriteString(`</span>`)
	}
	if !changed {
		return src
	}
	return out.String()
}
