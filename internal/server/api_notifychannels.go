package server

import (
	"net/http"

	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesNotifyChannels: the notification channels of SDK plugins a person
// switches on for themselves (plan-sdk-benachrichtigungskanaele.md).
// Switching one on sends the texts of one's notifications to the plugin,
// so it is account management: never through a key (meAccount).
func (s *Server) routesNotifyChannels() {
	// action: core.me.notify_channels.list (the channels of extensions for one's notifications)
	s.handle("GET /api/v1/me/notify-channels", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		list, err := s.app.MyNotifyChannels(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"channels": list}, nil
	})
	// action: core.me.notify_channels.set (switch a channel of an extension on or off for one's notifications)
	s.handle("PUT /api/v1/me/notify-channels/{plugin}/{channel}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.SetMyNotifyChannel(r.Context(), r.PathValue("plugin"), r.PathValue("channel"), in.Enabled); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
}
