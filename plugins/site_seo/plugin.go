// Package site_seo helps search engines with the pages guests may read.
//
//   - /robots.txt closes the areas of the application (/app/, /api/) and
//     the paths the administration adds, and names the sitemap. A wiki whose
//     guests see nothing closes everything.
//   - /sitemap.xml lists every page and category guests may see (never
//     hidden ones, never blocks), with the address in each language
//     (hreflang alternates where they differ) and the date of the last
//     change; at most site.seo.sitemap_max addresses, newest first.
//
// Both are built as seen by a guest, whoever asks, and kept for
// site.seo.cache_seconds; the paths of many pages are read at once
// (Content.PathsMany).
package site_seo

import (
	"context"
	"embed"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

const id = "site.seo"

// Plugin is the search engine plugin.
type Plugin struct{}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Setup serves the files and the API of a site.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	s := &site{host: host}
	host.HandleSiteFile("robots.txt", s.serve("text/plain; charset=utf-8", s.robots))
	host.HandleSiteFile("sitemap.xml", s.serve("application/xml; charset=utf-8", s.sitemap))
	s.routes()
	return nil
}

// site is the plugin on one site, with its kept files.
type site struct {
	host *coreplugin.Host

	mu    sync.Mutex
	files map[string]kept
	// building lets one request build a file while the others wait for
	// it: many crawlers at once never build the sitemap many times
	building sync.Mutex
}

type kept struct {
	body    []byte
	sig     string // the settings it was built with
	expires time.Time
}

// settings are the settings of the plugin that change the files.
type settings struct {
	disallow   []string // own closed paths
	noSitemap  bool
	signature  string
	cacheUntil time.Duration
}

func (s *site) settings() settings {
	m := s.host.Settings()
	raw, _ := m["robots_disallow"].(string)
	off, _ := m["sitemap_off"].(bool)
	out := settings{noSitemap: off, cacheUntil: time.Duration(s.host.Limit(id+".cache_seconds")) * time.Second}
	out.disallow = cleanPaths(raw)
	out.signature = strings.Join(out.disallow, "\n") + "|" + s.base() + "|" + boolString(off)
	return out
}

// cleanPaths keeps the lines that are paths (start with /, no spaces or
// control characters, at most 200 characters, at most 100 lines): a line
// in robots.txt must never start a new rule.
func cleanPaths(raw string) []string {
	var out []string
	for _, l := range strings.Split(raw, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || !strings.HasPrefix(l, "/") || len(l) > 200 || strings.ContainsAny(l, " \t\r\x00#") || strings.ContainsFunc(l, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			continue
		}
		out = append(out, l)
		if len(out) == 100 {
			break
		}
	}
	return out
}

func boolString(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// base is the address of the site (no slash at the end).
func (s *site) base() string { return strings.TrimRight(s.host.Config.Get().Server.BaseURL, "/") }

// serve answers a file, built by build and kept for the time of the limit.
func (s *site) serve(contentType string, build func(context.Context, settings) ([]byte, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := s.file(r.Context(), r.URL.Path, build)
		if err != nil {
			s.host.Log.Warn("search engines: building a file failed", "path", r.URL.Path, "err", err)
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		if body == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(body)
	}
}

// file returns a kept file or builds it anew (nil: there is none).
func (s *site) file(ctx context.Context, name string, build func(context.Context, settings) ([]byte, error)) ([]byte, error) {
	set := s.settings()
	if body, ok := s.kept(name, set); ok {
		return body, nil
	}
	s.building.Lock()
	defer s.building.Unlock()
	if body, ok := s.kept(name, set); ok { // built while this one waited
		return body, nil
	}
	body, err := build(ctx, set)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.files == nil {
		s.files = map[string]kept{}
	}
	s.files[name] = kept{body: body, sig: set.signature, expires: time.Now().Add(set.cacheUntil)}
	s.mu.Unlock()
	return body, nil
}

// kept returns a kept file that is still valid for the settings.
func (s *site) kept(name string, set settings) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.files[name]
	if !ok || k.sig != set.signature || !time.Now().Before(k.expires) {
		return nil, false
	}
	return k.body, true
}
