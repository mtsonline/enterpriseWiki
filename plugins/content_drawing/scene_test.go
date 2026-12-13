package content_drawing

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestCleanScene: shapes and text pass, written anew; deleted shapes, data
// of other applications and settings other than the background are left
// out; pictures, embeds, unknown kinds, links that are not web pages and
// scenes over the limits are refused.
func TestCleanScene(t *testing.T) {
	in := `{"type":"excalidraw","version":2,"source":"https://example.com","elements":[
		{"id":"a","type":"rectangle","customData":{"x":1},"link":"https://example.com/a"},
		{"id":"b","type":"text","text":"Hello","link":"/e/12"},
		{"id":"c","type":"ellipse","isDeleted":true}],
		"appState":{"viewBackgroundColor":"#ffffff","name":"x"},"files":{}}`
	out, err := CleanScene(json.RawMessage(in), 1<<20, 100)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "customData") || strings.Contains(s, `"c"`) || strings.Contains(s, `"source"`) || strings.Contains(s, `"name"`) ||
		!strings.Contains(s, `"viewBackgroundColor":"#ffffff"`) || !strings.Contains(s, "Hello") {
		t.Fatalf("cleaned: %s", s)
	}
	if got := sceneText(out); got != "Hello\n" {
		t.Errorf("text: %q", got)
	}
	// escapes of the sender are written as text (a database that is not
	// UTF-8 refuses them in JSON); numbers keep their digits
	out, err = CleanScene(json.RawMessage(`{"type":"excalidraw","elements":[{"type":"text","text":"Pr\u00fcfung","x":0.1234567890123}]}`), 1<<20, 10)
	if err != nil || !strings.Contains(string(out), `"text":"Prüfung"`) || !strings.Contains(string(out), `0.1234567890123`) {
		t.Errorf("escapes: %s %v", out, err)
	}
	for name, in := range map[string]string{
		"not a scene":   `{"type":"other","elements":[]}`,
		"files":         `{"type":"excalidraw","elements":[],"files":{"f":{"dataURL":"data:image/png;base64,AA"}}}`,
		"image":         `{"type":"excalidraw","elements":[{"type":"image","fileId":"f"}]}`,
		"embeddable":    `{"type":"excalidraw","elements":[{"type":"embeddable","link":"https://example.com"}]}`,
		"iframe":        `{"type":"excalidraw","elements":[{"type":"iframe"}]}`,
		"unknown":       `{"type":"excalidraw","elements":[{"type":"magicframe"}]}`,
		"script link":   `{"type":"excalidraw","elements":[{"type":"text","link":"javascript:alert(1)"}]}`,
		"data link":     `{"type":"excalidraw","elements":[{"type":"text","link":"data:text/html,x"}]}`,
		"other host":    `{"type":"excalidraw","elements":[{"type":"text","link":"//example.com/x"}]}`,
		"too many":      `{"type":"excalidraw","elements":[{"type":"line"},{"type":"line"},{"type":"line"}]}`,
		"not an object": `{"type":"excalidraw","elements":[1]}`,
	} {
		if _, err := CleanScene(json.RawMessage(in), 1<<20, 2); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
	if _, err := CleanScene(json.RawMessage(in), 100, 100); err == nil {
		t.Error("larger than the limit passed")
	}
}
