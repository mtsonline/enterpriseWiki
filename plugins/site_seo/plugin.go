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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

//go:embed migrations/*.sql
var migrations embed.FS

const id = "site.seo"

// Plugin is the search engine plugin.
type Plugin struct{}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Setup serves the files and the API of a site.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("redirects", "plugin_seo_redirects.created_by")
	s := &site{host: host}
	host.HandleSiteFile("robots.txt", s.serve("text/plain; charset=utf-8", false, s.robots))
	host.HandleSiteFile("sitemap.xml", s.serve("application/xml; charset=utf-8", true, s.sitemap))
	s.routes()
	s.metaRoutes()
	s.redirectRoutes()
	host.Content.RegisterRedirector(id, s.redirect)
	host.Content.SetRedirectImporter(id, s.importRedirect)
	host.Content.SetImportRedirectRemover(id, s.removeImportRedirects)
	if host.OnClose != nil {
		host.OnClose(func() { _ = s.flushHits(context.Background()) })
	}
	host.RegisterElementField(field{s})
	host.Content.RegisterPageHeadHook(id, s.head)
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
	hits     hits // of the own redirects, written once a minute
}

// keptFiles is the most files kept at once (robots.txt and parts).
const keptFiles = 8

type kept struct {
	body    []byte
	sig     string // the settings it was built with
	expires time.Time
}

// settings are the settings of the plugin that change the files.
type settings struct {
	disallow   []string // own closed paths
	apiClosed  bool     // /api/ closed (general settings or this plugin)
	apiByCore  bool     // closed by the general settings (the plugin cannot open it)
	ignored    []string // lines of the setting that are no path
	noSitemap  bool
	signature  string
	cacheUntil time.Duration
}

func (s *site) settings() settings {
	m := s.host.Settings()
	raw, _ := m["robots_disallow"].(string)
	off, _ := m["sitemap_off"].(bool)
	out := settings{noSitemap: off, cacheUntil: time.Duration(s.host.Limit(id+".cache_seconds")) * time.Second}
	out.disallow, out.ignored = cleanPaths(raw)
	own, _ := m["api_closed"].(bool)
	out.apiByCore = s.host.Config.Get().UI.CrawlerAPIClosed
	out.apiClosed = out.apiByCore || own
	out.signature = strings.Join(out.disallow, "\n") + "|" + s.base() + "|" + boolString(off) + "|" + boolString(out.apiClosed)
	return out
}

// cleanPaths keeps the lines that are paths (start with /, no spaces or
// control characters, at most 200 characters, at most 100 lines): a line
// in robots.txt must never start a new rule. The other lines come back as
// ignored (shown on the administration page).
func cleanPaths(raw string) (paths, ignored []string) {
	for _, l := range strings.Split(raw, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case l == "":
		case len(paths) == 100 || !strings.HasPrefix(l, "/") || len(l) > 200 || strings.ContainsAny(l, " \t\r\x00#") || strings.ContainsFunc(l, func(r rune) bool { return r < 0x20 || r == 0x7f }):
			if len(ignored) < 100 {
				if len(l) > 200 {
					l = l[:200] + "…"
				}
				ignored = append(ignored, strings.ToValidUTF8(strings.Map(func(r rune) rune {
					if r < 0x20 || r == 0x7f {
						return ' '
					}
					return r
				}, l), "?"))
			}
		default:
			paths = append(paths, l)
		}
	}
	return paths, ignored
}

func boolString(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// base is the address of the site (no slash at the end).
func (s *site) base() string { return strings.TrimRight(s.host.Config.Get().Server.BaseURL, "/") }

// serve answers a file, built by build and kept for the time of the
// limit. With parts (the sitemap) ?part=N names a part; without, any
// query is ignored.
func (s *site) serve(contentType string, parts bool, build func(context.Context, settings, int) ([]byte, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		part := 0
		if v := r.URL.Query().Get("part"); parts && v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 1000000 {
				http.NotFound(w, r)
				return
			}
			part = n
		}
		body, err := s.file(r.Context(), r.URL.Path+"?part="+strconv.Itoa(part), func(ctx context.Context, set settings) ([]byte, error) {
			return build(ctx, set, part)
		})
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
		_, _ = w.Write(body) // #nosec G705 -- robots.txt (paths checked by cleanPaths) or XML built with xml.EscapeText, sent as text/plain or application/xml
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
	if s.files == nil || len(s.files) >= keptFiles {
		s.files = map[string]kept{} // a large sitemap: never all its parts in memory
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
