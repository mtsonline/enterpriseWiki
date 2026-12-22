package content

import (
	"context"
	"sync"
	"time"
)

// Undoing a run of the full import (decision of the project owner of
// 22.12.2026): the run is undone as a whole while nothing it wrote was
// edited. The core knows its own tables; plugins that keep data of
// imported pages (comments, properties) say what changed there, and the
// plugin that keeps the redirects removes those of the run.

// ImportChange is something that changed after a run was written: the
// run is then not undone, and the change is named.
type ImportChange struct {
	// Kind is what changed: element, category, file, comment, property,
	// template, group, rules
	Kind string `json:"kind"`
	// ID is the element, category, file, template or group concerned
	ID    int64  `json:"id"`
	Title string `json:"title,omitempty"`
	// What names the change: version, draft, added, settings, edited,
	// rules, members, used
	What string     `json:"what"`
	At   *time.Time `json:"at,omitempty"`
}

// ImportChangeFinder lists what a plugin keeps of the given elements that
// changed after since (at most limit entries).
type ImportChangeFinder func(ctx context.Context, elements []int64, since time.Time, limit int) ([]ImportChange, error)

// ImportRedirectRemover removes the redirects of a run (their ids, as the
// writer of imported redirects returned them) and returns what it removed
// for the audit log.
type ImportRedirectRemover func(ctx context.Context, run int64, ids []int64) ([]map[string]any, error)

type importUndoRegistry struct {
	mu      sync.Mutex
	finders []importChangeFinder
	remover *importRedirectRemover
}

type importChangeFinder struct {
	plugin string
	fn     ImportChangeFinder
}

type importRedirectRemover struct {
	plugin string
	fn     ImportRedirectRemover
}

// RegisterImportChanges adds a finder of changes to imported pages a
// plugin keeps; it is asked only while the plugin is on (data of a plugin
// that is off cannot change).
func (s *Service) RegisterImportChanges(pluginID string, fn ImportChangeFinder) {
	s.importUndo.mu.Lock()
	defer s.importUndo.mu.Unlock()
	// a plugin set up again replaces its finder
	list := make([]importChangeFinder, 0, len(s.importUndo.finders)+1)
	for _, f := range s.importUndo.finders {
		if f.plugin != pluginID {
			list = append(list, f)
		}
	}
	s.importUndo.finders = append(list, importChangeFinder{pluginID, fn})
}

// SetImportRedirectRemover sets the remover of imported redirects (the
// plugin site.seo, when it starts).
func (s *Service) SetImportRedirectRemover(pluginID string, fn ImportRedirectRemover) {
	s.importUndo.mu.Lock()
	defer s.importUndo.mu.Unlock()
	s.importUndo.remover = &importRedirectRemover{pluginID, fn}
}

// ImportPluginChanges asks the plugins that are on what changed after
// since in what they keep of the elements.
func (s *Service) ImportPluginChanges(ctx context.Context, elements []int64, since time.Time, limit int) ([]ImportChange, error) {
	s.importUndo.mu.Lock()
	list := s.importUndo.finders
	s.importUndo.mu.Unlock()
	var out []ImportChange
	for _, f := range list {
		if len(out) >= limit {
			break
		}
		if !s.pluginOn(f.plugin) {
			continue
		}
		got, err := f.fn(ctx, elements, since, limit-len(out))
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

// ImportRedirectsRemovable says whether the plugin that keeps the
// redirects is on and can remove those of a run.
func (s *Service) ImportRedirectsRemovable() bool {
	s.importUndo.mu.Lock()
	r := s.importUndo.remover
	s.importUndo.mu.Unlock()
	return r != nil && s.pluginOn(r.plugin)
}

// RemoveImportRedirects removes redirects of a run through the plugin that
// keeps them; ErrNoRedirects without it.
func (s *Service) RemoveImportRedirects(ctx context.Context, run int64, ids []int64) ([]map[string]any, error) {
	s.importUndo.mu.Lock()
	r := s.importUndo.remover
	s.importUndo.mu.Unlock()
	if r == nil || !s.pluginOn(r.plugin) {
		return nil, ErrNoRedirects
	}
	return r.fn(ctx, run, ids)
}
