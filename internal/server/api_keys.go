package server

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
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
		check, err := keys.VerifyLog(r.Context(), s.app.DB)
		if err != nil {
			return nil, err
		}
		pool, err := s.app.TSAPool(r.Context())
		if err != nil {
			return nil, err
		}
		anchors, err := keys.VerifyAnchors(r.Context(), s.app.DB, pool)
		if err != nil {
			return nil, err
		}
		return struct {
			keys.LogCheck
			Anchors keys.AnchorCheck `json:"anchors"`
		}{check, anchors}, nil
	})
	// GET /api/v1/admin/keys/log/anchor: the time-stamping authority of the
	// key log and how many checkpoints carry a time stamp
	// action: core.keys.log.anchor.status
	s.handle("GET /api/v1/admin/keys/log/anchor", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return keys.GetAnchorStatus(r.Context(), s.app.DB, s.app.Config.Get().KeyLog.TSA)
	})
	// PUT /api/v1/admin/keys/log/anchor {tsa_url}: sets the authority (empty:
	// none); only the digest of each checkpoint is sent to it
	// action: core.keys.log.anchor.set
	s.handle("PUT /api/v1/admin/keys/log/anchor", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in struct {
			URL string `json:"tsa_url"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		in.URL = strings.TrimSpace(in.URL)
		if in.URL != "" {
			u, err := url.Parse(in.URL)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Fragment != "" || len(in.URL) > 500 {
				return nil, apperr.BadRequest("the address of the time-stamping authority must be an http(s) address")
			}
		}
		before := s.app.Config.Get().KeyLog.TSA
		if err := s.app.Config.Update(func(c *config.Config) error {
			c.KeyLog.TSA = in.URL
			return nil
		}); err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "keys.log.anchor", "settings", 0, nil, map[string]string{"before": before, "after": in.URL})
		return keys.GetAnchorStatus(r.Context(), s.app.DB, in.URL)
	})
	// POST /api/v1/admin/keys/log/anchor/run: seals the newest entries in a
	// checkpoint and asks for the missing time stamps now (otherwise hourly)
	// action: core.keys.log.anchor.run
	s.handle("POST /api/v1/admin/keys/log/anchor/run", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		tsa := s.app.Config.Get().KeyLog.TSA
		if tsa == "" {
			return nil, apperr.BadRequest("no time-stamping authority is set")
		}
		if err := s.app.CheckpointKeyLogNow(r.Context()); err != nil {
			return nil, err
		}
		runErr := s.app.AnchorKeyLog(r.Context())
		st, err := keys.GetAnchorStatus(r.Context(), s.app.DB, tsa)
		if err != nil {
			return nil, err
		}
		if runErr != nil && st.LastError == "" {
			st.LastError = runErr.Error()
		}
		return st, nil
	})
	s.routesKeyRequests()
}
