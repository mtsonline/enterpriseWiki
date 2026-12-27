package server

import (
	"cmp"
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/media"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

// routesFiles registers uploading files and delivering them (profile
// photos, pictures of pages; with a watermark where the settings ask for it).
func (s *Server) routesFiles() {
	// action: core.files.upload
	s.handle("POST /api/v1/files", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p := identity.From(r.Context())
		if p == nil {
			return nil, apperr.ErrUnauthorized
		}
		if p.Via == "apikey" && p.KeyPerms&(2|4) == 0 {
			return nil, apperr.ErrForbidden
		}
		r.Body = http.MaxBytesReader(w, r.Body, s.app.Files.MaxBytes()+1<<20)
		mr, err := r.MultipartReader()
		if err != nil {
			return nil, apperr.BadRequest("expected multipart/form-data with a field \"file\"")
		}
		for {
			part, err := mr.NextPart()
			if err != nil {
				return nil, apperr.BadRequest("no field \"file\" in the upload")
			}
			if part.FormName() != "file" {
				_ = part.Close()
				continue
			}
			f, err := s.app.Files.Put(r.Context(), part, part.FileName())
			_ = part.Close()
			if err != nil {
				return nil, err
			}
			if err := audit.Log(r.Context(), s.app.DB, "file.upload", "file", 0, nil, map[string]any{"hash": f.Hash, "name": f.Name, "size": f.Size, "mime": f.Mime}); err != nil {
				return nil, err
			}
			return h.Created{V: f}, nil
		}
	})
	// Images by hash: only settings assets, profile photos, files of media
	// the caller may see and images embedded in elements the caller may see
	// (content from before the media library) or set as their preview image
	// (link previews, feeds). Other file types are only
	// delivered through their medium or element (permission checked).
	// action: core.files.get
	h.RecordRoute("GET /api/v1/files/{hash}")
	s.app.Mux.HandleFunc("GET /api/v1/files/{hash}", func(w http.ResponseWriter, r *http.Request) {
		store := s.app.Files
		f, err := store.Get(r.Context(), r.PathValue("hash"))
		if err != nil && s.app.Instance != nil && !s.app.SeparateAccounts && s.sharedProfilePhoto(r.Context(), r.PathValue("hash")) {
			// profile photos belong to the shared user account: they may
			// have been uploaded on another site with shared accounts. Only
			// these images are looked up elsewhere - never other files of
			// another site.
			for _, o := range s.app.Instance.Sites() {
				if o == s.app || o.SeparateAccounts {
					continue
				}
				if of, oerr := o.Files.Get(r.Context(), r.PathValue("hash")); oerr == nil {
					store, f, err = o.Files, of, nil
					break
				}
			}
		}
		if err != nil || !strings.HasPrefix(f.Mime, "image/") || strings.Contains(f.Mime, "svg") {
			h.WriteError(w, r, apperr.NotFound("image"))
			return
		}
		ok, level := s.fileVisible(r, f.Hash)
		if !ok {
			h.WriteError(w, r, apperr.NotFound("image"))
			return
		}
		if level >= acl.Confidential {
			// only seen in confidential content: with the viewer's name and the time
			s.serveMarked(w, r, store, f)
			return
		}
		store.Serve(w, r, f, "", true)
	})
	// Any stored file, always as a download, for whoever sees a page or a
	// draft that shows it (the block "file", files of drafts of the full
	// import) or uploaded it; a strictly confidential place allows it only
	// to who may manage there. Files of the media library are delivered by
	// their medium, with its own settings.
	// action: core.files.download
	h.RecordRoute("GET /api/v1/files/{hash}/download")
	s.app.Mux.HandleFunc("GET /api/v1/files/{hash}/download", func(w http.ResponseWriter, r *http.Request) {
		hash := r.PathValue("hash")
		a := s.fileAccessOf(r, hash)
		if !a.ok {
			h.WriteError(w, r, apperr.NotFound("file"))
			return
		}
		if !a.download {
			h.WriteError(w, r, apperr.Forbidden("this file can only be viewed here, not downloaded"))
			return
		}
		f, err := s.app.Files.Get(r.Context(), hash)
		if err != nil {
			h.WriteError(w, r, apperr.NotFound("file"))
			return
		}
		s.app.Files.Serve(w, r, f, "", false)
	})
}

// routesFilePreviews serves the preview pictures SDK plugins made of files
// the wiki cannot show itself (internal/app/sdkpreviews.go): with the
// rights of the file (fileVisible), never more, and with the viewer's name
// and the time where the file is seen in confidential content.
func (s *Server) routesFilePreviews() {
	// action: core.files.preview_info
	s.handle("GET /api/v1/files/{hash}/preview-info", func(w http.ResponseWriter, r *http.Request) (any, error) {
		hash := r.PathValue("hash")
		if !storage.ValidHash(hash) {
			return nil, apperr.NotFound("preview")
		}
		if ok, _ := s.fileVisible(r, hash); !ok {
			return nil, apperr.NotFound("preview")
		}
		p, ok := s.app.FilePreviewOf(r.Context(), hash, false)
		if !ok {
			return nil, apperr.NotFound("preview")
		}
		return map[string]any{"plugin": p.Plugin, "plugin_name": p.Name, "width": p.Width, "height": p.Height, "pages": p.Pages,
			"src": "/api/v1/files/" + hash + "/preview"}, nil
	})
	// action: core.files.preview
	h.RecordRoute("GET /api/v1/files/{hash}/preview")
	s.app.Mux.HandleFunc("GET /api/v1/files/{hash}/preview", func(w http.ResponseWriter, r *http.Request) {
		hash := r.PathValue("hash")
		ok, level := false, 0
		if storage.ValidHash(hash) {
			ok, level = s.fileVisible(r, hash)
		}
		var p *app.FilePreview
		if ok {
			p, ok = s.app.FilePreviewOf(r.Context(), hash, true)
		}
		if !ok {
			h.WriteError(w, r, apperr.NotFound("preview"))
			return
		}
		if level >= acl.Confidential {
			s.writeMarked(w, r, p.Picture)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		_, _ = w.Write(p.Picture)
	})
}

// sharedProfilePhoto reports whether hash is the profile photo of a shared
// (instance) account.
func (s *Server) sharedProfilePhoto(ctx context.Context, hash string) bool {
	if !storage.ValidHash(hash) {
		return false
	}
	var ok bool
	err := s.app.Instance.Shared.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE profile->>'photo' = $1)`, hash).Scan(&ok)
	return err == nil && ok
}

// serveMarked delivers a picture with the name of the viewer and the time.
func (s *Server) serveMarked(w http.ResponseWriter, r *http.Request, store *storage.Store, f *storage.File) {
	rd, err := store.Open(f.Hash)
	if err != nil {
		h.WriteError(w, r, apperr.NotFound("image"))
		return
	}
	data, err := io.ReadAll(io.LimitReader(rd, 64<<20))
	_ = rd.Close()
	if err != nil {
		h.WriteError(w, r, err)
		return
	}
	s.writeMarked(w, r, data)
}

// writeMarked writes the picture data with the name of the viewer and the
// time on it.
func (s *Server) writeMarked(w http.ResponseWriter, r *http.Request, data []byte) {
	img, format, err := media.Decode(data)
	if err != nil {
		h.WriteError(w, r, apperr.NotFound("image"))
		return
	}
	name := "?"
	if p := identity.From(r.Context()); p != nil {
		name = cmp.Or(p.DisplayName, p.Username, name)
	}
	if img, err = media.Watermark(img, []string{name, time.Now().Format("2006-01-02 15:04")}); err != nil {
		h.WriteError(w, r, err)
		return
	}
	out, mime, err := media.Encode(img, format)
	if err != nil {
		h.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(out)
}
