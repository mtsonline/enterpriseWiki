package content_drawing

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// The scene is what Excalidraw needs to change a drawing later. It is read
// only by Excalidraw in the browser of an editor, but it comes from the
// browser of another person, so CleanScene keeps only what a drawing of
// shapes and text needs:
//   - shapes of the allowed kinds; deleted ones are dropped;
//   - no pictures (their data would bypass the checks of the media), no
//     embedded web pages, no data of other applications (customData);
//   - links only to web pages or into the wiki;
//   - of the settings only the background colour.
// The scene is written anew from these parts.

// shapeTypes are the kinds of shapes a drawing may hold.
var shapeTypes = map[string]bool{
	"rectangle": true, "ellipse": true, "diamond": true, "arrow": true, "line": true,
	"freedraw": true, "text": true, "frame": true,
}

var reBackground = regexp.MustCompile(`^(#[0-9A-Fa-f]{3,8}|transparent)$`)

// CleanScene checks a scene of Excalidraw and returns it written anew.
func CleanScene(raw json.RawMessage, maxBytes, maxShapes int) (json.RawMessage, error) {
	if len(raw) > maxBytes {
		return nil, apperr.BadRequest("drawing: the drawing is larger than %d KB", maxBytes/1024)
	}
	var in struct {
		Type     string            `json:"type"`
		Elements []json.RawMessage `json:"elements"`
		AppState struct {
			Background string `json:"viewBackgroundColor"`
		} `json:"appState"`
		Files map[string]json.RawMessage `json:"files"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if err := d.Decode(&in); err != nil || in.Type != "excalidraw" {
		return nil, apperr.BadRequest("drawing: the scene is no drawing")
	}
	if len(in.Files) > 0 {
		return nil, apperr.BadRequest("drawing: pictures in drawings are not supported")
	}
	if len(in.Elements) > maxShapes {
		return nil, apperr.BadRequest("drawing: more than %d shapes", maxShapes)
	}
	out := struct {
		Type     string            `json:"type"`
		Version  int               `json:"version"`
		Elements []json.RawMessage `json:"elements"`
		AppState map[string]string `json:"appState"`
	}{Type: "excalidraw", Version: 2, Elements: []json.RawMessage{}, AppState: map[string]string{}}
	if reBackground.MatchString(in.AppState.Background) {
		out.AppState["viewBackgroundColor"] = in.AppState.Background
	}
	for i, e := range in.Elements {
		// decoded completely and written anew: no escapes or spacing of
		// the sender pass on (numbers keep their digits)
		var el map[string]any
		dec := json.NewDecoder(bytes.NewReader(e))
		dec.UseNumber()
		if err := dec.Decode(&el); err != nil || el == nil {
			return nil, apperr.BadRequest("drawing: shape %d is invalid", i+1)
		}
		if deleted, _ := el["isDeleted"].(bool); deleted {
			continue
		}
		kind, _ := el["type"].(string)
		if !shapeTypes[kind] {
			return nil, apperr.BadRequest("drawing: shapes of the kind %q are not supported", kind)
		}
		if link, ok := el["link"]; ok && link != nil {
			s, isText := link.(string)
			if !isText || !safeLink(s) {
				return nil, apperr.BadRequest("drawing: shape %d links to a place that is not allowed", i+1)
			}
		}
		delete(el, "customData")
		clean, err := json.Marshal(el)
		if err != nil {
			return nil, err
		}
		out.Elements = append(out.Elements, clean)
	}
	return json.Marshal(out)
}

// safeLink allows links to web pages and into the wiki; never scripts,
// data or other schemes.
func safeLink(s string) bool {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	switch {
	case s == "":
		return true
	case strings.HasPrefix(low, "https://"), strings.HasPrefix(low, "http://"):
		return !strings.ContainsAny(s, " \t\r\n\"'<>")
	case strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") && !strings.Contains(s, `\`):
		return !strings.ContainsAny(s, " \t\r\n\"'<>")
	}
	return false
}

// sceneText is the text of the text shapes, for the search.
func sceneText(raw json.RawMessage) string {
	var s struct {
		Elements []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"elements"`
	}
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	var b strings.Builder
	for _, e := range s.Elements {
		if e.Type == "text" && e.Text != "" {
			b.WriteString(e.Text + "\n")
		}
	}
	return b.String()
}

// svgSize reads width and height of a cleaned SVG (its root attributes).
func svgSize(svg []byte) (w, h float64, err error) {
	end := bytes.IndexByte(svg, '>')
	if end < 0 {
		return 0, 0, apperr.BadRequest("drawing: the picture has no size")
	}
	root := string(svg[:end])
	attr := func(name string) float64 {
		i := strings.Index(root, " "+name+`="`)
		if i < 0 {
			return 0
		}
		v := root[i+len(name)+3:]
		v = strings.TrimSuffix(v[:strings.IndexByte(v, '"')], "px")
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	w, h = attr("width"), attr("height")
	if w <= 0 || h <= 0 || w > 100000 || h > 100000 {
		return 0, 0, apperr.BadRequest("drawing: the picture has no valid size")
	}
	return w, h, nil
}
