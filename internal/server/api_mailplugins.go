package server

import (
	"net/http"

	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesMailPlugins: whether an SDK plugin that receives e-mail may act
// for the person who writes to it ("act for me by e-mail"; decision of the
// project owner, 17.12.2026). Letting a plugin act for oneself is account
// management: never through a key (meAccount).
func (s *Server) routesMailPlugins() {
	// action: core.me.mail_plugins.list (the extensions one can e-mail, and whether they act for one)
	s.handle("GET /api/v1/me/mail-plugins", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		list, err := s.app.MyMailPlugins(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"plugins": list}, nil
	})
	// action: core.me.mail_plugins.set (let an extension act for oneself when one e-mails it, or not)
	s.handle("PUT /api/v1/me/mail-plugins/{plugin}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		var in struct {
			Act bool `json:"act"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.SetMyMailAct(r.Context(), r.PathValue("plugin"), in.Act); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
}
