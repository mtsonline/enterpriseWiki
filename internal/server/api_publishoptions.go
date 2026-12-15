package server

import "net/http"

// routesPublishOptions: the publish options of SDK plugins for the publish
// dialog (plan-sdk-veroeffentlichungsoptionen.md); the values come with
// the publication (options["<plugin>.<name>"]).
func (s *Server) routesPublishOptions() {
	// action: core.publish_options.list (the choices of extensions in the publish dialog)
	s.handle("GET /api/v1/publish-options", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		return map[string]any{"options": s.app.PublishOptions()}, nil
	})
}
