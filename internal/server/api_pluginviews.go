package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/feed"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/remoteui"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

// routesPluginViews serves the views of SDK plugins
// (internal/app/sdkviews.go, sdkremoteui.go): the list a person may open,
// one checked view, the frame of a view of way 2 and the check of a tree
// its script drew.
func (s *Server) routesPluginViews() {
	// action: core.plugins.sdk.views.list (the views of SDK plugins the person may open)
	s.handle("GET /api/v1/plugins/views", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		return map[string]any{"views": s.app.PluginViews(r.Context())}, nil
	})
	// action: core.plugins.sdk.views.get (one view of an SDK plugin, checked, with the actions it names; a public view for guests too)
	s.handle("GET /api/v1/plugins/views/{id}/{view}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			// a guest: only a public view (the view of a live block for
			// everyone), counted per address
			if !s.app.PublicView(r.PathValue("id"), r.PathValue("view")) {
				return nil, err
			}
			if err := s.publicViewLimit(w, r); err != nil {
				return nil, err
			}
		}
		q := r.URL.Query()
		return s.app.PluginView(r.Context(), r.PathValue("id"), r.PathValue("view"), q.Get("lang"), q.Get("params"))
	})
	// action: core.plugins.sdk.macros.settings (check the settings a block's own dialog ended with; returns them as the page keeps them)
	s.handle("POST /api/v1/plugins/macros/{id}/{macro}/settings", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var in struct {
			Values map[string]any `json:"values"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if in.Values == nil {
			return nil, apperr.BadRequest("values is required (an object)")
		}
		params, err := s.app.CheckMacroSettings(r.PathValue("id"), r.PathValue("macro"), in.Values)
		if err != nil {
			return nil, err
		}
		return map[string]any{"params": params}, nil
	})
	// action: core.plugins.sdk.fileviews.list (the views of SDK plugins for one file of the media library)
	s.handle("GET /api/v1/media/{id}/views", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		list, err := s.app.FileViews(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"views": list}, nil
	})
	// action: core.plugins.sdk.fileviews.get (one view of an SDK plugin for a file, checked)
	s.handle("GET /api/v1/media/{id}/views/{plugin}/{handler}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.FileView(r.Context(), id, r.PathValue("plugin"), r.PathValue("handler"), r.URL.Query().Get("lang"))
	})
	// action: core.plugins.sdk.views.check (check a tree the script of a view of way 2 drew)
	s.handle("POST /api/v1/plugins/views/{id}/{view}/check", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		max := limits.Bytes(s.app.Config.Get(), limits.SDKViewKB)
		r.Body = http.MaxBytesReader(w, r.Body, max+1024)
		var in struct {
			Tree json.RawMessage `json:"tree"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.CheckRemoteTree(r.Context(), r.PathValue("id"), r.PathValue("view"), in.Tree)
	})
	// Pictures for the canvas of a view of way 3 (internal/app/sdkcanvasimages.go):
	// the page asks for them with the person's session on behalf of the
	// script and hands them to its worker, which has no network.
	canvasImage := func(get func(r *http.Request) (sdkplugins.UIImage, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if _, err := requireUser(r); err != nil {
				h.WriteError(w, r, err)
				return
			}
			img, err := get(r)
			if err != nil {
				h.WriteError(w, r, err)
				return
			}
			storage.ServeBytes(w, r, img.Data, img.Mime, "picture", true, false)
		}
	}
	// action: core.plugins.sdk.views.image (a picture of the plugin's package for the canvas of a view)
	h.RecordRoute("GET /api/v1/plugins/views/{id}/{view}/images/{name}")
	s.app.Mux.HandleFunc("GET /api/v1/plugins/views/{id}/{view}/images/{name}", canvasImage(func(r *http.Request) (sdkplugins.UIImage, error) {
		return s.app.CanvasImage(r.Context(), r.PathValue("id"), r.PathValue("view"), r.PathValue("name"))
	}))
	// action: core.plugins.sdk.views.media (a picture of the media library for the canvas of a view; grant media.read)
	h.RecordRoute("GET /api/v1/plugins/views/{id}/{view}/media/{media}")
	s.app.Mux.HandleFunc("GET /api/v1/plugins/views/{id}/{view}/media/{media}", canvasImage(func(r *http.Request) (sdkplugins.UIImage, error) {
		id, err := h.PathID(r, "media")
		if err != nil {
			return sdkplugins.UIImage{}, err
		}
		return s.app.CanvasMedia(r.Context(), r.PathValue("id"), r.PathValue("view"), id)
	}))
	// A file of a plugin's own file area (files@1) through an address of
	// Files.FileLink: only for the person and site it was made for, only
	// for the plugin that made it and only while the content is the same
	// (internal/app/sdkfiles.go). The canvas of a view draws it as
	// "file:<token>" (web/src/core/remoteview.ts).
	// action: core.plugins.sdk.files.link
	h.RecordRoute("GET /api/v1/plugins/files/{id}/{token}")
	s.app.Mux.HandleFunc("GET /api/v1/plugins/files/{id}/{token}", func(w http.ResponseWriter, r *http.Request) {
		p, err := requireUser(r)
		if err != nil {
			h.WriteError(w, r, err)
			return
		}
		if s.app.Instance == nil {
			h.WriteError(w, r, apperr.NotFound("file"))
			return
		}
		l, content, err := s.app.Instance.OpenSDKFileLink(r.Context(), r.PathValue("id"), r.PathValue("token"), s.app.Site, p.ID())
		if err != nil {
			h.WriteError(w, r, err)
			return
		}
		defer content.Close()
		storage.ServeContent(w, r, content, l.File, "", !l.Download, "private, no-store")
	})
	// The frame of a view of way 2: no session (the frame is sandboxed and
	// sends no cookies); the sealed token in the address stands for the
	// person and is taken once. Its own strict CSP (remoteui.CSP).
	// action: core.plugins.sdk.views.frame
	h.RecordRoute("GET /api/v1/plugins/frames/{token}")
	s.app.Mux.HandleFunc("GET /api/v1/plugins/frames/{token}", func(w http.ResponseWriter, r *http.Request) {
		n := make([]byte, 18)
		if _, err := rand.Read(n); err != nil {
			h.WriteError(w, r, err)
			return
		}
		nonce := base64.RawURLEncoding.EncodeToString(n)
		origin, ok := originOf(feed.BaseURL(s.app.Config.Get().Server.BaseURL, r))
		if !ok {
			h.WriteError(w, r, apperr.NotFound("frame"))
			return
		}
		page, err := s.app.RemoteFrame(r.Context(), r.PathValue("token"), origin, nonce)
		if err != nil {
			h.WriteError(w, r, err)
			return
		}
		hd := w.Header()
		hd.Set("Content-Security-Policy", remoteui.CSP(nonce))
		hd.Set("Content-Type", "text/html; charset=utf-8")
		hd.Set("Cache-Control", "no-store")
		hd.Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write(page)
	})
}

// originOf is the origin (scheme, host and port) of a base address: the
// only one the go-between of a frame talks to.
func originOf(base string) (string, bool) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", false
	}
	return u.Scheme + "://" + u.Host, true
}
