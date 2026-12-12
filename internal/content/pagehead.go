package content

import "context"

// PageHead is what the head of a page tells search engines and link
// previews: built by the core when a page is rendered for guests
// (internal/server/prerender.go), then changed by the plugins that
// registered a PageHeadHook (a title of its own, no indexing, the
// addresses in other languages).
type PageHead struct {
	Type        string // element, category or home
	ID          int64  // the element or category (home: SiteCategory)
	Lang        string // the language shown
	Title       string // without the name of the site
	Description string // plain text
	// NoIndex asks search engines not to index the page (its links are
	// still followed): a robots meta tag and an X-Robots-Tag header.
	NoIndex bool
	// Alternates are the addresses of the page per language (absolute),
	// for rel="alternate" hreflang links; empty: none.
	Alternates map[string]string
	// StructuredData are objects of schema.org written as JSON-LD into the
	// head (each one script element; "<" is escaped, so no text of a page
	// can end the element).
	StructuredData []map[string]any
}

// PageHeadHook changes the head of a page. It runs as a guest (the page
// is built as guests see it) and must be fast: it runs for every page
// that is rendered for guests and not yet cached.
type PageHeadHook func(ctx context.Context, h *PageHead)

type pageHeadHook struct {
	plugin string
	fn     PageHeadHook
}

// RegisterPageHeadHook adds a hook of a plugin; it runs only while the
// plugin is enabled.
func (s *Service) RegisterPageHeadHook(pluginID string, fn PageHeadHook) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.headHooks = append(s.headHooks, pageHeadHook{pluginID, fn})
}

// ApplyPageHeadHooks runs the hooks of the enabled plugins on h, in the
// order they were registered.
func (s *Service) ApplyPageHeadHooks(ctx context.Context, h *PageHead) {
	s.mu.Lock()
	hooks := s.headHooks
	s.mu.Unlock()
	for _, x := range hooks {
		if s.enabled == nil || s.enabled(x.plugin) {
			x.fn(ctx, h)
		}
	}
}
