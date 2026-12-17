package markdown

// Two attributes Markdown itself has no form for, written like the
// attributes of macros:
//   - the anchor of a heading: ## Title {#anchor}. Without it the anchor is
//     made from the title; an own one keeps links to it working (pages
//     from other systems, an anchor that stays when the title changes).
//   - the size of an image: ![alt](src){width=200 height=100}, one or
//     both. The wiki shows the image that size (never wider than the page;
//     with one of the two, the other follows the picture); without them,
//     as large as it is.
// Only exactly these forms count; any other text in braces stays text, and
// an escaped brace (\{) always does.

import (
	"regexp"
	"strconv"
	"strings"

	gast "github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
)

// MaxImageWidth bounds the width and height of an image in pixels.
const MaxImageWidth = 4000

// imageAttrs are the attributes right after an image.
var imageAttrs = regexp.MustCompile(`^\{((?:width|height)=[1-9][0-9]{0,3})(?: ((?:width|height)=[1-9][0-9]{0,3}))?\}`)

// ImageSize is the size of an image as Markdown keeps it: a number of
// pixels from 1 to MaxImageWidth, else 0 (not set).
func ImageSize(v string) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > MaxImageWidth || strconv.Itoa(n) != v {
		return 0
	}
	return n
}

// FormatImageSize writes the attributes of an image of that size ("" for
// none); 0 is not set.
func FormatImageSize(width, height int) string {
	var parts []string
	if width > 0 {
		parts = append(parts, "width="+strconv.Itoa(width))
	}
	if height > 0 {
		parts = append(parts, "height="+strconv.Itoa(height))
	}
	if len(parts) == 0 {
		return ""
	}
	return "{" + strings.Join(parts, " ") + "}"
}

// headingAnchor is an own anchor at the end of a heading.
var headingAnchor = regexp.MustCompile(`[ \t]*\{#([A-Za-z][A-Za-z0-9_-]{0,99})\}[ \t]*$`)

// attributeTransformer moves {#anchor} at the end of a heading onto the
// heading and {width=N height=N} after an image onto the image.
type attributeTransformer struct{}

// Transform implements parser.ASTTransformer.
func (attributeTransformer) Transform(doc *gast.Document, reader text.Reader, _ parser.Context) {
	source := reader.Source()
	_ = gast.Walk(doc, func(node gast.Node, entering bool) (gast.WalkStatus, error) {
		if h, ok := node.(*gast.Heading); ok && entering {
			headingID(h, source)
			return gast.WalkContinue, nil
		}
		img, ok := node.(*gast.Image)
		if !entering || !ok {
			return gast.WalkContinue, nil
		}
		next, ok := img.NextSibling().(*gast.Text)
		if !ok {
			return gast.WalkSkipChildren, nil
		}
		raw := next.Value.Bytes(source)
		m := imageAttrs.FindSubmatch(raw)
		if m == nil {
			return gast.WalkSkipChildren, nil
		}
		sizes := map[string]string{}
		for _, kv := range m[1:] {
			if len(kv) == 0 {
				continue
			}
			k, v, _ := strings.Cut(string(kv), "=")
			if _, twice := sizes[k]; twice || ImageSize(v) == 0 {
				return gast.WalkSkipChildren, nil
			}
			sizes[k] = v
		}
		for _, k := range []string{"width", "height"} {
			if v, ok := sizes[k]; ok {
				img.SetAttribute(k, text.NewMultiLineValueFromString(v, text.IdentityDecoder))
			}
		}
		if rest := string(raw[len(m[0]):]); rest == "" && !next.SoftLineBreak() && !next.HardLineBreak() {
			img.Parent().RemoveChild(next)
		} else {
			next.Value = text.NewSingleLineValueFromString(rest, text.IdentityDecoder)
		}
		return gast.WalkSkipChildren, nil
	})
}

// headingID takes an own anchor from the last text of the heading. The
// text must be the source as written (not unescaped, not after a code
// span), so an escaped brace is never taken.
func headingID(h *gast.Heading, source []byte) {
	last, ok := h.LastChild().(*gast.Text)
	if !ok || last.Value.IsOwned() {
		return
	}
	raw := last.Value.Bytes(source)
	m := headingAnchor.FindSubmatchIndex(raw)
	if m == nil {
		return
	}
	// a backslash right before the brace escapes it
	if brace := m[0] + len(raw[m[0]:]) - len(strings.TrimLeft(string(raw[m[0]:]), " \t")); brace > 0 && raw[brace-1] == '\\' {
		return
	}
	h.SetAttribute("id", text.NewMultiLineValueFromString(string(raw[m[2]:m[3]]), text.IdentityDecoder))
	last.Value = text.NewSingleLineValueFromString(string(raw[:m[0]]), text.IdentityDecoder)
}
