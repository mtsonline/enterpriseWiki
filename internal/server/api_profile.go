package server

import (
	"net/http"

	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesProfile registers the profile (business card) of people: the own,
// the person page and the administration of a user's profile.
func (s *Server) routesProfile() {
	// ---------------------------------------------------------------- profile (business card)
	// action: core.me.profile.show
	s.handle("GET /api/v1/me/profile", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requireUser(r)
		if err != nil {
			return nil, err
		}
		return s.profileAnswer(r, p.ID())
	})
	// GET /api/v1/people/{id} – what the caller may see of a person
	// (business card, e-mail address only if allowed)
	// action: core.people.get
	s.handle("GET /api/v1/people/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Auth.Person(r.Context(), id)
	})
	// action: core.me.profile.set
	s.handle("PUT /api/v1/me/profile", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requireUser(r)
		if err != nil {
			return nil, err
		}
		var in map[string]string
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Auth.SetProfile(r.Context(), p.ID(), in)
	})
	// action: core.users.profile.show
	s.handle("GET /api/v1/admin/users/{id}/profile", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.profileAnswer(r, id)
	})
	// action: core.users.profile.set
	s.handle("PUT /api/v1/admin/users/{id}/profile", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in map[string]string
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Auth.SetProfile(r.Context(), id, in)
	})
}

// profileAnswer is the profile of a user for its form: the values, the
// user fields that are not archived, which of them a sign-in provider set
// (locked), and the rules for the photo and the e-mail address.
func (s *Server) profileAnswer(r *http.Request, uid int64) (any, error) {
	prof, err := s.app.Auth.Profile(r.Context(), uid)
	if err != nil {
		return nil, err
	}
	fields, err := s.app.Auth.UserFields(r.Context(), false)
	if err != nil {
		return nil, err
	}
	sources, err := s.app.Auth.FieldSources(r.Context(), uid)
	if err != nil {
		return nil, err
	}
	return map[string]any{"profile": prof, "fields": fields, "sources": sources,
		"photo_policy": s.app.Auth.PhotoPolicy(), "email_policy": s.app.Auth.EmailPolicy()}, nil
}
