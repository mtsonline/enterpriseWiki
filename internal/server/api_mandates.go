package server

import (
	"net/http"
	"regexp"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// mandateID is the number of a mandate (a UUID).
var mandateID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// routesMandates: the mandates of SDK plugins (app/sdkmandates.go): each
// person sees and revokes their own, the administration those of a plugin
// on the site.
func (s *Server) routesMandates() {
	// action: core.me.mandates.list
	s.handle("GET /api/v1/me/mandates", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.app.ListMandates(r.Context(), "", false)
	})
	// action: core.me.mandates.revoke
	s.handle("DELETE /api/v1/me/mandates/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id := r.PathValue("id")
		if !mandateID.MatchString(id) {
			return nil, apperr.NotFound("mandate")
		}
		return h.NoContent{}, s.app.RevokeMandate(r.Context(), id, false)
	})
	// action: core.plugins.sdk.mandates.list
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/mandates", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		return s.app.ListMandates(r.Context(), id, true)
	})
	// action: core.plugins.sdk.mandates.revoke
	s.handle("DELETE /api/v1/admin/mandates/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		id := r.PathValue("id")
		if !mandateID.MatchString(id) {
			return nil, apperr.NotFound("mandate")
		}
		return h.NoContent{}, s.app.RevokeMandate(r.Context(), id, true)
	})
}
