package content

import "context"

// Redirector answers an address that is no page of the wiki (no readable
// path, no short URL, no file of the interface) with another address,
// e.g. the own redirects of the search engine plugin after a move from
// another system. path is the cleaned path with a leading slash; target
// is a local path (starting with one slash) or an absolute http(s) URL
// the plugin checked; status is 301 or 302.
type Redirector func(ctx context.Context, path string) (target string, status int, ok bool)

type redirector struct {
	plugin string
	fn     Redirector
}

// RegisterRedirector adds a redirector of a plugin; it is asked only
// while the plugin is enabled.
func (s *Service) RegisterRedirector(pluginID string, fn Redirector) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.redirectors = append(s.redirectors, redirector{pluginID, fn})
}

// Redirect asks the redirectors of the enabled plugins, in the order they
// were registered, for an address that is no page.
func (s *Service) Redirect(ctx context.Context, path string) (target string, status int, ok bool) {
	s.mu.Lock()
	list := s.redirectors
	s.mu.Unlock()
	for _, x := range list {
		if s.enabled != nil && !s.enabled(x.plugin) {
			continue
		}
		if target, status, ok = x.fn(ctx, path); ok {
			return target, status, true
		}
	}
	return "", 0, false
}
