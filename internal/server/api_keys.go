package server

import (
	"net/http"
	"strconv"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/version"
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
	// GET /api/v1/admin/keys/cbom → the inventory as a CBOM (CycloneDX 1.7,
	// facts only, never a secret), for the tools of an organisation
	// action: core.keys.cbom
	s.handle("GET /api/v1/admin/keys/cbom", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		items, err := s.app.Keys.Inventory(r.Context())
		if err != nil {
			return nil, err
		}
		return keys.BuildCBOM(items, s.app.Config.Get().UI.SiteName, version.Version, time.Now()), nil
	})
	// GET /api/v1/admin/keys/log?before=SEQ&limit=N: the key log, newest first
	// action: core.keys.log
	s.handle("GET /api/v1/admin/keys/log", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		return keys.LogPage(r.Context(), s.app.DB, before, limit)
	})
	// GET /api/v1/admin/keys/log/verify: checks the chain and the sealed checkpoints
	// action: core.keys.log.verify
	s.handle("GET /api/v1/admin/keys/log/verify", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return keys.VerifyLog(r.Context(), s.app.DB)
	})
	s.routesKeyRequests()
}
