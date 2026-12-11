package server

import (
	_ "embed"
	"encoding/json"
)

// The drawing of the demo (plugin content.drawing): the steps of a request
// as three boxes with arrows, made with Excalidraw (scene and its SVG, one
// per language), so that it can be changed in the demo like any drawing.
var (
	//go:embed demodata/drawing-en.json
	demoDrawingEN []byte
	//go:embed demodata/drawing-de.json
	demoDrawingDE []byte
)

// demoDrawing creates the drawing in the media of the demo (r.drawing); it
// is shown by the station of the tour. Without the plugin nothing is made.
func demoDrawing(d *demoRun, r *demoRefs) {
	if d.err != nil || !d.hasType("content.drawing") {
		return
	}
	texts := map[string]struct {
		raw              []byte
		alt, description string
	}{
		"en": {demoDrawingEN, "A request in three steps: request, review, approval.", "Every request goes through the same three steps."},
		"de": {demoDrawingDE, "Ein Antrag in drei Schritten: Antrag, Prüfung, Freigabe.", "Jeder Antrag durchläuft dieselben drei Schritte."},
	}
	bodies := map[string]any{}
	for _, l := range d.langs {
		t, ok := texts[l]
		if !ok {
			continue // like the other content of the demo: English and German
		}
		var drawn struct {
			Scene json.RawMessage `json:"scene"`
			SVG   string          `json:"svg"`
		}
		if err := json.Unmarshal(t.raw, &drawn); err != nil {
			d.err = err
			return
		}
		bodies[l] = map[string]any{"alt": t.alt, "description": t.description, "scene": drawn.Scene, "svg": drawn.SVG}
	}
	r.drawing = d.element(r.media, "content.drawing", d.tr("The steps of a request", "Die Schritte eines Antrags"), bodies, nil)
}
