package confluence

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
)

// Colours of the source that the wiki shows: the background of table
// cells, and background and border of a panel. The wiki checks contrast
// (WCAG 2.2, 1.4.3) and refuses a block whose text cannot be read on its
// background, so every background written here comes with the text colour
// of more contrast, black or white, which reaches 4.5:1 on every colour.
// Contrast goes before the exact colours of the source (decision of the
// project owner, 03.12.2026).

// cellPalette are the names of the cell colours of the wiki that follow
// the template and the dark mode (class ew-cell--<name>).
var cellPalette = setOf(`grey blue green yellow red orange purple teal`)

// namedColours are the names of CSS colours that occur in settings people
// typed by hand.
var namedColours = map[string]string{
	"white": "#ffffff", "black": "#000000", "red": "#ff0000", "green": "#008000", "blue": "#0000ff",
	"yellow": "#ffff00", "orange": "#ffa500", "purple": "#800080", "grey": "#808080", "gray": "#808080",
	"silver": "#c0c0c0", "lightgrey": "#d3d3d3", "lightgray": "#d3d3d3", "darkgrey": "#a9a9a9", "darkgray": "#a9a9a9",
	"navy": "#000080", "teal": "#008080", "maroon": "#800000", "olive": "#808000", "lime": "#00ff00",
	"aqua": "#00ffff", "cyan": "#00ffff", "fuchsia": "#ff00ff", "magenta": "#ff00ff", "pink": "#ffc0cb",
	"brown": "#a52a2a", "gold": "#ffd700", "beige": "#f5f5dc", "ivory": "#fffff0", "lightblue": "#add8e6",
	"lightgreen": "#90ee90", "lightyellow": "#ffffe0", "whitesmoke": "#f5f5f5", "gainsboro": "#dcdcdc",
}

// hexColour6 brings a colour of the source into the form #rrggbb (lower
// case): #rgb, #rrggbb, rrggbb without the sign, rgb(r, g, b) and the
// common names; "" when it is none of these.
func hexColour6(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if h, ok := namedColours[v]; ok {
		return h
	}
	if m := rgbColour.FindStringSubmatch(v); m != nil {
		r, _ := strconv.Atoi(m[1])
		g, _ := strconv.Atoi(m[2])
		b, _ := strconv.Atoi(m[3])
		if r > 255 || g > 255 || b > 255 {
			return ""
		}
		return fmt.Sprintf("#%02x%02x%02x", r, g, b)
	}
	if !strings.HasPrefix(v, "#") && len(v) == 6 {
		v = "#" + v
	}
	if hexColour.MatchString(v) {
		return v
	}
	if m := hexShort.FindStringSubmatch(v); m != nil {
		return "#" + m[1] + m[1] + m[2] + m[2] + m[3] + m[3]
	}
	return ""
}

// textOn is the text colour for a background #rrggbb: black or white,
// whichever has more contrast (the rule of the wiki for free colours).
func textOn(hex string) string {
	ch := func(i int) float64 {
		n, _ := strconv.ParseUint(hex[i:i+2], 16, 8)
		c := float64(n) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	l := 0.2126*ch(1) + 0.7152*ch(3) + 0.0722*ch(5)
	if (l+0.05)/0.05 >= 1.05/(l+0.05) {
		return "#000000"
	}
	return "#ffffff"
}

// cellColour returns how the background of a table cell of the source is
// written: a class of the palette for a named colour, else the free
// colour; both "" when the cell has no colour that is understood.
func cellColour(n *node) (class, free string) {
	v := strings.ToLower(strings.TrimSpace(n.attrs["data-highlight-colour"]))
	if v == "" {
		for _, cl := range strings.Fields(n.attrs["class"]) {
			if rest, ok := strings.CutPrefix(cl, "highlight-"); ok {
				v = strings.ToLower(rest)
			}
		}
	}
	if v == "" {
		v = styleProps(n.attrs["style"])["background-color"]
	}
	if v == "" || v == "transparent" || v == "inherit" {
		return "", ""
	}
	if v == "gray" {
		v = "grey"
	}
	if cellPalette[v] {
		return "ew-cell--" + v, ""
	}
	return "", hexColour6(v)
}

// optionsText writes options of a block in the text form of the wiki:
// pairs id:value separated by spaces, every character outside
// [A-Za-z0-9._~/+-] as %XX.
func optionsText(o map[string]string) string {
	ids := make([]string, 0, len(o))
	for id := range o {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(id + ":")
		for j := 0; j < len(o[id]); j++ {
			ch := o[id][j]
			if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.IndexByte("._~/+-", ch) >= 0 {
				b.WriteByte(ch)
			} else {
				fmt.Fprintf(&b, "%%%02X", ch)
			}
		}
	}
	return b.String()
}

var borderStyles = setOf(`solid dashed dotted double none`)

// panelLook turns the colours of a panel of the source into the type
// without meaning, options of the block and the colour pair of the title
// bar. A colour that is not understood is counted as a loss.
func (c *converter) panelLook(target *capabilities.Macro, params map[string]string, out map[string]any) {
	if t := target.Param("type"); t != nil && slices.Contains(t.Options, "neutral") {
		out["type"] = "neutral"
	}
	colour := func(name string) string {
		v := params[name]
		if v == "" {
			return ""
		}
		h := hexColour6(v)
		if h == "" {
			c.lose("colour of a panel that is not understood (" + identifier(kParamName, name) + ")")
		}
		return h
	}
	if target.Param("options") != nil {
		o := map[string]string{}
		if bg := colour("bgColor"); bg != "" {
			o["bg_color"], o["text_color"] = bg, textOn(bg)
		}
		width, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(params["borderWidth"]), "px"))
		style := strings.ToLower(strings.TrimSpace(params["borderStyle"]))
		switch {
		case params["borderWidth"] != "" && width == 0 || style == "none":
			o["border_style"] = "none"
		case params["borderColor"] != "" || params["borderWidth"] != "" || style != "":
			if !borderStyles[style] {
				style = "solid"
			}
			o["border_style"] = style
			if width > 0 {
				o["border_width"] = strconv.Itoa(min(width, 8))
			}
			if bc := colour("borderColor"); bc != "" {
				o["border_color"] = bc
			}
		}
		if len(o) > 0 {
			out["options"] = optionsText(o)
		}
	}
	if t := target.Param("title_color"); t != nil && params["title"] != "" {
		if h := colour("titleBGColor"); h != "" {
			if name := colourName(h); slices.Contains(t.Options, name) {
				out["title_color"] = name
			}
		}
	}
}
