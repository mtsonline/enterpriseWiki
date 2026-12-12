package core_html

import (
	"fmt"
	"strings"
	"testing"
)

// contrast is the contrast ratio of two relative luminances.
func contrast(a, b float64) float64 {
	if a < b {
		a, b = b, a
	}
	return (a + 0.05) / (b + 0.05)
}

// TestTextOnEveryBackground: the text on a free cell color reaches 4.5:1
// for every background (checked on a grid of 4096 colors and the edges).
func TestTextOnEveryBackground(t *testing.T) {
	for r := 0; r < 256; r += 17 {
		for g := 0; g < 256; g += 17 {
			for b := 0; b < 256; b += 17 {
				bg := fmt.Sprintf("%02x%02x%02x", r, g, b)
				text := luminance("000000")
				if TextOn(bg) == "#ffffff" {
					text = 1
				}
				if c := contrast(luminance(bg), text); c < 4.5 {
					t.Fatalf("%s with %s: %.2f", bg, TextOn(bg), c)
				}
			}
		}
	}
}

// TestCellColors: only a checked hex value of a cell gets colors; other
// attributes and elements keep nothing of it.
func TestCellColors(t *testing.T) {
	src := `<table><tbody><tr><td data-ew-bg="#FFEE00">a</td><td data-ew-bg="red" style="background:url(x)">b</td>` +
		`<th data-ew-bg="#102030" colspan="2">c</th></tr></tbody></table><p data-ew-bg="#ffffff">d</p>`
	out := ToHTML(&Body{Format: "html", Source: src})
	for _, want := range []string{`<td data-ew-bg="#ffee00" style="background-color:#ffee00;color:#000000">a</td>`, `<td>b</td>`,
		`style="background-color:#102030;color:#ffffff"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	if strings.Contains(out, "url(") || strings.Contains(out, `<p data-ew-bg`) || strings.Count(out, "style=") != 2 {
		t.Fatalf("unchecked colors kept: %s", out)
	}
	md := ToHTML(&Body{Format: "markdown", Source: "<table><tbody><tr><td data-ew-bg=\"#336699\">m</td></tr></tbody></table>\n"})
	if !strings.Contains(md, `style="background-color:#336699;color:#ffffff"`) {
		t.Fatalf("markdown: %s", md)
	}
}
