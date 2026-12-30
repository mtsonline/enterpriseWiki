package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/feedfetch"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/library"
	"github.com/mtsonline/enterprisewiki/internal/media"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, apperr.BadRequest("invalid id")
	}
	return id, nil
}

func qInt(r *http.Request, name string) int {
	n, _ := strconv.Atoi(r.URL.Query().Get(name))
	return max(n, 0)
}

// mediaMeta is the JSON part of an upload.
type mediaMeta struct {
	CategoryID  int64               `json:"category_id"`
	Title       string              `json:"title"`
	Alt         string              `json:"alt"`
	Description string              `json:"description"`
	Download    *bool               `json:"download"`
	Watermark   media.WatermarkSpec `json:"watermark"`
	ACL         []media.Rule        `json:"acl"`
	Note        string              `json:"note"`
	// ElementID attaches the new file to a page of the same category.
	ElementID *int64 `json:"element_id"`
}

// readUpload reads a multipart upload: an optional field "meta" (JSON)
// before the field "file"; fn receives the file.
func (s *Server) readUpload(w http.ResponseWriter, r *http.Request, fn func(meta mediaMeta, name string, body io.Reader) (any, error)) (any, error) {
	p := identity.From(r.Context())
	if p == nil {
		return nil, apperr.ErrUnauthorized
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.app.Files.MaxBytes()+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, apperr.BadRequest("expected multipart/form-data with the fields \"meta\" (JSON) and \"file\"")
	}
	var meta mediaMeta
	for {
		part, err := mr.NextPart()
		if err != nil {
			return nil, apperr.BadRequest("no field \"file\" in the upload")
		}
		switch part.FormName() {
		case "meta":
			dec := json.NewDecoder(io.LimitReader(part, 1<<20))
			dec.DisallowUnknownFields()
			err := dec.Decode(&meta)
			_ = part.Close()
			if err != nil {
				return nil, apperr.BadRequest("meta: %v", err)
			}
		case "file":
			res, err := fn(meta, part.FileName(), part)
			_ = part.Close()
			return res, err
		default:
			_ = part.Close()
		}
	}
}

func (s *Server) routesMedia() {
	m := func() *media.Service { return s.app.Media }

	// action: core.media.list
	s.handle("GET /api/v1/media", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		cat, _ := strconv.ParseInt(q.Get("category"), 10, 64)
		var usedBy int64
		if v := q.Get("used_by"); v != "" {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil || id <= 0 {
				return nil, apperr.BadRequest("invalid used_by")
			}
			// only for a page the caller may see (it says which files the page shows)
			if _, err := s.app.Content.ElementCategory(r.Context(), id, acl.View); err != nil {
				return nil, err
			}
			usedBy = id
		}
		return m().List(r.Context(), media.ListInput{CategoryID: cat, Recursive: q.Get("recursive") == "1", Query: q.Get("q"),
			Type: q.Get("type"), UsedBy: usedBy, Sort: q.Get("sort"), Limit: qInt(r, "limit"), Offset: qInt(r, "offset")})
	})
	// action: core.media.files
	s.handle("GET /api/v1/media/files", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		cat, _ := strconv.ParseInt(q.Get("category"), 10, 64)
		if len(q["source"]) > 20 {
			return nil, apperr.BadRequest("too many sources")
		}
		return s.app.Library.List(r.Context(), library.ListInput{Kinds: q["source"], CategoryID: cat, Recursive: q.Get("recursive") == "1",
			Query: q.Get("q"), Type: q.Get("type"), Sort: q.Get("sort"), Limit: qInt(r, "limit"), Offset: qInt(r, "offset")})
	})
	// action: core.media.sources (the sources of plugins for the filter of the list)
	s.handle("GET /api/v1/media/sources", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if identity.From(r.Context()).ID() <= 0 {
			return nil, apperr.ErrUnauthorized
		}
		return map[string]any{"sources": s.app.Library.Sources()}, nil
	})
	// A file an SDK plugin published to this site, as a download, for whom
	// the plugin names (FileSources.Visible); anybody else gets 404.
	// action: core.media.published
	h.RecordRoute("GET /api/v1/published-files/{id}")
	s.app.Mux.HandleFunc("GET /api/v1/published-files/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := pathID(r)
		if err != nil {
			h.WriteError(w, r, err)
			return
		}
		hash, err := s.app.PublishedFile(r.Context(), id)
		if err != nil {
			h.WriteError(w, r, err)
			return
		}
		f, err := s.app.Files.Get(r.Context(), hash)
		if err != nil {
			h.WriteError(w, r, apperr.NotFound("file"))
			return
		}
		s.app.Files.Serve(w, r, f, "", false)
	})
	// action: core.media.upload
	s.handle("POST /api/v1/media", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.readUpload(w, r, func(meta mediaMeta, name string, body io.Reader) (any, error) {
			if meta.CategoryID <= 0 {
				return nil, apperr.BadRequest("meta.category_id is required (send the field \"meta\" before \"file\")")
			}
			md, err := m().Upload(r.Context(), media.UploadInput{CategoryID: meta.CategoryID, Name: name, Title: meta.Title, Alt: meta.Alt,
				Description: meta.Description, Download: meta.Download, Watermark: meta.Watermark, ACL: meta.ACL, ElementID: meta.ElementID}, body)
			if err != nil {
				return nil, err
			}
			return h.Created{V: md}, nil
		})
	})
	// action: core.media.get
	s.handle("GET /api/v1/media/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return m().Get(r.Context(), id)
	})
	// action: core.media.update
	s.handle("PATCH /api/v1/media/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		var in media.UpdateInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return m().Update(r.Context(), id, in)
	})
	// action: core.media.delete
	s.handle("DELETE /api/v1/media/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, m().Delete(r.Context(), id)
	})
	// action: core.media.replace
	s.handle("POST /api/v1/media/{id}/file", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return s.readUpload(w, r, func(meta mediaMeta, _ string, body io.Reader) (any, error) {
			return m().Replace(r.Context(), id, body, meta.Note)
		})
	})
	// action: core.media.edit
	s.handle("POST /api/v1/media/{id}/edit", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			Ops  []media.Op `json:"ops"`
			Note string     `json:"note"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return m().EditImage(r.Context(), id, in.Ops, in.Note)
	})
	// action: core.media.versions
	s.handle("GET /api/v1/media/{id}/versions", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return m().Versions(r.Context(), id)
	})
	// action: core.media.versions_purge
	s.handle("DELETE /api/v1/media/{id}/versions", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return m().PurgeVersions(r.Context(), id)
	})
	// action: core.media.restore
	s.handle("POST /api/v1/media/{id}/versions/{v}/restore", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		v, err := strconv.Atoi(r.PathValue("v"))
		if err != nil || v <= 0 {
			return nil, apperr.BadRequest("invalid version")
		}
		return m().Restore(r.Context(), id, v)
	})
	// action: core.media.usage
	s.handle("GET /api/v1/media/{id}/usage", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return m().Usage(r.Context(), id)
	})
	// action: core.media.page_text
	s.handle("GET /api/v1/media/{id}/text", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		w.Header().Set("Cache-Control", "private, no-store")
		return m().PageText(r.Context(), id, qInt(r, "page"))
	})
	// action: core.media.acl
	s.handle("GET /api/v1/media/{id}/acl", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		return m().Rules(r.Context(), id)
	})

	deliver := func(download bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id, err := pathID(r)
			if err != nil {
				h.WriteError(w, r, err)
				return
			}
			d, err := m().Deliver(r.Context(), id, media.DeliverInput{Download: download, Version: qInt(r, "v"), Width: qInt(r, "w"), Page: qInt(r, "page"),
				Pages: r.URL.Query().Get("pages") == "1"})
			if err != nil {
				h.WriteError(w, r, err)
				return
			}
			if d.Data == nil && d.Pages > 0 { // PDF shown as page images
				w.Header().Set("Cache-Control", "private, no-store")
				h.Write(w, http.StatusOK, map[string]any{"pages": d.Pages, "view_only": d.ViewOnly})
				return
			}
			// restricted or personalised content is never cached
			cacheable := !d.ViewOnly && r.URL.Query().Get("v") == ""
			storage.ServeBytes(w, r, d.Data, d.Mime, d.Name, d.Inline, cacheable)
			if download {
				s.app.Downloads.Delivered(r, s.app.Kernel.Enabled, "medium", id)
			}
		}
	}
	// action: core.media.view
	h.RecordRoute("GET /api/v1/media/{id}/view")
	s.app.Mux.HandleFunc("GET /api/v1/media/{id}/view", deliver(false))
	// action: core.media.download
	h.RecordRoute("GET /api/v1/media/{id}/download")
	s.app.Mux.HandleFunc("GET /api/v1/media/{id}/download", deliver(true))
}

// fileAccess is what the caller may do with a stored file outside the
// media library (GET /api/v1/files/{hash} and its download).
type fileAccess struct {
	// ok: the caller may see the file
	ok bool
	// level: the lowest classification of the places the caller sees the
	// file from (confidential pictures are delivered with a watermark)
	level int
	// download: a place the caller sees allows taking the file away
	// (strictly confidential places only for who may manage there)
	download bool
}

// fileVisible decides whether GET /api/v1/files/{hash} may deliver a file
// (see fileAccessOf): seen, and at which classification.
func (s *Server) fileVisible(r *http.Request, hash string) (bool, int) {
	a := s.fileAccessOf(r, hash)
	return a.ok, a.level
}

// fileAccessOf decides what the caller may do with a stored file: settings
// assets and profile photos are public; otherwise the caller must be
// allowed to see a medium with this file, an element (any version, its
// preview picture) or a draft that shows it (file_refs, kept by triggers
// of the database), or must have uploaded it. Only places of elements and
// drafts allow a download through /api/v1/files/{hash}/download; media
// have their own (with their own settings).
func (s *Server) fileAccessOf(r *http.Request, hash string) fileAccess {
	ctx := r.Context()
	if !storage.ValidHash(hash) {
		return fileAccess{}
	}
	if s.app.Files.IsConfigAsset(hash) || s.profilePhoto(r, hash) {
		return fileAccess{ok: true}
	}
	if s.app.Media.HashVisible(ctx, hash) {
		return fileAccess{ok: true}
	}
	// settings of a medium itself (own permissions, view only, watermark)
	// come first: such files are only delivered through the media library,
	// never because a page embeds them or a category allows more
	if s.app.Media.HashRestricted(ctx, hash) {
		return fileAccess{}
	}
	// images of external feeds, kept by the wiki so that readers' browsers
	// never ask the feed's server (feedfetch/images.go): public like the feed
	if feedfetch.IsImage(ctx, s.app.DB, hash) {
		return fileAccess{ok: true}
	}
	p := identity.From(ctx)
	if p != nil && p.UserID > 0 { // own uploads (e.g. the editor preview before saving)
		var mine bool
		if s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM files WHERE hash=$1 AND created_by=$2)`, hash, p.UserID).Scan(&mine) == nil && mine {
			return fileAccess{ok: true, download: true}
		}
	}
	// acl: checked per place below (CanElement, VisibleDrafts)
	rows, err := s.app.DB.Query(ctx, `SELECT e.id, e.category_id, 0::bigint FROM file_refs r JOIN elements e ON e.id = r.element_id
			WHERE r.hash = $1 AND e.deleted_at IS NULL
		UNION ALL
		SELECT coalesce(d.element_id, 0), d.category_id, d.id FROM file_refs r JOIN element_drafts d ON d.id = r.draft_id WHERE r.hash = $1
		UNION ALL
		SELECT 0, 0, -t.id FROM file_refs r JOIN element_templates t ON t.id = r.template_id WHERE r.hash = $1
		LIMIT 200`, hash)
	if err != nil {
		return fileAccess{}
	}
	// draft: > 0 a draft, < 0 a template (its number negated)
	type place struct{ el, cat, draft int64 }
	var places []place
	var drafts, templates []int64
	for rows.Next() {
		var pl place
		if rows.Scan(&pl.el, &pl.cat, &pl.draft) == nil {
			places = append(places, pl)
			if pl.draft > 0 {
				drafts = append(drafts, pl.draft)
			} else if pl.draft < 0 {
				templates = append(templates, -pl.draft)
			}
		}
	}
	rows.Close()
	seenDrafts, err := s.app.Content.VisibleDrafts(ctx, drafts)
	if err != nil {
		return fileAccess{}
	}
	// a file of a template: for who may change the template (as the media
	// library lists it), downloaded as it is (templates have no classification)
	changeable, err := s.app.Content.ChangeableTemplates(ctx, templates)
	if err != nil {
		return fileAccess{}
	}
	// watermarked only when every place the caller sees it from asks for it
	a, marked := fileAccess{}, true
	for _, pl := range places {
		if pl.draft < 0 {
			if changeable[-pl.draft] {
				a.ok, a.download, marked = true, true, false
			}
			continue
		}
		if pl.draft > 0 && !seenDrafts[pl.draft] || pl.draft == 0 && !s.app.ACL.CanElement(ctx, p, pl.el, pl.cat, acl.View) {
			continue
		}
		a.ok = true
		wm, noDL := s.app.ACL.ElementFileProtection(ctx, pl.el, pl.cat)
		if !wm {
			marked = false
		}
		if !noDL || s.app.ACL.CanElement(ctx, p, pl.el, pl.cat, acl.Manage) {
			a.download = true
		}
	}
	if a.ok && marked {
		a.level = acl.Confidential
	}
	return a
}

// profilePhoto reports whether hash is a profile photo the caller may see
// (visibility chosen by the person within the administrators' rule).
func (s *Server) profilePhoto(r *http.Request, hash string) bool {
	if s.app.Auth.PhotoHashVisible(r.Context(), s.app.DB, hash) {
		return true
	}
	return !s.app.SeparateAccounts && s.app.Instance != nil && storage.ValidHash(hash) &&
		s.app.Auth.PhotoHashVisible(r.Context(), s.app.Instance.Shared, hash)
}
