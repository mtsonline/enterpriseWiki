package main

import (
	"regexp"
	"strings"
	"testing"
)

// TestEmailDesign: each design of the editor and the blocks reaches the
// e-mail as inline styles with the colors of the light design: cell
// colors of the palette and free ones, alignment, boxes with their title
// bars, status labels, text colors and highlights; columns become a table
// of one row; unsafe inline styles of the page stay out.
func TestEmailDesign(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"cell of the palette": {`<table><tr><td class="ew-cell--green">ok</td></tr></table>`,
			`<td style="border:1px solid #c1c7d0;padding:6px 10px;background-color:#e3f4e8;color:#17602d">ok</td>`},
		"free cell color": {`<table><tr><td data-ew-bg="#123456" style="background-color:#123456;color:#ffffff">x</td></tr></table>`,
			`background-color:#123456;color:#ffffff">x</td>`},
		"alignment": {`<table><tr><th style="text-align: center">h</th></tr></table>`, `text-align:center">h</th>`},
		"box": {`<aside class="ew-macro-panel ew-macro-panel--warning" role="note"><p>Careful</p></aside>`,
			`<div role="note" style="border-left:5px solid #1d7afc;background-color:#e9f2ff;color:#09326c;padding:12px 16px;border-radius:4px;margin:0 0 14px;border-left:5px solid #b38600;background-color:#fff7d6;color:#5c3c00">`},
		"title bar": {`<aside class="ew-macro-panel"><p class="ew-panel-title ew-panel-title--bar ew-panel-title--teal">T</p></aside>`,
			`background-color:#dcf3f0;color:#0b5c55">T</p>`},
		"status": {`<p><span class="ew-status ew-status--red">LATE</span></p>`,
			`<span style="font-size:12px;font-weight:700;padding:1px 7px;border-radius:3px;background-color:#fbe4e4;color:#9c1c1c;border:1px solid #9c1c1c">LATE</span>`},
		"text style": {`<p><span class="ew-style ew-fg-blue ew-bg-yellow ew-size-large">Hi</span></p>`,
			`<span style="color:#0b56a3;background-color:#fff3a3;font-size:1.25em">Hi</span>`},
		"columns": {`<div class="ew-columns ew-columns--2"><div class="ew-column"><p>A</p></div> <div class="ew-column"><p>B</p></div></div>`,
			`<table role="presentation" style="width:100%;border-collapse:collapse;margin:0 0 14px"><tbody><tr><td valign="top" style="width:50%;padding:0 10px;vertical-align:top"><p style="margin:0 0 14px;line-height:1.6">A</p></td><td valign="top" style="width:50%;padding:0 10px;vertical-align:top"><p style="margin:0 0 14px;line-height:1.6">B</p></td></tr></tbody></table>`},
	} {
		if out := emailHTML(c.in, "https://wiki.example.com"); !strings.Contains(out, c.want) {
			t.Errorf("%s:\n got %s\nwant %s", name, out, c.want)
		}
	}
	// sections mail programs do not know become a div, a summary a paragraph
	if out := emailHTML(`<section class="ew-toc"><p>x</p></section><details class="ew-expand"><summary>More</summary><p>y</p></details>`, ""); strings.Contains(out, "<section") ||
		strings.Contains(out, "<details") || !strings.Contains(out, `<div style="border:1px solid #c1c7d0;border-radius:6px;padding:12px 16px;background-color:#ffffff">`) ||
		!strings.Contains(out, `<p style="margin:0 0 8px;font-weight:700">More</p>`) {
		t.Errorf("sections: %s", out)
	}
	// unsafe inline styles of a page stay out, safe ones beside them stay
	out := emailHTML(`<p style="position:fixed;top:0;background:url(https://evil.example.com/x);color:#123;z-index:9;text-align:right">x</p>`, "https://wiki.example.com")
	if !strings.Contains(out, `<p style="margin:0 0 14px;line-height:1.6;color:#123;text-align:right">x</p>`) || regexp.MustCompile(`position|url\(|z-index|top:`).MatchString(out) {
		t.Errorf("unsafe styles: %s", out)
	}
	// no class, id or data attribute of the wiki is left
	if out := emailHTML(`<div class="ew-columns"><div class="ew-column" data-x="1">a</div></div>`, ""); regexp.MustCompile(`class=|data-`).MatchString(out) {
		t.Errorf("attributes of the wiki: %s", out)
	}
}

// TestEmailDesignAllowed: every inline style the design uses is one the
// wiki keeps in e-mails of plugins (internal/mail/html.go); a style it
// would remove would be dead weight.
func TestEmailDesignAllowed(t *testing.T) {
	allowed := map[string]bool{"color": true, "background-color": true, "font-size": true, "font-weight": true, "font-style": true, "font-family": true,
		"text-align": true, "text-decoration": true, "line-height": true, "vertical-align": true, "border-collapse": true, "margin": true, "padding": true,
		"border": true, "border-left": true, "border-radius": true, "width": true, "max-width": true, "height": true, "background": true, "overflow": true}
	check := func(what, style string) {
		for _, decl := range strings.Split(style, ";") {
			prop, _, _ := strings.Cut(decl, ":")
			if !allowed[strings.TrimSpace(prop)] {
				t.Errorf("%s uses %q, which the wiki removes from e-mails", what, prop)
			}
		}
	}
	for class, style := range classStyles {
		check(class, style)
	}
	for prop := range keptProperty {
		check("kept", prop+":x")
	}
}
