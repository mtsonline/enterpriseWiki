package server

import (
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesActing: whether an SDK plugin that one writes to from outside (by
// e-mail, in a chat) may act for oneself (decisions of the project owner,
// 17.12.2026). Letting a plugin act for oneself is account management:
// never through a key (meAccount).
func (s *Server) routesActing() {
	// action: core.me.acting.list (the extensions one can write to by e-mail or in a chat, and whether they act for one)
	s.handle("GET /api/v1/me/acting", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		list, err := s.app.MyActing(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"plugins": list}, nil
	})
	// action: core.me.acting.set (let an extension act for oneself by e-mail or in a chat, or not)
	s.handle("PUT /api/v1/me/acting/{plugin}/{way}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		way := app.ActWay(r.PathValue("way"))
		if way != app.ActByMail && way != app.ActInChat {
			return nil, apperr.NotFound("plugin to act for you")
		}
		var in struct {
			Act bool `json:"act"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.SetMyActing(r.Context(), r.PathValue("plugin"), way, in.Act); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
}
