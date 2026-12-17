package server

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesExports serves the exports of pages in formats of SDK plugins
// (internal/app/sdkexports.go): the formats, asking for an export, one's
// own exports and fetching one, only by the person who asked for it.
func (s *Server) routesExports() {
	// action: core.exports.formats (the formats SDK plugins export pages in)
	s.handle("GET /api/v1/exports/formats", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		return map[string]any{"formats": s.app.ExportFormats()}, nil
	})
	// action: core.exports.create (export pages or categories one may see in a format of an SDK plugin)
	s.handle("POST /api/v1/exports", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		var in app.ExportInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		e, err := s.app.RequestExport(r.Context(), in)
		if err != nil {
			return nil, err
		}
		return h.Accepted{V: e}, nil
	})
	// action: core.me.exports.list (one's own exports, being built or ready)
	s.handle("GET /api/v1/me/exports", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requireUser(r)
		if err != nil {
			return nil, err
		}
		list, err := s.app.Exports(r.Context(), p.UserID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"exports": list, "days": app.ExportDays}, nil
	})
	// action: core.me.exports.download (fetch a finished export, only by the person, until it expires)
	s.handle("GET /api/v1/me/exports/{id}/file", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requireUser(r)
		if err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			return nil, apperr.NotFound("export")
		}
		ef, err := s.app.ExportFile(r.Context(), p.UserID, id)
		if err != nil {
			return nil, err
		}
		f, err := s.app.Files.Get(r.Context(), ef.Hash)
		if err != nil {
			return nil, err
		}
		rd, err := s.app.Files.Open(ef.Hash)
		if err != nil {
			return nil, apperr.NotFound("export")
		}
		defer func() { _ = rd.Close() }()
		_ = audit.Log(r.Context(), s.app.DB, "plugin.export.download", "plugin_export", id, nil, nil)
		hd := w.Header()
		// the type the plugin named, always as a download: never shown in
		// the wiki's origin, never run
		hd.Set("Content-Type", ef.ContentType)
		hd.Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, ef.Name))
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		hd.Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "", f.CreatedAt, rd)
		return h.Handled{}, nil
	})
}
