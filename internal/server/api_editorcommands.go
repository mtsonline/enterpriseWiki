package server

import (
	"net/http"

	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesEditorCommands: the "/" commands of SDK plugins in the editor
// (plan-sdk-editorbefehle-eigenschaftstypen.md, part 2). The editor lists
// them; running one returns the Markdown to insert (app.RunEditorCommand).
func (s *Server) routesEditorCommands() {
	// action: core.editor.commands.list (the commands of extensions in the "/" menu of the editor)
	s.handle("GET /api/v1/editor/commands", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		return map[string]any{"commands": s.app.EditorCommands()}, nil
	})
	// action: core.editor.commands.run (what a command of an extension inserts)
	s.handle("POST /api/v1/editor/commands/{plugin}/{name}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		var in struct {
			Element   int64             `json:"element"`
			Selection string            `json:"selection"`
			Params    map[string]string `json:"params"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		md, err := s.app.RunEditorCommand(r.Context(), r.PathValue("plugin"), r.PathValue("name"), in.Element, in.Selection, in.Params)
		if err != nil {
			return nil, err
		}
		return map[string]any{"markdown": md}, nil
	})
}
