package content

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/jackc/pgx/v5"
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

// StatusBlocksKeeper is told, in the transaction that saves a version of
// element, which blocks with a status of their own the page still has (in
// any of its languages); the values of all other blocks are gone from the
// page and are marked as removed.
type StatusBlocksKeeper func(ctx context.Context, tx pgx.Tx, elementID int64, keep []string) error

type statusProviders struct {
	mu       sync.RWMutex
	pluginID string
	p        StatusProvider
	keep     StatusBlocksKeeper
}

// RegisterStatusProvider registers the provider of status properties and
// the keeper of the values of their blocks (one; a second is a programming
// error, found at the first start).
func (s *Service) RegisterStatusProvider(pluginID string, p StatusProvider, keep StatusBlocksKeeper) {
	s.status.mu.Lock()
	defer s.status.mu.Unlock()
	if s.status.p != nil && s.status.pluginID != pluginID {
		panic("status provider is registered by " + s.status.pluginID + " and " + pluginID)
	}
	s.status.pluginID, s.status.p, s.status.keep = pluginID, p, keep
}

// keepStatusBlocks tells the keeper of status values which blocks element
// id of type typ still has after a version was saved in tx: the ids of the
// macros "status" with a block in the latest version of every language
// (a block may still stand in one translation). If a body cannot be read
// as blocks, nothing is removed: values are never lost by doubt.
func (s *Service) keepStatusBlocks(ctx context.Context, tx pgx.Tx, id int64, typ string) error {
	s.status.mu.RLock()
	pluginID, keep := s.status.pluginID, s.status.keep
	s.status.mu.RUnlock()
	if keep == nil || !s.enabled(pluginID) {
		return nil
	}
	mh, ok := s.Type(typ).(MacroHTMLer)
	if !ok {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (lang) body FROM element_revisions WHERE element_id = $1 ORDER BY lang, rev DESC`, id)
	if err != nil {
		return err
	}
	bodies, err := pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
	if err != nil {
		return err
	}
	blocks := []string{}
	seen := map[string]bool{}
	for _, b := range bodies {
		src, ok := mh.MacroHTML(b)
		if !ok {
			return nil
		}
		for _, u := range macroUses(src, func(string) bool { return false }) {
			if blk := u.Params["block"]; u.Name == "status" && blk != "" && !seen[blk] {
				seen[blk] = true
				blocks = append(blocks, blk)
			}
		}
	}
	return keep(ctx, tx, id, blocks)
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
