package server

// The full import (plan-import-technik.md): upload an import file in
// parts or name one on the server, see the report of its dry run, check
// it again, delete it. The work is in internal/app (imports.go) and
// internal/importer.

import (
	"net/http"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

func init() {
	// a part of an import file is streamed to its file
	limits.RouteBody("PUT /api/v1/admin/imports/{id}/data", limits.ImportChunkMB)
}

func (s *Server) routesImports() {
	// action: core.import.list (the import files with the state of their check)
	s.handle("GET /api/v1/admin/imports", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.app.ImportRuns(r.Context())
	})
	// action: core.import.upload (begin the upload of an import file)
	s.handle("POST /api/v1/admin/imports", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Name   string `json:"name"`
			Bytes  int64  `json:"bytes"`
			SHA256 string `json:"sha256"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		run, err := s.app.StartImportUpload(r.Context(), in.Name, in.Bytes, in.SHA256)
		if err != nil {
			return nil, err
		}
		return h.Created{V: run}, nil
	})
	// action: core.import.upload.part (the next part of an import file)
	s.handle("PUT /api/v1/admin/imports/{id}/data", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		if err != nil || offset < 0 {
			return nil, apperr.BadRequest("give the position of the part (offset)")
		}
		return s.app.PutImportPart(r.Context(), id, offset, r.Body)
	})
	// action: core.import.path (check an import file below import.dir of config.yaml)
	s.handle("POST /api/v1/admin/imports/path", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		run, err := s.app.ImportFromPath(r.Context(), in.Path, in.SHA256)
		if err != nil {
			return nil, err
		}
		return h.Created{V: run}, nil
	})
	// action: core.import.get (an import file with the report of its check)
	s.handle("GET /api/v1/admin/imports/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return s.app.ImportRun(r.Context(), id)
	})
	// action: core.import.check (check an import file again)
	s.handle("POST /api/v1/admin/imports/{id}/check", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return s.app.RecheckImportRun(r.Context(), id)
	})
	// action: core.import.answers (the answers to the questions of an import file)
	s.handle("PUT /api/v1/admin/imports/{id}/answers", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		var in app.ImportAnswers
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.SetImportAnswers(r.Context(), id, in)
	})
	// action: core.import.test (a test run: every check of the writing, nothing written)
	s.handle("POST /api/v1/admin/imports/{id}/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return s.app.StartImportTest(r.Context(), id)
	})
	// action: core.import.write (write the import after its test run)
	s.handle("POST /api/v1/admin/imports/{id}/write", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return s.app.StartImportWrite(r.Context(), id)
	})
	// action: core.import.delete (delete an import file and its report)
	s.handle("DELETE /api/v1/admin/imports/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.DeleteImportRun(r.Context(), id)
	})
	// action: core.import.old_ids (the old identifiers kept by source system)
	s.handle("GET /api/v1/admin/imports/old-ids", func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := s.app.OldIDs(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"systems": list}, nil
	})
	// action: core.import.old_ids.delete (delete the old identifiers of a source system)
	s.handle("DELETE /api/v1/admin/imports/old-ids/{system}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		n, err := s.app.DeleteOldIDs(r.Context(), r.PathValue("system"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"deleted": n}, nil
	})
	// action: core.import.importers (the importers of SDK plugins)
	s.handle("GET /api/v1/admin/imports/importers", func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := s.app.Importers(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"importers": list}, nil
	})
	// action: core.import.importer (the form of an importer and what it covers)
	s.handle("GET /api/v1/admin/imports/importers/{plugin}/{name}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.app.DescribeImporter(r.Context(), r.PathValue("plugin"), r.PathValue("name"))
	})
	// action: core.import.from_plugin (an importer of a plugin delivers an import file)
	s.handle("POST /api/v1/admin/imports/importers/{plugin}/{name}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Answers map[string]string `json:"answers"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		run, err := s.app.StartPluginImport(r.Context(), r.PathValue("plugin"), r.PathValue("name"), in.Answers)
		if err != nil {
			return nil, err
		}
		return h.Created{V: run}, nil
	})
	// action: core.import.names (names of the source without an account, with what carries them)
	s.handle("GET /api/v1/admin/imports/names", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		list, more, err := s.app.ImportNames(r.Context(), q.Get("q"), q.Get("after"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"names": list, "more": more}, nil
	})
	// action: core.import.names.assign (assign a name of the source to an account)
	s.handle("POST /api/v1/admin/imports/names/assign", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Name   string `json:"name"`
			UserID int64  `json:"user_id"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.AssignImportName(r.Context(), in.Name, in.UserID)
	})
	// action: core.import.names.assigned (the names assigned to accounts, the newest first)
	s.handle("GET /api/v1/admin/imports/names/assigned", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		var before int64
		if v := q.Get("before"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n <= 0 {
				return nil, apperr.BadRequest("invalid position (before)")
			}
			before = n
		}
		list, more, err := s.app.ImportNameAssignments(r.Context(), q.Get("q"), before)
		if err != nil {
			return nil, err
		}
		return map[string]any{"assignments": list, "more": more}, nil
	})
	// action: core.import.names.unassign (take an assignment of a name back)
	s.handle("DELETE /api/v1/admin/imports/names/assigned/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		counts, err := s.app.UnassignImportName(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"counts": counts}, nil
	})
	// action: core.import.undo_preview (what undoing a written import removes, or what changed after it)
	s.handle("GET /api/v1/admin/imports/{id}/undo", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return s.app.ImportUndoPreview(r.Context(), id)
	})
	// action: core.import.undo (undo a written import that was not edited)
	s.handle("POST /api/v1/admin/imports/{id}/undo", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return s.app.UndoImport(r.Context(), id)
	})
	// GET /api/v1/admin/imports/{id}/report?format=csv|pdf&lang= – the report to download
	// action: core.import.report
	h.RecordRoute("GET /api/v1/admin/imports/{id}/report")
	s.app.Mux.HandleFunc("GET /api/v1/admin/imports/{id}/report", func(w http.ResponseWriter, r *http.Request) {
		id, err := pathID(r)
		if err != nil {
			h.WriteError(w, r, err)
			return
		}
		f, err := s.app.ImportReport(r.Context(), id, r.URL.Query().Get("format"), r.URL.Query().Get("lang"))
		if err != nil {
			h.WriteError(w, r, err)
			return
		}
		// a file to download (attachment, nosniff, its own CSP, not kept)
		storage.ServeBytes(w, r, f.Data, f.ContentType, f.Name, false, false)
	})
}
