package server

import (
	"fmt"
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/internal/webhook"
)

// routesWebhooks registers the administration of webhooks: targets, test
// messages and retrying failed deliveries.
func (s *Server) routesWebhooks() {
	// ---------------------------------------------------------------- webhooks (administrators)
	admin := func(fn func(w http.ResponseWriter, r *http.Request) (any, error)) func(w http.ResponseWriter, r *http.Request) (any, error) {
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			if err := requireAdmin(r); err != nil {
				return nil, err
			}
			return fn(w, r)
		}
	}
	// action: core.webhooks.list
	s.handle("GET /api/v1/admin/webhooks", admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := s.app.Webhooks.List(r.Context())
		// events of plugins come with their labels (the page picks the
		// language); a webhook gets them only when chosen
		plugin := []map[string]any{}
		var events []sdkplugins.PluginEvent
		if s.app.Instance != nil {
			events = s.app.Instance.SDK.PluginEvents()
		}
		for _, ev := range events {
			plugin = append(plugin, map[string]any{"name": ev.Def.GetName(), "plugin": ev.Plugin, "label": ev.Def.GetLabel().GetText()})
		}
		return map[string]any{"webhooks": list, "events": webhook.Events, "plugin_events": plugin, "formats": webhook.Formats,
			"accounts_in_all": s.app.Config.Get().Webhooks.AccountsInAll}, err
	}))
	// PUT /api/v1/admin/webhooks/options {"accounts_in_all": false}: whether
	// webhooks with "all events" also get the events of accounts
	// action: core.webhooks.options
	s.handle("PUT /api/v1/admin/webhooks/options", admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			AccountsInAll bool `json:"accounts_in_all"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.Config.Update(func(c *config.Config) error { c.Webhooks.AccountsInAll = in.AccountsInAll; return nil }); err != nil {
			return nil, err
		}
		s.auditSettings(r, "webhooks.options", fmt.Sprintf("accounts_in_all=%v", in.AccountsInAll))
		return map[string]bool{"accounts_in_all": in.AccountsInAll}, nil
	}))
	// action: core.webhooks.create
	s.handle("POST /api/v1/admin/webhooks", admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in webhook.Input
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		c, err := s.app.Webhooks.Create(r.Context(), in)
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "webhook.create", "webhook", c.ID, nil, c.Hook)
		return h.Created{V: c}, nil
	}))
	// action: core.webhooks.get
	s.handle("GET /api/v1/admin/webhooks/{id}", admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		hook, err := s.app.Webhooks.Get(r.Context(), id)
		if err != nil {
			return nil, err
		}
		del, err := s.app.Webhooks.Deliveries(r.Context(), id, h.QueryInt(r, "limit", 50))
		return map[string]any{"webhook": hook, "deliveries": del}, err
	}))
	// action: core.webhooks.update
	s.handle("PUT /api/v1/admin/webhooks/{id}", admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in webhook.Input
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		before, err := s.app.Webhooks.Get(r.Context(), id)
		if err != nil {
			return nil, err
		}
		c, err := s.app.Webhooks.Update(r.Context(), id, in)
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "webhook.update", "webhook", id, before, c.Hook)
		return c, nil
	}))
	// action: core.webhooks.delete
	s.handle("DELETE /api/v1/admin/webhooks/{id}", admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		before, err := s.app.Webhooks.Get(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if err := s.app.Webhooks.Delete(r.Context(), id); err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "webhook.delete", "webhook", id, before, nil)
		return h.NoContent{}, nil
	}))
	// POST /api/v1/admin/webhooks/{id}/test sends a test event
	// action: core.webhooks.test
	s.handle("POST /api/v1/admin/webhooks/{id}/test", admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		if err := s.app.Webhooks.Test(r.Context(), id); err != nil {
			return nil, err
		}
		return h.NoContent{}, audit.Log(r.Context(), s.app.DB, "webhook.test", "webhook", id, nil, nil)
	}))
	// POST /api/v1/admin/webhooks/{id}/deliveries/{did}/retry sends a delivery again
	// action: core.webhooks.retry
	s.handle("POST /api/v1/admin/webhooks/{id}/deliveries/{did}/retry", admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		did, err := h.PathID(r, "did")
		if err != nil {
			return nil, err
		}
		if err := s.app.Webhooks.Redeliver(r.Context(), id, did); err != nil {
			return nil, err
		}
		return h.NoContent{}, audit.Log(r.Context(), s.app.DB, "webhook.redeliver", "webhook", id, nil, map[string]any{"delivery": did})
	}))
}
