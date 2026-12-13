package core_html

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Free background colors of table cells: the editor writes a checked hex
// value (data-ew-bg="#rrggbb", the only form the sanitizer keeps); the
// page shows it with the text color of more contrast, black or white,
// which reaches at least 4.5:1 (WCAG 2.2 AA) for every background. The
// colors of the palette (class ew-cell--<color>) follow the template and
// the dark mode instead.

// cellBg finds the free background of a cell in sanitized HTML.
var cellBg = regexp.MustCompile(`(<t[dh]\b[^>]*?) data-ew-bg="#([0-9a-fA-F]{6})"`)

// cellColors adds the colors to the cells with a free background.
func cellColors(s string) string {
	if !strings.Contains(s, "data-ew-bg") {
		return s
	}
	return cellBg.ReplaceAllStringFunc(s, func(m string) string {
		p := cellBg.FindStringSubmatch(m)
		hex := strings.ToLower(p[2])
		return p[1] + ` data-ew-bg="#` + hex + `" style="background-color:#` + hex + `;color:` + TextOn(hex) + `"`
	})
}

// luminance is the relative luminance of a color "rrggbb" (WCAG 2.2).
func luminance(hex string) float64 {
	ch := func(i int) float64 {
		v, _ := strconv.ParseUint(hex[i:i+2], 16, 8)
		c := float64(v) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(0) + 0.7152*ch(2) + 0.0722*ch(4)
}

// TextOn is the text color for a background "rrggbb": black or white,
// whichever has more contrast.
func TextOn(hex string) string {
	l := luminance(hex)
	if (l+0.05)/0.05 >= 1.05/(l+0.05) {
		return "#000000"
	}
	return "#ffffff"
}
