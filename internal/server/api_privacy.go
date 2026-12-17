package server

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/csvsafe"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// routesPrivacy registers the register of personal data (internal/privacy):
// what the wiki keeps about the signed-in person, and the record of
// processing activities for the administration.
func (s *Server) routesPrivacy() {
	// action: core.me.privacy (what the wiki keeps about me, by kind, with the number of my entries)
	s.handle("GET /api/v1/me/privacy", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requireUser(r)
		if err != nil {
			return nil, err
		}
		kinds, disabled, err := s.app.PrivacyOverview(r.Context(), p.UserID, requestLanguage(r, p))
		if err != nil {
			return nil, err
		}
		// disabled_sites: sites switched off whose data are counted too
		return map[string]any{"kinds": kinds, "disabled_sites": disabled}, nil
	})
	// action: core.me.privacy.export.request (ask for a copy of one's own data; built in the background)
	s.handle("POST /api/v1/me/privacy/exports", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requirePrivacyOwner(r)
		if err != nil {
			return nil, err
		}
		e, err := s.app.RequestPrivacyExport(r.Context(), p.UserID)
		if err != nil {
			return nil, err
		}
		return h.Accepted{V: e}, nil
	})
	// action: core.me.privacy.export.list (the copies of one's own data being built or ready)
	s.handle("GET /api/v1/me/privacy/exports", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requirePrivacyOwner(r)
		if err != nil {
			return nil, err
		}
		list, err := s.app.PrivacyExports(r.Context(), p.UserID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"exports": list, "days": app.PrivacyExportDays}, nil
	})
	// action: core.me.privacy.export.download (fetch a finished copy of one's own data, only by the person, until it expires)
	s.handle("GET /api/v1/me/privacy/exports/{id}/file", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requirePrivacyOwner(r)
		if err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			return nil, apperr.NotFound("copy of your data")
		}
		hash, err := s.app.PrivacyExportFile(r.Context(), p.UserID, id)
		if err != nil {
			return nil, err
		}
		f, err := s.app.Files.Get(r.Context(), hash)
		if err != nil {
			return nil, err
		}
		rd, err := s.app.Files.Open(hash)
		if err != nil {
			return nil, apperr.NotFound("copy of your data")
		}
		defer func() { _ = rd.Close() }()
		_ = audit.Log(r.Context(), s.app.DB, "privacy.export.download", "privacy_export", id, nil, nil)
		hd := w.Header()
		hd.Set("Content-Type", "application/zip")
		hd.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="personal-data-%d.zip"`, id))
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		// personal data: never kept by a browser or a proxy
		hd.Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "", f.CreatedAt, rd)
		return h.Handled{}, nil
	})
	// action: core.me.privacy.erase.request (ask for one's data to be deleted, with a reason; an administrator decides)
	s.handle("POST /api/v1/me/privacy/erase-requests", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requirePrivacyOwner(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		e, err := s.app.RequestErase(r.Context(), p.UserID, in.Reason)
		if err != nil {
			return nil, err
		}
		return h.Created{V: e}, nil
	})
	// action: core.me.privacy.erase.list (one's requests to delete one's data)
	s.handle("GET /api/v1/me/privacy/erase-requests", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requirePrivacyOwner(r)
		if err != nil {
			return nil, err
		}
		list, err := s.app.MyEraseRequests(r.Context(), p.UserID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"requests": list}, nil
	})
	// action: core.me.privacy.erase.withdraw (withdraw one's open request)
	s.handle("DELETE /api/v1/me/privacy/erase-requests/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requirePrivacyOwner(r)
		if err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.WithdrawErase(r.Context(), p.UserID, id)
	})
	// action: core.privacy.erase.list (the requests to delete data, for those who manage accounts)
	s.handle("GET /api/v1/admin/privacy/erase-requests", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		list, err := s.app.EraseRequests(r.Context(), r.URL.Query().Get("status"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"requests": list}, nil
	})
	eraseDecision := func(confirm bool) h.Handler {
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			if err := requireAdmin(r); err != nil {
				return nil, err
			}
			id, err := h.PathID(r, "id")
			if err != nil {
				return nil, err
			}
			var in struct {
				Note string `json:"note"`
			}
			// a confirmation may come without a body (the note is optional there)
			if r.ContentLength != 0 {
				if err := h.Decode(r, &in); err != nil {
					return nil, err
				}
			}
			p, _ := requireUser(r)
			return s.app.DecideErase(r.Context(), p.ID(), id, confirm, in.Note)
		}
	}
	// action: core.privacy.erase.confirm (confirm a request; the guided deletion carries it out)
	s.handle("POST /api/v1/admin/privacy/erase-requests/{id}/confirm", eraseDecision(true))
	// action: core.privacy.erase.reject (reject a request, with a reason for the person)
	s.handle("POST /api/v1/admin/privacy/erase-requests/{id}/reject", eraseDecision(false))
	// eraseChoices reads the kinds an administrator switched to delete
	// (?delete=kind,kind in the preview; choices in the body of the erasure)
	eraseChoices := func(list string) map[string]string {
		out := map[string]string{}
		for _, k := range strings.Split(list, ",") {
			if k = strings.TrimSpace(k); k != "" {
				out[k] = app.EraseDelete
			}
		}
		return out
	}
	// action: core.privacy.erase.preview (what the guided erasure of a person would do, on every site with the same accounts)
	s.handle("GET /api/v1/admin/privacy/erase/{user}/preview", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		uid, err := h.PathID(r, "user")
		if err != nil {
			return nil, err
		}
		p, _ := requireUser(r)
		return s.app.ErasePreview(r.Context(), uid, requestLanguage(r, p), eraseChoices(r.URL.Query().Get("delete")))
	})
	// action: core.privacy.erase.run (erase a person: their data on every site with the same accounts and the account, in one transaction)
	s.handle("POST /api/v1/admin/privacy/erase/{user}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		uid, err := h.PathID(r, "user")
		if err != nil {
			return nil, err
		}
		var in struct {
			Request int64  `json:"request"`
			Reason  string `json:"reason"`
			Delete  string `json:"delete"` // kinds switched to delete, comma separated
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.ErasePerson(r.Context(), uid, app.EraseInput{Request: in.Request, Reason: in.Reason, Choices: eraseChoices(in.Delete)})
	})
	// action: core.privacy.erase.plugins (what SDK plugins still erase of erased persons, and what they erased)
	s.handle("GET /api/v1/admin/privacy/erase-plugins", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		list, err := s.app.ErasePlugins(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"plugins": list}, nil
	})
	// action: core.privacy.register (the record of processing activities: every kind of personal data, as JSON or CSV)
	s.handle("GET /api/v1/admin/privacy", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		lang := r.URL.Query().Get("lang")
		if lang == "" {
			lang = apperr.RequestLanguage(r)
		}
		if len(lang) > 35 {
			return nil, apperr.BadRequest("lang: a language tag")
		}
		kinds := s.app.PrivacyRegister(r.Context(), lang)
		switch r.URL.Query().Get("format") {
		case "", "json":
			return map[string]any{"kinds": kinds}, nil
		case "csv":
		default:
			return nil, apperr.BadRequest("format is json or csv")
		}
		_ = audit.Log(r.Context(), s.app.DB, "privacy.register.export", "privacy", 0, nil, map[string]any{"lang": lang})
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="personal-data.csv"`)
		_, _ = w.Write([]byte("\xef\xbb\xbf")) // BOM for spreadsheet programs
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"key", "plugin", "enabled", "name", "what", "purpose", "basis", "retention", "recipients", "columns"})
		for _, k := range kinds {
			enabled := "no"
			if k.Enabled {
				enabled = "yes"
			}
			// the texts can be edited as translations: never formulas
			_ = cw.Write(csvsafe.Row([]string{k.Key, k.Plugin, enabled, k.Texts.Name, k.Texts.What, k.Texts.Purpose, k.Texts.Basis, k.Texts.Retention, k.Texts.Recipients, strings.Join(k.Columns, " ")}))
		}
		cw.Flush()
		return h.Handled{}, nil
	})
}

// requirePrivacyOwner admits the person themselves for their copies of
// their data: signed in as the person (a session, or the command line with
// --as), never with a key (an API, feed, office or plugin key): a copy
// holds everything about the account (security review N15, R1).
func requirePrivacyOwner(r *http.Request) (*identity.Principal, error) {
	p, err := requireUser(r)
	if err != nil {
		return nil, err
	}
	if p.ViaKey() {
		return nil, apperr.ErrForbidden
	}
	if p.UserID == 0 {
		return nil, apperr.BadRequest("a copy of personal data is for a person: on the command line give --as USER")
	}
	return p, nil
}
