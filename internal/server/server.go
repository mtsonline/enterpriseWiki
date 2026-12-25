// Package server exposes the REST API (/api/v1) and serves the embedded
// frontend. The frontend uses exactly the same API as external clients.
package server

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/collab"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/content"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/pluginmgr"
	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// Server is the HTTP server.
type Server struct {
	app     *app.App
	log     *slog.Logger
	web     fs.FS
	plugins *pluginmgr.Manager
	handler http.Handler
	started time.Time
	legacy  legacyRefs // file hashes in element content (GET /api/v1/files)
	// live editing: the relay and its end (Close: shutdown)
	collab      *collab.Hub
	collabDone  context.Context
	closeLive   context.CancelFunc
	limits      *limiter // requests per account or address (S-04)
	inbound     *limiter // requests per inbound endpoint of an SDK plugin (api_sdkinbound.go)
	publicForms *limiter // public forms and confirmation pages of SDK plugins (api_sdkpublicforms.go)
	// consentOK: people known to have accepted a version of the privacy
	// policy ("user/version"); only positive answers, they do not change
	consentOK sync.Map
	forwards  untrustedForwards
}

// New creates the server. web contains the built frontend (may be nil).
func New(a *app.App, web fs.FS, pm *pluginmgr.Manager) *Server {
	s := &Server{app: a, log: a.Log, web: web, plugins: pm, started: time.Now(), collab: newHub(a), limits: newRateLimiter(), inbound: newRateLimiter(), publicForms: newRateLimiter()}
	s.collabDone, s.closeLive = context.WithCancel(context.Background())
	// the places a file is embedded change with the pages: the cache of
	// GET /api/v1/files must not hand out a file of a page that was moved
	// or deleted, nor refuse one that was just embedded
	a.Content.OnChange(func(context.Context, string, string, int64) { s.legacy.clear() })
	s.routes()
	a.Mux.HandleFunc("/", s.serveFrontend)
	s.handler = s.wrap(a.Mux)
	return s
}

// Close ends the long-lived connections (live editing); http.Server.Shutdown
// does not wait for them.
func (s *Server) Close() { s.closeLive() }

// Handler returns the root handler.
func (s *Server) Handler() http.Handler { return s.handler }

// Run serves until ctx is cancelled, then shuts down gracefully.
func (s *Server) Run(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.app.Config.Get().Server.Listen,
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}
	errc := make(chan error, 1)
	safe.Go(s.log, "page cache", func() { s.app.Cache.Poll(ctx) })
	// the HTTP server recovers the panics of its handlers itself
	safe.GoErr(s.log, "HTTP server", errc, func() error {
		s.log.Info("listening", "addr", srv.Addr)
		return srv.ListenAndServe()
	})
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s.log.Info("shutting down")
	s.Close()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// appRedirects lead the usual addresses of other systems to the pages of
// the interface under /app (decision of the project owner, 02.12.2026).
// They stay reserved (content.Reserved); /app/logout asks before it signs
// out, so a link from elsewhere never signs anybody out.
var appRedirects = map[string]string{
	"admin":  "/" + content.AppPrefix + "/admin",
	"login":  "/" + content.AppPrefix + "/login",
	"logout": "/" + content.AppPrefix + "/logout",
}

// serveFrontend serves static files and falls back to index.html for SPA routes.
func (s *Server) serveFrontend(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		h.WriteError(w, r, apperr.New(http.StatusNotFound, "not_found", "no such endpoint"))
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.web == nil {
		http.Error(w, "frontend not built (run scripts/build.sh)", http.StatusNotFound)
		return
	}
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if p == content.AppPrefix+"/diagram-frame" || p == "diagram-frame.html" {
		s.serveDiagramFrame(w, r)
		return
	}
	// the addresses people know from other systems lead to the pages of the
	// interface under /app (the query stays: /login?next=…)
	if target, ok := appRedirects[p]; ok {
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusFound) // #nosec G710 -- fixed local targets
		return
	}
	if p != "" && p != "index.html" {
		if st, err := fs.Stat(s.web, p); err == nil && !st.IsDir() {
			if strings.HasPrefix(p, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else if strings.HasPrefix(p, "brand/") || p == "favicon.ico" || p == "apple-touch-icon.png" {
				// the marks of the product: the same files until an update
				w.Header().Set("Cache-Control", "public, max-age=86400")
			}
			http.ServeFileFS(w, r, s.web, p) // #nosec G703 -- embedded frontend (fs.FS cannot leave its root), path cleaned
			return
		}
		// a missing file of the interface itself: not found, without asking
		// anything else (no redirects for the files of the application)
		if strings.HasPrefix(p, "assets/") || strings.HasPrefix(p, "brand/") {
			http.NotFound(w, r)
			return
		}
	}
	// closed for maintenance: the plain application, which says so (no
	// content, not even whether a page exists)
	closed := s.app.Config.Get().Maintenance.Mode == config.MaintenanceClosed && !identity.From(r.Context()).Admin()
	// another name with a dot (no address of content has one): an own
	// redirect of a plugin (an old address after a move, /about.html),
	// else no application page for it
	if p != "" && p != "index.html" && strings.Contains(path.Base(p), ".") {
		if closed || content.Reserved(strings.SplitN(p, "/", 2)[0]) || (!s.pluginRedirect(w, r, p) && !s.oldAddressRedirect(w, r, p)) {
			http.NotFound(w, r)
		}
		return
	}
	// former readable paths and short URLs: permanent redirect to the current address
	if p != "" && !closed && !content.Reserved(strings.SplitN(p, "/", 2)[0]) && !strings.Contains(p, ".") {
		res, err := s.app.Content.Resolve(r.Context(), p)
		if err == nil && res.Redirect && res.Path != "" && res.Path != "/"+p {
			target := res.Path
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, auth.SafeNext(target), http.StatusMovedPermanently) // #nosec G710 -- SafeNext allows local paths only
			return
		}
		// no page at this address: an own redirect of a plugin
		if status, _, _ := apperr.Status(err); err != nil && status == http.StatusNotFound && (s.pluginRedirect(w, r, p) || s.oldAddressRedirect(w, r, p)) {
			return
		}
	}
	b, err := fs.ReadFile(s.web, "index.html")
	if err != nil {
		http.Error(w, "frontend not built (run scripts/build.sh)", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	// the page carries the chosen scheme (light or dark, scheme.go)
	w.Header().Add("Vary", "Cookie")
	if identity.From(r.Context()) == nil && !closed {
		// guests: the content as plain HTML (search engines, no JavaScript)
		if c := s.app.Config.Get(); c.UI.Prerender {
			if p := s.prerenderCached(r); p != nil {
				b = injectPrerender(b, p, c.UI.SiteName)
				w.Header().Set("Content-Language", p.Lang)
				if p.NoIndex {
					w.Header().Set("X-Robots-Tag", "noindex")
				}
			}
		}
		// guests: embed the API responses this page needed before
		if pre := s.app.Cache.Preload(r); pre != nil {
			b = bytes.Replace(b, []byte("</head>"), append(append([]byte(`<script type="application/json" id="ew-preload">`), pre...), []byte("</script></head>")...), 1)
			w.Header().Set("X-Cache", "PRELOAD")
		}
	}
	b = s.injectScheme(b, r)
	_, _ = w.Write(b)
}

// newHub creates the live-editing hub of the app with its limits (expert
// settings: persons per document, connections per person).
func newHub(a *app.App) *collab.Hub {
	h := collab.NewHub()
	h.Limits = func() (int, int) {
		c := a.Config.Get()
		return int(limits.Value(c, limits.LivePersons)), int(limits.Value(c, limits.LivePerPerson))
	}
	return h
}

// DiagramFrameCSP is the policy of the frame that draws diagrams from text:
// its own script and inline styles only, no requests, no forms, only inside
// the wiki. The page embeds it with sandbox="allow-scripts" (without
// allow-same-origin), so it has no access to the wiki either.
const DiagramFrameCSP = "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; img-src data:; font-src 'self' data:; connect-src 'none'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'"

// serveDiagramFrame serves the frame that draws diagrams from text (built by
// web/build.mjs as diagram-frame.html).
// action: core.diagrams.frame
func (s *Server) serveDiagramFrame(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(s.web, "diagram-frame.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	hd := w.Header()
	hd.Set("Content-Security-Policy", DiagramFrameCSP)
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", "no-cache")
	hd.Set("Referrer-Policy", "no-referrer")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(b)
}

// oldAddressRedirect answers an old address of an imported system (a form
// of the import manifest with an old identifier) with a permanent redirect
// to what the import made of it, and reports whether it did. The query of
// the request named the old page: it is not passed on.
func (s *Server) oldAddressRedirect(w http.ResponseWriter, r *http.Request, p string) bool {
	target, ok := s.app.OldAddress(r.Context(), "/"+p, r.URL.Query())
	if !ok || auth.SafeNext(target) != target {
		return false
	}
	http.Redirect(w, r, target, http.StatusMovedPermanently) // #nosec G710 -- a local path, checked by SafeNext
	return true
}

// pluginRedirect answers an address that is no page with the redirect a
// plugin gives for it (content.Redirector) and reports whether it did. A
// local target keeps the query of the request; an absolute target must
// be http(s) (the plugin checked its host).
func (s *Server) pluginRedirect(w http.ResponseWriter, r *http.Request, p string) bool {
	target, status, ok := s.app.Content.Redirect(r.Context(), "/"+p)
	if !ok || (status != http.StatusMovedPermanently && status != http.StatusFound) {
		return false
	}
	if strings.HasPrefix(target, "/") {
		if safe := auth.SafeNext(target); safe != target {
			return false // never an address of another site by a trick
		}
		if r.URL.RawQuery != "" && !strings.Contains(target, "?") {
			target += "?" + r.URL.RawQuery
		}
	} else if u, err := url.Parse(target); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return false
	}
	http.Redirect(w, r, target, status) // #nosec G710 -- local paths checked by SafeNext, other hosts by the plugin (allowed hosts)
	return true
}
