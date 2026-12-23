package server

import (
	"net/http"

	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesSwitches: features such as comments and reactions switched on or
// off on a page or a category (content.Switches; decision of 22.12.2026).
func (s *Server) routesSwitches() {
	// action: core.elements.switches.get
	s.handle("GET /api/v1/elements/{id}/switches", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.Switches(r.Context(), id, 0)
	})
	// action: core.elements.switches.set
	s.handle("PUT /api/v1/elements/{id}/switches", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in map[string]*bool
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.SetSwitches(r.Context(), id, 0, in)
	})
	// action: core.categories.switches.get
	s.handle("GET /api/v1/categories/{id}/switches", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.Switches(r.Context(), 0, id)
	})
	// action: core.categories.switches.set
	s.handle("PUT /api/v1/categories/{id}/switches", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in map[string]*bool
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.SetSwitches(r.Context(), 0, id, in)
	})
}
