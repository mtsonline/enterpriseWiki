package server

import (
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/content"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesElementRights: own rights of an element (rules, which replace those
// of its category, and classification); see content.GetElementACL.
func (s *Server) routesElementRights() {
	// action: core.elements.acl.get
	s.handle("GET /api/v1/elements/{id}/acl", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.GetElementACL(r.Context(), id)
	})
	// action: core.elements.acl.set
	s.handle("PUT /api/v1/elements/{id}/acl", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.ElementRightsInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.SetElementRights(r.Context(), id, in)
	})
	// action: core.elements.acl.adopt
	s.handle("POST /api/v1/elements/{id}/acl/adopt", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.AdoptElementRules(r.Context(), id)
	})
	// action: core.elements.acl.add
	s.handle("POST /api/v1/elements/{id}/acl", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.ElementRuleInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.subjectByName(r.Context(), in.SubjectType, &in.SubjectID, in.SubjectName); err != nil {
			return nil, err
		}
		rule, err := s.app.Content.AddElementRule(r.Context(), id, in)
		return h.Created{V: rule}, err
	})
	// POST /api/v1/element-acl/{id}/transfer: as /api/v1/acl/{id}/transfer
	// for a rule of a page
	// action: core.elements.acl.transfer
	s.handle("POST /api/v1/element-acl/{id}/transfer", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var to content.Subject
		if err := h.Decode(r, &to); err != nil {
			return nil, err
		}
		if err := s.subjectByName(r.Context(), to.SubjectType, &to.SubjectID, to.SubjectName); err != nil {
			return nil, err
		}
		return s.app.Content.TransferElementRule(r.Context(), id, to)
	})
	// action: core.elements.acl.update
	s.handle("PUT /api/v1/element-acl/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.ElementRuleInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.UpdateElementRule(r.Context(), id, in)
	})
	// action: core.elements.acl.remove
	s.handle("DELETE /api/v1/element-acl/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Content.DeleteElementRule(r.Context(), id)
	})
}
