// Package content_drawing provides the element type "drawing": sketches,
// shapes and freehand drawings made with Excalidraw in the browser. A
// drawing keeps the scene (to change it later) and an SVG of it (to show
// it); the SVG is shown as an image with its text alternative, so reading
// a drawing loads no drawing code. The macro ::drawing shows a drawing in
// pages, with the permissions of the reader; the editor makes a new
// drawing in the category of the page, as it does with uploaded images.
//
// Everything from the browser is checked here (svg.go, scene.go): the SVG
// is written anew from an allow-list, the scene holds only shapes and
// text, no images, embeds or links outside the web.
package content_drawing

import (
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io/fs"
	"strings"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

// TypeID is the element type.
const TypeID = "content.drawing"

// Limits of the manifest (expert settings).
const (
	LimitSceneKB = "content.drawing.scene_kb"
	LimitShapes  = "content.drawing.shapes"
	LimitSVGKB   = "content.drawing.svg_kb"
)

// Bounds of the texts of a drawing.
const (
	maxAlt         = 500
	maxDescription = 4000
)

// Plugin is the drawing plugin.
type Plugin struct{ host *coreplugin.Host }

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Setup registers the element type and the macro.
func (p *Plugin) Setup(hs *coreplugin.Host) error {
	p.host = hs
	hs.RegisterElementType(Type{p: p})
	hs.RegisterMacro(drawingMacro{})
	return nil
}

// limit reads a limit; before Setup (in unit tests) the defaults of the
// manifest apply.
func (p *Plugin) limit(key string) int {
	if p != nil && p.host != nil {
		return int(p.host.Limit(key))
	}
	for _, l := range coreplugin.ParseManifest(manifest).Limits {
		if l.Key == key {
			return int(l.Default)
		}
	}
	return 0
}

// Body is the content of a drawing in one language.
type Body struct {
	// Alt is the text alternative of the picture (required once there is
	// a drawing); Description an optional longer description below it.
	Alt         string          `json:"alt"`
	Description string          `json:"description,omitempty"`
	Scene       json.RawMessage `json:"scene,omitempty"`
	SVG         string          `json:"svg,omitempty"`
	// Width and Height come from the SVG; the page reserves the space of
	// the picture before it is drawn.
	Width  float64 `json:"width,omitempty"`
	Height float64 `json:"height,omitempty"`
}

// Type implements content.ElementType.
type Type struct{ p *Plugin }

// TypeID implements content.ElementType.
func (Type) TypeID() string { return TypeID }

// Labels implements content.ElementType.
func (Type) Labels() map[string]string { return map[string]string{"en": "Drawing", "de": "Zeichnung"} }

// EmptyBody implements content.ElementType: a new drawing has nothing
// drawn yet.
func (Type) EmptyBody() json.RawMessage { return json.RawMessage(`{"alt":""}`) }

// Normalize implements content.ElementType: it checks the texts, the
// scene and the SVG and keeps the SVG only as written anew.
func (t Type) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	var b Body
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, apperr.BadRequest("drawing: invalid content: %v", err)
	}
	b.Alt = strings.TrimSpace(b.Alt)
	b.Description = strings.TrimSpace(b.Description)
	if utf8.RuneCountInString(b.Alt) > maxAlt || utf8.RuneCountInString(b.Description) > maxDescription {
		return nil, apperr.BadRequest("drawing: the text alternative may have at most %d characters, the description %d", maxAlt, maxDescription)
	}
	if (len(b.Scene) == 0 || string(b.Scene) == "null") != (b.SVG == "") {
		return nil, apperr.BadRequest("drawing: scene and picture belong together")
	}
	if b.SVG == "" {
		b.Scene, b.Width, b.Height = nil, 0, 0
		return json.Marshal(b)
	}
	if b.Alt == "" {
		return nil, apperr.BadRequest("drawing: describe the drawing in a short text for people who cannot see it")
	}
	scene, err := CleanScene(b.Scene, t.p.limit(LimitSceneKB)*1024, t.p.limit(LimitShapes))
	if err != nil {
		return nil, err
	}
	svg, err := CleanSVG([]byte(b.SVG), t.p.limit(LimitSVGKB)*1024)
	if err != nil {
		return nil, err
	}
	w, h, err := svgSize(svg)
	if err != nil {
		return nil, err
	}
	b.Scene, b.SVG, b.Width, b.Height = scene, string(svg), w, h
	return json.Marshal(b)
}

// Text implements content.ElementType: the texts of the drawing are found
// by the search.
func (Type) Text(raw json.RawMessage) string {
	var b Body
	_ = json.Unmarshal(raw, &b)
	return strings.TrimSpace(b.Alt + "\n" + b.Description + "\n" + sceneText(b.Scene))
}

var msgs = map[string]map[string]string{
	"en": {"empty": "Nothing is drawn yet."},
	"de": {"empty": "Noch nichts gezeichnet."},
}

func msg(lang, key string) string {
	if m, ok := msgs[lang]; ok {
		return m[key]
	}
	return msgs["en"][key]
}

// Render implements content.ElementType: the SVG as an image. An SVG in
// <img> runs no scripts and loads nothing; it was written anew anyway.
func (Type) Render(_ context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	var b Body
	if err := json.Unmarshal(raw, &b); err != nil {
		return "", err
	}
	return figure(rc.ElementID, rc.Lang, &b), nil
}

// figure is the HTML of a drawing, for the element and the macro.
func figure(id int64, lang string, b *Body) string {
	esc := html.EscapeString
	if b.SVG == "" {
		return fmt.Sprintf(`<div class="ewdraw ewdraw--empty" data-element="%d"><p class="ewdraw-empty">%s</p></div>`, id, esc(msg(lang, "empty")))
	}
	var s strings.Builder
	fmt.Fprintf(&s, `<figure class="ewdraw" data-element="%d"><img class="ewdraw-img" src="data:image/svg+xml;base64,%s" alt="%s" width="%s" height="%s" decoding="async">`,
		id, base64.StdEncoding.EncodeToString([]byte(b.SVG)), esc(b.Alt), dim(b.Width), dim(b.Height))
	if b.Description != "" {
		s.WriteString(`<figcaption class="ewdraw-caption">` + esc(b.Description) + `</figcaption>`)
	}
	s.WriteString(`</figure>`)
	return s.String()
}

func dim(v float64) string { return fmt.Sprintf("%d", int(v+0.5)) }
