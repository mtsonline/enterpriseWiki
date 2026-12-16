package server

import (
	"net/http"
)

// routesPluginViews serves the views of SDK plugins (way 1, described by
// the plugin and drawn by the wiki; internal/app/sdkviews.go): the list a
// person may open and one checked view.
func (s *Server) routesPluginViews() {
	// action: core.plugins.sdk.views.list (the views of SDK plugins the person may open)
	s.handle("GET /api/v1/plugins/views", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		return map[string]any{"views": s.app.PluginViews(r.Context())}, nil
	})
	// action: core.plugins.sdk.views.get (one view of an SDK plugin, checked, with the actions it names)
	s.handle("GET /api/v1/plugins/views/{id}/{view}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		q := r.URL.Query()
		return s.app.PluginView(r.Context(), r.PathValue("id"), r.PathValue("view"), q.Get("lang"), q.Get("params"))
	})
}
