package server

import (
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/auth"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesUserFields registers the fields of user accounts: their list for
// everyone signed in (forms, placeholders) and their administration
// (core.users.manage; deleting for good also needs a recent sign-in).
func (s *Server) routesUserFields() {
	// GET /api/v1/user-fields – the fields that are not archived
	// action: core.user_fields.list
	s.handle("GET /api/v1/user-fields", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		return s.app.Auth.UserFields(r.Context(), false)
	})
	// GET /api/v1/admin/user-fields – all fields, the archived ones too
	// action: core.user_fields.admin.list
	s.handle("GET /api/v1/admin/user-fields", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return s.app.Auth.UserFields(r.Context(), true)
	})
	// action: core.user_fields.add
	s.handle("POST /api/v1/admin/user-fields", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in auth.UserField
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		f, err := s.app.Auth.AddUserField(r.Context(), in)
		return h.Created{V: f}, err
	})
	// action: core.user_fields.set
	s.handle("PUT /api/v1/admin/user-fields/{key}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in auth.UserField
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Auth.SetUserField(r.Context(), r.PathValue("key"), in)
	})
	// POST /api/v1/admin/user-fields/{key}/archive – hidden everywhere, values kept
	// action: core.user_fields.archive
	s.handle("POST /api/v1/admin/user-fields/{key}/archive", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Auth.ArchiveUserField(r.Context(), r.PathValue("key"), false)
	})
	// action: core.user_fields.restore
	s.handle("POST /api/v1/admin/user-fields/{key}/restore", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Auth.ArchiveUserField(r.Context(), r.PathValue("key"), true)
	})
	// DELETE /api/v1/admin/user-fields/{key} – an archived field and its
	// values in every account, for good (recent sign-in)
	// action: core.user_fields.purge
	s.handle("DELETE /api/v1/admin/user-fields/{key}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		n, err := s.app.Auth.PurgeUserField(r.Context(), r.PathValue("key"))
		return map[string]any{"accounts": n}, err
	})
}
