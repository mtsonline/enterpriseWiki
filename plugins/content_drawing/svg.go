package content_drawing

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// The SVG of a drawing comes from the browser and is therefore hostile
// until checked. CleanSVG does not filter it: it reads it with a strict
// XML parser and writes a new document from what it understood, so
// comments, processing instructions, DOCTYPE and entities never pass. Only
// the elements and attributes Excalidraw writes for shapes and text are
// allowed, each attribute with a pattern for its value; references point
// only into the document (url(#id)). The embedded fonts are not passed on:
// the style is written anew from the font names and their WOFF2 data.
// Anything else (scripts, event attributes, images, foreignObject, links,
// external references) makes the whole SVG invalid: a drawing is saved as
// it is or not at all.

const svgNS = "http://www.w3.org/2000/svg"

// Structural bounds against documents built to exhaust the parser.
const (
	maxSVGDepth    = 32
	maxSVGElements = 50000
	maxFonts       = 16
)

var (
	reID     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
	reNumber = regexp.MustCompile(`^-?(\d+(\.\d+)?|\.\d+)([eE][-+]?\d+)?(px)?$`)
	// path data and transforms: numbers, commands and separators only
	rePath      = regexp.MustCompile(`^[MmLlHhVvCcSsQqTtAaZz0-9eE.,+\-\s]*$`)
	reTransform = regexp.MustCompile(`^((translate|rotate|scale|matrix|skewX|skewY)\([0-9eE.,+\-\s]*\)\s*)*$`)
	reColor     = regexp.MustCompile(`^(#[0-9A-Fa-f]{3,8}|[a-z]{3,20}|rgba?\([0-9.,%\s]+\))$`)
	reList      = regexp.MustCompile(`^[0-9eE.,+\-\s]*$`)
	reFamily    = regexp.MustCompile(`^[A-Za-z0-9 _,-]{1,200}$`)
	reURLRef    = regexp.MustCompile(`^url\(#([A-Za-z][A-Za-z0-9_-]{0,63})\)$`)
	reFontFace  = regexp.MustCompile(`@font-face\s*\{\s*font-family:\s*"?([A-Za-z0-9_-]+( [A-Za-z0-9_-]+){0,3})"?\s*;\s*src:\s*url\(data:font/woff2;base64,([A-Za-z0-9+/=]+)\)\s*;?\s*\}`)
)

// check is the pattern a value of an attribute must match.
type check func(string) bool

func pattern(re *regexp.Regexp) check { return re.MatchString }

func oneOf(values ...string) check {
	return func(v string) bool {
		for _, x := range values {
			if v == x {
				return true
			}
		}
		return false
	}
}

var (
	number   = pattern(reNumber)
	color    = pattern(reColor)
	urlRef   = pattern(reURLRef)
	presAttr = map[string]check{ // presentation attributes, allowed on every element
		"id": pattern(reID), "transform": pattern(reTransform),
		"fill": color, "stroke": color, "stroke-width": number, "stroke-dasharray": pattern(reList),
		"stroke-linecap": oneOf("butt", "round", "square"), "stroke-linejoin": oneOf("miter", "round", "bevel"),
		"stroke-opacity": number, "fill-opacity": number, "opacity": number, "fill-rule": oneOf("nonzero", "evenodd"),
		"mask": urlRef, "clip-path": urlRef,
	}
	textAttr = map[string]check{
		"x": number, "y": number, "font-family": pattern(reFamily), "font-size": number,
		"text-anchor": oneOf("start", "middle", "end"), "direction": oneOf("ltr", "rtl"),
		"dominant-baseline": oneOf("alphabetic", "middle", "central", "hanging", "auto"),
		"style":             oneOf("white-space: pre;"),
	}
	// svgElements are the elements and their own attributes.
	svgElements = map[string]map[string]check{
		"svg":      {"version": oneOf("1.1"), "viewBox": pattern(reList), "width": number, "height": number},
		"g":        {"stroke-linecap": oneOf("butt", "round", "square")},
		"defs":     {},
		"clipPath": {},
		"mask":     {"x": number, "y": number, "width": number, "height": number, "maskUnits": oneOf("userSpaceOnUse", "objectBoundingBox")},
		"path":     {"d": pattern(rePath)},
		"rect":     {"x": number, "y": number, "width": number, "height": number, "rx": number, "ry": number},
		"circle":   {"cx": number, "cy": number, "r": number},
		"ellipse":  {"cx": number, "cy": number, "rx": number, "ry": number},
		"line":     {"x1": number, "y1": number, "x2": number, "y2": number},
		"polyline": {"points": pattern(reList)},
		"polygon":  {"points": pattern(reList)},
		"text":     textAttr,
		"tspan":    textAttr,
		"title":    {},
		"desc":     {},
	}
	// textual elements: their character data is kept (escaped)
	textual = map[string]bool{"text": true, "tspan": true, "title": true, "desc": true}
	// dropped with their content: they hold nothing that is drawn
	dropped = map[string]bool{"metadata": true}
)

// errSVG is the answer for every refused SVG; the detail names the place.
func errSVG(format string, a ...any) error {
	return apperr.BadRequest("drawing: the SVG is not allowed: "+format, a...)
}

// CleanSVG checks an SVG of Excalidraw and returns it written anew. maxBytes
// bounds the input.
func CleanSVG(in []byte, maxBytes int) ([]byte, error) {
	if len(in) > maxBytes {
		return nil, errSVG("larger than %d KB", maxBytes/1024)
	}
	d := xml.NewDecoder(bytes.NewReader(in))
	d.Strict = true
	d.Entity = nil // only the five predefined entities
	var out bytes.Buffer
	out.Grow(len(in))
	var (
		stack   []string // open elements as written
		skip    int      // depth inside a dropped element
		count   int
		ids     = map[string]bool{}
		refs    []string
		inStyle bool
		style   strings.Builder
		root    bool
	)
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errSVG("%v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if skip > 0 {
				skip++
				continue
			}
			if inStyle {
				return nil, errSVG("an element inside the style")
			}
			if t.Name.Space != svgNS {
				return nil, errSVG("element %q outside the SVG namespace", t.Name.Local)
			}
			if len(stack) == 0 {
				if root || t.Name.Local != "svg" {
					return nil, errSVG("the document must be one svg element")
				}
				root = true
			}
			if dropped[t.Name.Local] {
				skip = 1
				continue
			}
			if count++; count > maxSVGElements {
				return nil, errSVG("more than %d elements", maxSVGElements)
			}
			if len(stack) >= maxSVGDepth {
				return nil, errSVG("nested deeper than %d", maxSVGDepth)
			}
			if t.Name.Local == "style" {
				if len(stack) == 0 || stack[len(stack)-1] != "defs" || len(t.Attr) > 1 || (len(t.Attr) == 1 && t.Attr[0].Name.Local != "class") {
					return nil, errSVG("a style outside defs or with attributes")
				}
				inStyle = true
				style.Reset()
				stack = append(stack, "style")
				continue
			}
			own, ok := svgElements[t.Name.Local]
			if !ok {
				return nil, errSVG("element %q", t.Name.Local)
			}
			out.WriteString("<" + t.Name.Local)
			if len(stack) == 0 {
				out.WriteString(` xmlns="` + svgNS + `"`)
			}
			for _, a := range t.Attr {
				name := a.Name.Local
				if a.Name.Space == "xmlns" || (a.Name.Space == "" && name == "xmlns") {
					if a.Value != svgNS {
						return nil, errSVG("another namespace %q", a.Value)
					}
					continue
				}
				if a.Name.Space != "" {
					return nil, errSVG("attribute %s:%s", a.Name.Space, name)
				}
				if name == "class" {
					continue // classes style nothing without a style sheet of the page
				}
				ok := own[name]
				if ok == nil {
					ok = presAttr[name]
				}
				if ok == nil {
					return nil, errSVG("attribute %q on %q", name, t.Name.Local)
				}
				v := strings.TrimSpace(a.Value)
				if !ok(v) {
					return nil, errSVG("value of %q on %q", name, t.Name.Local)
				}
				if name == "id" {
					ids[v] = true
				}
				if m := reURLRef.FindStringSubmatch(v); m != nil {
					refs = append(refs, m[1])
				}
				out.WriteString(" " + name + `="`)
				_ = xml.EscapeText(&out, []byte(v))
				out.WriteString(`"`)
			}
			out.WriteString(">")
			stack = append(stack, t.Name.Local)
		case xml.EndElement:
			if skip > 0 {
				skip--
				continue
			}
			if len(stack) == 0 {
				return nil, errSVG("an end without a start")
			}
			name := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if name == "style" {
				inStyle = false
				css, err := cleanFonts(style.String())
				if err != nil {
					return nil, err
				}
				if css != "" {
					out.WriteString("<style>" + css + "</style>")
				}
				continue
			}
			out.WriteString("</" + name + ">")
		case xml.CharData:
			if skip > 0 {
				continue
			}
			if inStyle {
				if style.Len()+len(t) > maxBytes {
					return nil, errSVG("style too large")
				}
				style.Write(t)
				continue
			}
			if len(stack) > 0 && textual[stack[len(stack)-1]] {
				_ = xml.EscapeText(&out, t)
			} else if strings.TrimSpace(string(t)) != "" {
				return nil, errSVG("text outside a text element")
			}
		case xml.Comment:
			// dropped
		case xml.ProcInst:
			if t.Target != "xml" {
				return nil, errSVG("processing instruction %q", t.Target)
			}
		case xml.Directive:
			return nil, errSVG("a DOCTYPE or other directive")
		}
	}
	if !root || len(stack) != 0 {
		return nil, errSVG("incomplete document")
	}
	for _, r := range refs {
		if !ids[r] {
			return nil, errSVG("reference to the missing id %q", r)
		}
	}
	return out.Bytes(), nil
}

// cleanFonts accepts only @font-face rules with a font name and WOFF2 data
// and writes them anew; anything else in the style is refused.
func cleanFonts(css string) (string, error) {
	rest := reFontFace.ReplaceAllString(css, "")
	if strings.TrimSpace(rest) != "" {
		return "", errSVG("the style holds more than fonts")
	}
	var b strings.Builder
	faces := reFontFace.FindAllStringSubmatch(css, -1)
	if len(faces) > maxFonts {
		return "", errSVG("more than %d fonts", maxFonts)
	}
	for _, f := range faces {
		data, err := base64.StdEncoding.DecodeString(f[3])
		if err != nil || !bytes.HasPrefix(data, []byte("wOF2")) {
			return "", errSVG("the font %q is no WOFF2", f[1])
		}
		fmt.Fprintf(&b, "@font-face{font-family:\"%s\";src:url(data:font/woff2;base64,%s)}", f[1], base64.StdEncoding.EncodeToString(data))
	}
	return b.String(), nil
}
