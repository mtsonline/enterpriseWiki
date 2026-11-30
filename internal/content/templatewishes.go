package content

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// TemplateWish is a building block a template wishes for at one of its
// positions (manifest template_wishes): a block without content (Block) or
// an empty instance of a kind (Instance, e.g. an empty menu, named by
// Names). Templates bring no content (decision of the project owner,
// 29.11.2026); "Create default blocks" in the placements of the template
// fulfils the wishes on the level site of this template.
type TemplateWish struct {
	// ID names an instance wish within the manifest (it is created once).
	ID string `json:"id,omitempty"`
	// Block: a block without content, e.g. core.search.
	Block string `json:"block,omitempty"`
	// Instance: the kind of an empty instance, e.g. core.menu.
	Instance string `json:"instance,omitempty"`
	// Names of the instance per language (plain text).
	Names map[string]string `json:"names,omitempty"`
	// Position of the template where it is placed.
	Position string `json:"position"`
}

// MaxTemplateWishes bounds the wishes of one template.
const MaxTemplateWishes = 30

var (
	wishIDRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	wishLangRe = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)
)

// CheckTemplateWishes checks the wishes of a template manifest: exactly one
// of block and instance, an id and names (text, at most 100 characters)
// for an instance, a block or a kind by its form, each wish once, a
// position of the template (positions: those it brings; nil when it
// extends another, whose positions the server checks when placing).
func CheckTemplateWishes(plugin string, positions []string, wishes []TemplateWish) error {
	if len(wishes) > MaxTemplateWishes {
		return fmt.Errorf("at most %d template_wishes", MaxTemplateWishes)
	}
	seen := map[string]bool{}
	for i, w := range wishes {
		at := fmt.Sprintf("template_wishes[%d]", i)
		switch {
		case (w.Block == "") == (w.Instance == ""):
			return fmt.Errorf("%s: exactly one of block and instance", at)
		case w.Block != "" && (!blockRe.MatchString(w.Block) || strings.Contains(w.Block, "/")):
			return fmt.Errorf("%s: %q is no block (a block without content, not an instance)", at, w.Block)
		case w.Block != "" && (w.ID != "" || len(w.Names) > 0):
			return fmt.Errorf("%s: a block has no id and no names", at)
		case w.Instance != "" && (!blockRe.MatchString(w.Instance) || strings.Contains(w.Instance, "/")):
			return fmt.Errorf("%s: %q is no kind of instance", at, w.Instance)
		case w.Instance != "" && !wishIDRe.MatchString(w.ID):
			return fmt.Errorf("%s: an instance needs an id (a-z, 0-9, -)", at)
		case w.Instance != "" && len(w.Names) == 0:
			return fmt.Errorf("%s: an instance needs names", at)
		case !positionRe.MatchString(w.Position) || (positions != nil && !slices.Contains(positions, w.Position)):
			return fmt.Errorf("%s: %q is no position of the template %s", at, w.Position, plugin)
		}
		for l, n := range w.Names {
			if !wishLangRe.MatchString(l) || strings.TrimSpace(n) == "" || utf8.RuneCountInString(n) > 100 || strings.ContainsAny(n, "<>") {
				return fmt.Errorf("%s: names: a language code and a plain text of at most 100 characters", at)
			}
		}
		key := w.Block
		if w.Instance != "" {
			key = "#" + w.ID
		}
		if seen[key] {
			return fmt.Errorf("%s: wished twice", at)
		}
		seen[key] = true
	}
	return nil
}

// InstanceRequest asks a kind for an empty instance.
type InstanceRequest struct {
	// Name in the default language of the site (the admin name).
	Name string
	// Names per language.
	Names map[string]string
	// Position where it is placed (some kinds keep their own).
	Position string
	// CategoryID: where an instance that is an element lives (kinds with
	// NeedsCategory).
	CategoryID int64
}

// InstanceKind lets a plugin create empty instances for the wishes of
// templates (an empty menu, carousel, content block). Create checks the
// permissions of the caller itself and returns the key of the instance;
// its block is ID + "/" + key. Exists reports whether an instance created
// before is still there.
type InstanceKind struct {
	// ID of the kind: the block of the instances without "/key" (core.menu).
	ID string
	// Plugin that brings the kind (it must be switched on).
	Plugin string
	// NeedsCategory: the instance is an element and needs a category.
	NeedsCategory bool
	Create        func(ctx context.Context, in InstanceRequest) (key string, err error)
	Exists        func(ctx context.Context, key string) bool
	// List: all instances for the inventory (Administration → Content),
	// each marked whether the caller may see it; nil for kinds whose
	// instances are elements (they are listed as elements). At most max.
	List func(ctx context.Context, max int) ([]KindInstance, error)
}

// instanceKindRegistry holds the kinds of one site (each site has its own
// plugins and database).
type instanceKindRegistry struct {
	mu sync.Mutex
	m  map[string]InstanceKind
}

// RegisterInstanceKind makes a kind of empty instances known (in Setup of
// the plugin, for its site).
func (s *Service) RegisterInstanceKind(k InstanceKind) {
	s.kinds.mu.Lock()
	defer s.kinds.mu.Unlock()
	if s.kinds.m == nil {
		s.kinds.m = map[string]InstanceKind{}
	}
	s.kinds.m[k.ID] = k
}

// instanceKindIDs are the ids of the registered kinds.
func (s *Service) instanceKindIDs() []string {
	s.kinds.mu.Lock()
	defer s.kinds.mu.Unlock()
	ids := make([]string, 0, len(s.kinds.m))
	for id := range s.kinds.m {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (s *Service) instanceKind(id string) (InstanceKind, bool) {
	s.kinds.mu.Lock()
	defer s.kinds.mu.Unlock()
	k, ok := s.kinds.m[id]
	return k, ok
}

// SetTemplateWishesFunc wires the wishes of the templates (from their
// manifests) and the plugin a block belongs to (installed, switched on).
func (s *Service) SetTemplateWishesFunc(wishes func(template string) ([]TemplateWish, bool), plugin func(block string) (id string, installed, enabled bool)) {
	s.templateWishes = wishes
	s.blockPlugin = plugin
}

// The states of a wish.
const (
	WishDone            = "done"             // placed on the level site of the template
	WishTodo            = "todo"             // "Create default blocks" creates or places it
	WishPluginMissing   = "plugin_missing"   // its plugin is not installed
	WishPluginOff       = "plugin_off"       // its plugin is switched off
	WishPositionMissing = "position_missing" // the template does not have the position
)

// WishState is a wish of a template with its state.
type WishState struct {
	TemplateWish
	// Plugin the block or kind belongs to ("core" for the core).
	Plugin string `json:"plugin"`
	State  string `json:"state"`
	// NeedsCategory: creating it needs a category (an element).
	NeedsCategory bool `json:"needs_category,omitempty"`
	// Placed: the block of an instance created before (core.menu/12).
	Placed string `json:"placed,omitempty"`
}

// TemplateWishes lists the wishes of a template with their state (needs
// core.settings.manage, like arranging the website).
func (s *Service) TemplateWishes(ctx context.Context, template string) ([]WishState, error) {
	if err := perm.Require(ctx, "core.settings.manage"); err != nil {
		return nil, err
	}
	wishes, err := s.wishesOf(ctx, template)
	if err != nil {
		return nil, err
	}
	site, err := s.placementsOf(ctx, LevelSite, "", template)
	if err != nil {
		return nil, err
	}
	made, err := s.wishInstances(ctx, template)
	if err != nil {
		return nil, err
	}
	positions, known := s.TemplatePositions(ctx, template)
	out := make([]WishState, 0, len(wishes))
	for _, w := range wishes {
		out = append(out, s.wishState(ctx, w, site, made, positions, known))
	}
	return out, nil
}

// wishesOf: the wishes of a template plugin (with those of the templates
// it extends) or of a template a plugin offers (a template of data: its
// design).
func (s *Service) wishesOf(ctx context.Context, template string) ([]TemplateWish, error) {
	if s.templateWishes != nil {
		if w, ok := s.templateWishes(template); ok {
			return w, nil
		}
	}
	for _, t := range s.templateSources() {
		if strings.HasPrefix(template, t.plugin+"/") && s.enabled(t.plugin) {
			if ws, ok := t.src.(TemplateWishesSource); ok {
				if w, ok := ws.TemplateWishes(ctx, template); ok {
					return w, nil
				}
			}
		}
	}
	if s.TemplateOK(ctx, template) {
		return []TemplateWish{}, nil
	}
	return nil, apperr.NotFound("template")
}

// wishInstances are the instances created for the wishes of a template
// (wish id → block).
func (s *Service) wishInstances(ctx context.Context, template string) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT wish, block FROM template_wish_instances WHERE template=$1`, template)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var w, b string
		if err := rows.Scan(&w, &b); err != nil {
			return nil, err
		}
		out[w] = b
	}
	return out, rows.Err()
}

func (s *Service) wishState(ctx context.Context, w TemplateWish, site *PlacementLevel, made map[string]string, positions []string, known bool) WishState {
	st := WishState{TemplateWish: w, State: WishTodo}
	id := w.Block
	if w.Instance != "" {
		id = w.Instance
	}
	plugin, installed, enabled := "core", true, true
	if s.blockPlugin != nil {
		plugin, installed, enabled = s.blockPlugin(id)
	}
	st.Plugin = plugin
	placed := func(block string) bool {
		return slices.ContainsFunc(site.Placements, func(p Placement) bool { return p.Block == block })
	}
	if w.Instance != "" {
		k, ok := s.instanceKind(w.Instance)
		st.NeedsCategory = ok && k.NeedsCategory
		if b, ok2 := made[w.ID]; ok2 && ok && enabled && k.Exists(ctx, strings.TrimPrefix(b, w.Instance+"/")) {
			st.Placed = b
		}
		if !ok && installed && enabled {
			// a switched on plugin that offers no such kind
			installed = false
		}
	}
	switch {
	case !installed:
		st.State = WishPluginMissing
	case !enabled:
		st.State = WishPluginOff
	case known && !slices.Contains(positions, w.Position):
		st.State = WishPositionMissing
	case w.Block != "" && placed(w.Block), st.Placed != "" && placed(st.Placed):
		st.State = WishDone
	}
	return st
}

// WishesApplied is the result of "Create default blocks".
type WishesApplied struct {
	// Created: the instances created (their blocks).
	Created []string `json:"created"`
	// Placed: the blocks placed on the level site of the template.
	Placed []string `json:"placed"`
	// Skipped: wishes left out, with their state.
	Skipped []WishState `json:"skipped"`
}

// ApplyTemplateWishes fulfils the open wishes of a template: it creates
// the empty instances that are not there yet (each kind checks the
// permissions of the caller; categoryID for those that are elements) and
// places what is not placed yet on the level site of this template.
// Placements that exist stay as they are: nothing is overwritten. An
// instance is noted when it is created, so a second run creates none twice.
func (s *Service) ApplyTemplateWishes(ctx context.Context, template string, categoryID int64) (*WishesApplied, error) {
	states, err := s.TemplateWishes(ctx, template)
	if err != nil {
		return nil, err
	}
	out := &WishesApplied{Created: []string{}, Placed: []string{}, Skipped: []WishState{}}
	var todo []WishState
	for _, st := range states {
		switch st.State {
		case WishDone:
		case WishTodo:
			if st.NeedsCategory && st.Placed == "" && categoryID <= 0 {
				out.Skipped = append(out.Skipped, st)
				continue
			}
			todo = append(todo, st)
		default:
			out.Skipped = append(out.Skipped, st)
		}
	}
	if len(todo) == 0 {
		return out, nil
	}
	site, err := s.placementsOf(ctx, LevelSite, "", template)
	if err != nil {
		return nil, err
	}
	list := slices.Clone(site.Placements)
	for _, st := range todo {
		block := st.Block
		if st.Instance != "" {
			block = st.Placed
			if block == "" {
				if block, err = s.createWishInstance(ctx, template, st, categoryID); err != nil {
					return nil, err
				}
				out.Created = append(out.Created, block)
			}
		}
		list = append(list, Placement{Block: block, Position: st.Position, Sort: 50})
		out.Placed = append(out.Placed, block)
	}
	if _, err := s.SetPlacements(ctx, LevelSite, "", template, list); err != nil {
		return nil, err
	}
	_ = audit.Log(ctx, s.pool, "template.wishes", "template", 0, nil, map[string]any{"template": template, "created": out.Created, "placed": out.Placed})
	return out, nil
}

// createWishInstance creates the empty instance of a wish and notes it.
func (s *Service) createWishInstance(ctx context.Context, template string, st WishState, categoryID int64) (string, error) {
	k, ok := s.instanceKind(st.Instance)
	if !ok {
		return "", apperr.BadRequest("no kind of instance %q", st.Instance)
	}
	def := s.cfg.Get().I18n.DefaultLanguage
	name := st.Names[def]
	if name == "" {
		name = st.Names["en"]
	}
	if name == "" {
		for _, n := range st.Names {
			name = n
			break
		}
	}
	key, err := k.Create(ctx, InstanceRequest{Name: name, Names: st.Names, Position: st.Position, CategoryID: categoryID})
	if err != nil {
		return "", err
	}
	block := k.ID + "/" + key
	if _, err := s.pool.Exec(ctx, `INSERT INTO template_wish_instances(template, wish, block) VALUES ($1,$2,$3)
		ON CONFLICT (template, wish) DO UPDATE SET block=EXCLUDED.block, created_at=now()`, template, st.ID, block); err != nil {
		return "", err
	}
	return block, nil
}
