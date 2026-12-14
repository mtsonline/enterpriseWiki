package server

import (
	"encoding/csv"
	"net/http"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/csvsafe"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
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
		kinds, err := s.app.PrivacyOverview(r.Context(), p.UserID, requestLanguage(r, p))
		if err != nil {
			return nil, err
		}
		return map[string]any{"kinds": kinds}, nil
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
