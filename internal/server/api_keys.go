package server

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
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
	// POST /api/v1/admin/keys/renew {"name": "core/seal"}: a new version of
	// the key signs from now on, the old one only verifies (core.keys.manage)
	// action: core.keys.renew
	s.handle("POST /api/v1/admin/keys/renew", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in struct {
			Name string `json:"name"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.Keys.Renew(r.Context(), in.Name); err != nil {
			if errors.Is(err, keys.ErrNotRenewable) || errors.Is(err, keys.ErrNoKey) {
				return nil, apperr.BadRequest("this key cannot be renewed here")
			}
			return nil, err
		}
		return h.NoContent{}, nil
	})
}
