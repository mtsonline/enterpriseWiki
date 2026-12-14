package content

import (
	"context"
	"sync"
)

// Status of a property in the content (plan "Umschaltbarer Status",
// part 4): the macro "status" with the parameter property shows the
// current value of a status property of the page, or of one block of it,
// and lets whoever may change it switch it. The values belong to the
// plugin that keeps the properties; it registers a StatusProvider here,
// so the macro needs no knowledge of its tables.

// StatusShown is the current value of a status property as the viewer
// may see it.
type StatusShown struct {
	Name    string // the name of the property, in the language of the page
	Value   string // the stored choice ("" when it has none)
	Label   string // its name in the language of the page
	Color   string // a colour of the palette or #rrggbb
	CanEdit bool   // the viewer may switch it
}

// StatusProvider returns the value of the status property key of element
// (block "" for the page) for the viewer of ctx; false when there is no
// such property the viewer may see.
type StatusProvider func(ctx context.Context, rc RenderContext, key, block string) (StatusShown, bool)

type statusProviders struct {
	mu       sync.RWMutex
	pluginID string
	p        StatusProvider
}

// RegisterStatusProvider registers the provider of status properties
// (one; a second is a programming error, found at the first start).
func (s *Service) RegisterStatusProvider(pluginID string, p StatusProvider) {
	s.status.mu.Lock()
	defer s.status.mu.Unlock()
	if s.status.p != nil && s.status.pluginID != pluginID {
		panic("status provider is registered by " + s.status.pluginID + " and " + pluginID)
	}
	s.status.pluginID, s.status.p = pluginID, p
}

// StatusOf returns the value of a status property for the viewer, if the
// plugin that keeps the properties is enabled and the viewer may see it.
func (s *Service) StatusOf(ctx context.Context, rc RenderContext, key, block string) (StatusShown, bool) {
	s.status.mu.RLock()
	id, p := s.status.pluginID, s.status.p
	s.status.mu.RUnlock()
	if p == nil || !s.enabled(id) {
		return StatusShown{}, false
	}
	return p(ctx, rc, key, block)
}

// The render cache: values a renderer computes once per rendering of a
// page (with its included pages) instead of once per macro, such as all
// statuses of a page for a table with a status in every row. It lives in
// the context of one rendering (withIncludeBudget) and is gone after it.

type renderMemoKey struct{}

type memoEntry struct {
	once sync.Once
	v    any
	err  error
}

type renderMemo struct {
	mu sync.Mutex
	m  map[string]*memoEntry
}

// Memo returns the value of key computed by fn once per rendering (keys
// start with the plugin id and name the element and what is cached);
// outside a rendering fn runs every time. Concurrent callers of one key
// wait for the first.
func Memo[T any](ctx context.Context, key string, fn func() (T, error)) (T, error) {
	rm, ok := ctx.Value(renderMemoKey{}).(*renderMemo)
	if !ok {
		return fn()
	}
	rm.mu.Lock()
	e := rm.m[key]
	if e == nil {
		e = &memoEntry{}
		rm.m[key] = e
	}
	rm.mu.Unlock()
	e.once.Do(func() { e.v, e.err = fn() })
	v, _ := e.v.(T)
	return v, e.err
}
