package content_drawing

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

const limit = 1 << 20

func head(body string) string {
	return `<svg version="1.1" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10" width="10" height="10">` + body + `</svg>`
}

// TestCleanSVGExcalidraw: a real export of Excalidraw (shapes, dashed and
// hatched fills, an arrow with a label and its mask, a frame with its clip
// path, text in two fonts) passes, keeps its shapes, text and fonts and
// is written anew: no comment, no metadata.
func TestCleanSVGExcalidraw(t *testing.T) {
	in, err := os.ReadFile("testdata/excalidraw.svg")
	if err != nil {
		t.Fatal(err)
	}
	out, err := CleanSVG(in, limit)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{`<svg xmlns="http://www.w3.org/2000/svg"`, `<mask id="mask-`, `mask="url(#mask-`, `<clipPath id=`, `@font-face{font-family:"Excalifont";src:url(data:font/woff2;base64,`, `Hallo Welt &lt;b&gt;&amp;amp;`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, gone := range []string{"<!--", "metadata", "class="} {
		if strings.Contains(s, gone) {
			t.Errorf("%q passed", gone)
		}
	}
	// what was written passes again unchanged
	again, err := CleanSVG(out, limit)
	if err != nil || !bytes.Equal(again, out) {
		t.Fatalf("not stable: %v", err)
	}
}

// TestCleanSVGRefuses: everything that could run, load or hide something
// makes the SVG invalid.
func TestCleanSVGRefuses(t *testing.T) {
	font := "d09GMg==" // "wOF2"
	for name, in := range map[string]string{
		"script":           head(`<script>alert(1)</script>`),
		"empty script":     head(`<script/>`),
		"animation":        head(`<rect width="1" height="1"><set/></rect>`),
		"event":            head(`<rect onload="alert(1)" width="1" height="1"/>`),
		"image":            head(`<image href="https://example.com/x.png"/>`),
		"xlink":            head(`<use xlink:href="#a" xmlns:xlink="http://www.w3.org/1999/xlink"/>`),
		"use":              head(`<use href="#a"/>`),
		"foreignObject":    head(`<foreignObject><div xmlns="http://www.w3.org/1999/xhtml">x</div></foreignObject>`),
		"link":             head(`<a href="javascript:alert(1)"><rect width="1" height="1"/></a>`),
		"external url":     head(`<rect fill="url(https://example.com/#x)" width="1" height="1"/>`),
		"missing ref":      head(`<rect mask="url(#nope)" width="1" height="1"/>`),
		"javascript value": head(`<path d="javascript:alert(1)"/>`),
		"style attribute":  head(`<text style="background:url(https://example.com)">x</text>`),
		"doctype":          `<!DOCTYPE svg [<!ENTITY x "y">]>` + head(``),
		"entity":           head(`<text>&x;</text>`),
		"html namespace":   `<svg xmlns="http://www.w3.org/1999/xhtml"></svg>`,
		"no namespace":     `<svg></svg>`,
		"two roots":        head(``) + head(``),
		"not svg root":     `<g xmlns="http://www.w3.org/2000/svg"></g>`,
		"style import":     head(`<defs><style>@import url(https://example.com/a.css);</style></defs>`),
		"style rule":       head(`<defs><style>rect{fill:url(https://example.com)}</style></defs>`),
		"style outside":    head(`<style>@font-face { font-family: A; src: url(data:font/woff2;base64,` + font + `); }</style>`),
		"font not woff2":   head(`<defs><style>@font-face { font-family: A; src: url(data:font/woff2;base64,PHN2Zz4=); }</style></defs>`),
		"processing":       `<?xml-stylesheet href="https://example.com/a.css"?>` + head(``),
		"text in group":    head(`<g>hidden</g>`),
		"unclosed":         `<svg xmlns="http://www.w3.org/2000/svg"><g>`,
		"too deep":         head(strings.Repeat("<g>", 40) + strings.Repeat("</g>", 40)),
	} {
		if out, err := CleanSVG([]byte(in), limit); err == nil {
			t.Errorf("%s: passed as %s", name, out)
		}
	}
	if _, err := CleanSVG([]byte(head(strings.Repeat(" ", 100))), 50); err == nil {
		t.Error("larger than the limit passed")
	}
	ok := head(`<defs><style>@font-face { font-family: "Lilita One"; src: url(data:font/woff2;base64,` + font + `); } @font-face { font-family: A; src: url(data:font/woff2;base64,` + font + `); }</style></defs><text x="1" y="2" font-family="A">t</text>`)
	if _, err := CleanSVG([]byte(ok), limit); err != nil {
		t.Errorf("a font: %v", err)
	}
}

// FuzzCleanSVG: whatever comes in, what comes out passes again unchanged
// and never holds a tag or attribute outside the allowed lists.
func FuzzCleanSVG(f *testing.F) {
	in, _ := os.ReadFile("testdata/excalidraw.svg")
	f.Add(in)
	f.Add([]byte(head(`<rect width="1" height="1"/><text>a&lt;b</text>`)))
	f.Fuzz(func(t *testing.T, in []byte) {
		out, err := CleanSVG(in, limit)
		if err != nil {
			return
		}
		again, err := CleanSVG(out, limit)
		if err != nil || !bytes.Equal(again, out) {
			t.Fatalf("not stable: %v\n%s", err, out)
		}
		low := strings.ToLower(string(out))
		for _, bad := range []string{"<script", "onload", "href", "javascript:", "<!", "<?"} {
			if strings.Contains(low, bad) {
				t.Fatalf("%q in %s", bad, out)
			}
		}
	})
}
