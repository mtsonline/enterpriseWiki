package server

import (
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/keys"
)

// routesKeys: the inventory of keys, certificates and secrets with the
// quantum traffic light (internal/keys). Facts only, never a secret part;
// permission core.keys.view (by default administrators only).
func (s *Server) routesKeys() {
	// GET /api/v1/admin/keys → {items, lights: {green, yellow, red}}
	// action: core.keys.list
	s.handle("GET /api/v1/admin/keys", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		items, err := s.app.Keys.Inventory(r.Context())
		if err != nil {
			return nil, err
		}
		lights := map[keys.Light]int{keys.Green: 0, keys.Yellow: 0, keys.Red: 0}
		for _, it := range items {
			if it.Light != "" {
				lights[it.Light]++
			}
		}
		return map[string]any{"items": items, "lights": lights}, nil
	})
}
