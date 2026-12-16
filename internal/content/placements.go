package content

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// Placement puts a building block of the interface (search, notifications,
// the category tree, a button of a plugin …) at a position of the template.
// An empty position hides the block at this level. The placements of a
// level replace those of the levels above for the same block: template,
// site, element type (only the element positions), category (by default
// the category itself, optionally its pages and subcategories), instance
// (one element: only the element positions), user. Every placement belongs to one template: switching the
// template shows its placements, those of the other stay (decision of the
// project owner, 29.11.2026). Only the tiles of the dashboard (those of the
// site and of the own dashboard) have no template.
type Placement struct {
	Block    string `json:"block"`
	Position string `json:"position"`
	Sort     int    `json:"sort"`
	// Required: lower levels can neither move nor remove the block
	// (template and site only).
	Required bool `json:"required,omitempty"`
	// Options: how this placed block looks and when it is shown (checked
	// values of blockoptions.json; the CSS is built from them)
	Options map[string]any `json:"options,omitempty"`
	// Scope of a placement for a category (level category only): by default
	// it applies only to the category itself, its page (decision of the
	// project owner, 30.11.2026). IncludePages adds the pages in it,
	// IncludeSubcategories the subcategories (their page, and their pages
	// with IncludePages).
	IncludePages         bool `json:"include_pages,omitempty"`
	IncludeSubcategories bool `json:"include_subcategories,omitempty"`
}

// DashboardPositionPrefix starts the positions of the dashboard (dashboard-wide
// over the full width, dashboard-1 … the columns); everybody arranges the own
// dashboard, also when personal placement is switched off.
const DashboardPositionPrefix = "dashboard-"

// PlacementLevel is the placements of one level and target.
type PlacementLevel struct {
	Level  string `json:"level"`
	Target string `json:"target"`
	// Template: the template the placements are for
	Template   string      `json:"template"`
	Placements []Placement `json:"placements"`
	UpdatedAt  *time.Time  `json:"updated_at,omitempty"`
}

// Placement levels.
const (
	LevelTemplate = "template"
	LevelSite     = "site"
	LevelCategory = "category"
	LevelInstance = "instance"
	// LevelType arranges the pages of one element type (a blog post, an
	// event, a person …): only the element positions, between site and
	// category
	LevelType = "type"
	LevelUser = "user"
)

// FeaturedBlockPrefix starts the block of a default element of a category
// ("core.category.element/<element id>"): an element of the category shown
// in full on its start page. It is placed on the category for the category
// itself only (decision of the project owner, 30.11.2026); the first one in
// the content gives the start page its title.
const FeaturedBlockPrefix = "core.category.element/"

// ElementBlockPrefix starts the block of an element of the type block
// ("core.blocks/<element id>", plugin core.blocks): its placements go when
// the element is deleted for good.
const ElementBlockPrefix = "core.blocks/"

// ElementPositionPrefix starts the positions of an element page
// (element-header, element-toolbar, element-aside, element-footer); the
// instance level places blocks only there.
const ElementPositionPrefix = "element-"

var (
	// a block, optionally one instance of it ("core.menu/12")
	blockRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}\.[a-z0-9_-]{1,40}(/[a-z0-9_-]{1,40})?$`)
	positionRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
)

// pluginOf is the plugin of a block or template id ("workflow.process.tasks"
// → "workflow.process"; "core.search" → "core").
// blockBase is the id of a block without the key of an instance.
func blockBase(id string) string {
	base, _, _ := strings.Cut(id, "/")
	return base
}

func pluginOf(id string) string {
	if i := strings.IndexByte(id, '/'); i > 0 {
		id = id[:i] // an instance of a block
	}
	if strings.HasPrefix(id, "core.") {
		return "core"
	}
	if i := strings.LastIndexByte(id, '.'); i > 0 {
		return id[:i]
	}
	return id
}

// elementBlockPrefixRe: a block id and a slash (used in SQL patterns).
var elementBlockPrefixRe = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,60}/$`)

var (
	elementBlocksMu sync.Mutex
	elementBlocks   = []string{FeaturedBlockPrefix, ElementBlockPrefix}
)

// RegisterElementBlock names the prefix of blocks that are elements: the
// block prefix + the element id (e.g. "core.menu/"). When such an element
// is deleted for good, its placements go with it (RemoveRefs). Plugins call
// it in their setup.
func RegisterElementBlock(prefix string) {
	if !elementBlockPrefixRe.MatchString(prefix) {
		panic("content: invalid element block prefix " + prefix) // a programming error of a plugin
	}
	elementBlocksMu.Lock()
	defer elementBlocksMu.Unlock()
	if !slices.Contains(elementBlocks, prefix) {
		elementBlocks = append(elementBlocks, prefix)
	}
}

// ElementBlockPrefixes returns the prefixes of blocks that are elements
// (see RegisterElementBlock).
func ElementBlockPrefixes() []string {
	elementBlocksMu.Lock()
	defer elementBlocksMu.Unlock()
	return slices.Clone(elementBlocks)
}

// RemovePlacementsTx removes the placements of a block (e.g. of a deleted
// instance "core.menu/12"), in the transaction that deletes it.
func RemovePlacementsTx(ctx context.Context, tx pgx.Tx, block string) error {
	_, err := tx.Exec(ctx, `DELETE FROM placements WHERE block=$1`, block)
	return err
}

// knownOwner: the core or an enabled plugin (templates are plugins too).
func (s *Service) knownOwner(plugin string) bool {
	return plugin == "core" || (s.enabled != nil && s.enabled(plugin))
}

// ResolvedPlacements returns the levels that apply to a page: the template
// (templateID, or the one of the site), the site, the category (categoryID;
// -1 = no page of a category, 0 = the category Website) and its
// ancestors (from the top; only categories the caller may view), the
// element shown (if the caller may view it) and – if personal placement is
// switched on – the caller's own. The interface
// applies them in this order to the blocks it knows.
func (s *Service) ResolvedPlacements(ctx context.Context, templateID string, categoryID, elementID int64) ([]PlacementLevel, error) {
	type key struct{ level, target string }
	want := []key{}
	if templateID == "" {
		templateID = s.cfg.Get().UI.Template
	}
	if templateID != "" {
		want = append(want, key{LevelTemplate, templateID})
	}
	want = append(want, key{LevelSite, ""})
	// the layout of the element type: between site and category
	var shownElement bool
	if elementID > 0 {
		if _, err := s.ElementCategory(ctx, elementID, acl.View); err == nil {
			shownElement = true
			var typ string
			// acl: checked above (ElementCategory)
			if s.pool.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, elementID).Scan(&typ) == nil {
				want = append(want, key{LevelType, typ})
			}
		}
	}
	var ownCategory string
	if categoryID >= 0 {
		ownCategory = strconv.FormatInt(categoryID, 10)
		if c, err := s.loadCategory(ctx, s.pool, categoryID, false); err == nil && s.acl.Can(ctx, identity.From(ctx), categoryID, acl.View) {
			for _, id := range c.Path {
				want = append(want, key{LevelCategory, strconv.FormatInt(id, 10)})
			}
		}
	}
	if shownElement {
		want = append(want, key{LevelInstance, strconv.FormatInt(elementID, 10)})
	}
	// the own level: always (the own dashboard); without personal placement
	// the interface applies only its tiles
	p := identity.From(ctx)
	if p != nil && p.UserID > 0 {
		want = append(want, key{LevelUser, strconv.FormatInt(p.UserID, 10)})
	}
	levels := make([]string, len(want))
	targets := make([]string, len(want))
	for i, k := range want {
		levels[i], targets[i] = k.level, k.target
	}
	// only the placements for this template (the level template names it
	// as its target) and the tiles of the dashboard (site and own)
	rows, err := s.pool.Query(ctx, `SELECT p.level, p.target, p.block, p.position, p.sort, p.required, p.options, p.include_pages, p.include_subcategories
		FROM placements p JOIN unnest($1::text[], $2::text[]) AS w(level, target) ON w.level = p.level AND w.target = p.target
		WHERE p.level = 'template' OR p.template = $3 OR (p.level IN ('site', 'user') AND p.template = '' AND p.position LIKE 'dashboard-%')
		ORDER BY p.sort, p.id`, levels, targets, templateID)
	if err != nil {
		return nil, err
	}
	byKey := map[key][]Placement{}
	for rows.Next() {
		var k key
		var pl Placement
		if err := rows.Scan(&k.level, &k.target, &pl.Block, &pl.Position, &pl.Sort, &pl.Required, &pl.Options, &pl.IncludePages, &pl.IncludeSubcategories); err != nil {
			rows.Close()
			return nil, err
		}
		// the scope of a placement for a category: its page; the pages in it
		// and the subcategories only when included (else the levels above
		// apply there)
		if k.level == LevelCategory && ((elementID > 0 && !pl.IncludePages) || (k.target != ownCategory && !pl.IncludeSubcategories)) {
			continue
		}
		byKey[k] = append(byKey[k], pl)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []PlacementLevel{}
	for _, k := range want {
		if pls := byKey[k]; len(pls) > 0 {
			out = append(out, PlacementLevel{Level: k.level, Target: k.target, Template: templateID, Placements: pls})
		}
	}
	return out, nil
}

// requirePlacementLevel checks who may change a level: a template needs the
// permission to change settings; the site is the level of the category
// Website (category 0): whoever manages it or may change settings; a
// category its Manage permission, a user level only the person and only
// with personal placement on.
func (s *Service) requirePlacementLevel(ctx context.Context, level, target string) error {
	p := identity.From(ctx)
	if p == nil {
		return apperr.ErrUnauthorized
	}
	switch level {
	case LevelTemplate:
		// templates are plugins (theme.wiki …) or offered by a plugin (core.template/12)
		known := target == "core.basic" || s.knownOwner(target) || s.TemplateOK(ctx, target)
		if !blockRe.MatchString(target) || !known {
			return apperr.BadRequest("unknown template %q", target)
		}
		// the default placements of a template of data belong to its design
		if strings.Contains(target, "/") && perm.Has(ctx, "core.template.design") {
			return nil
		}
		return perm.Require(ctx, "core.settings.manage")
	case LevelSite:
		if target != "" {
			return apperr.BadRequest("the site level has no target")
		}
		// category 0 is the general level: managing it is managing the
		// website (decision of the project owner, 02.12.2026)
		if perm.Has(ctx, "core.settings.manage") || s.require(ctx, acl.SiteCategory, acl.Manage) == nil {
			return nil
		}
		return perm.Require(ctx, "core.settings.manage")
	case LevelCategory:
		// the category Website (0) too: its own page and the pages in it
		id, err := strconv.ParseInt(target, 10, 64)
		if err != nil || id < 0 || strconv.FormatInt(id, 10) != target {
			return apperr.BadRequest("target must be a category id")
		}
		if _, err := s.loadCategory(ctx, s.pool, id, false); err != nil {
			return err
		}
		return s.requirePart(ctx, id, "core.categories.look")
	case LevelType:
		if s.Type(target) == nil {
			return apperr.BadRequest("unknown element type %q", target)
		}
		return perm.Require(ctx, "core.settings.manage")
	case LevelInstance:
		id, err := strconv.ParseInt(target, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != target {
			return apperr.BadRequest("target must be an element id")
		}
		return s.requireArrange(ctx, id)
	case LevelUser:
		if target != strconv.FormatInt(p.UserID, 10) || p.UserID <= 0 {
			return apperr.Forbidden("only the own placements can be changed")
		}
		return nil // without personal placement only the dashboard (SetPlacements)
	}
	return apperr.BadRequest("level must be template, site, type, category, instance or user")
}

// requireArrange checks who may arrange one element page: for elements of a
// type with permissions of its own (a blog, a FAQ …) the permission to
// manage the instance, for all others the permission to edit the element.
func (s *Service) requireArrange(ctx context.Context, id int64) error {
	cat, err := s.ElementCategory(ctx, id, acl.View)
	if err != nil {
		return err
	}
	var typ string
	// acl: checked above (ElementCategory)
	if err := s.pool.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, id).Scan(&typ); err != nil {
		return apperr.NotFound("element")
	}
	if len(perm.InstanceKeys(typ)) == 0 {
		return s.requireOn(ctx, id, cat, acl.Edit)
	}
	mk := manageKey(typ)
	mine, err := s.acl.InstanceActions(ctx, identity.From(ctx), acl.Instance{ID: id, Type: typ, CategoryID: cat})
	if err != nil {
		return err
	}
	if mk == "" || !slices.Contains(mine, mk) {
		return apperr.Forbidden("arranging this page needs the permission to manage it")
	}
	return nil
}

// GetPlacements returns the placements of one level for one template (for
// editing; template "": the one that applies there, see placementTemplate).
func (s *Service) GetPlacements(ctx context.Context, level, target, template string) (*PlacementLevel, error) {
	if err := s.requirePlacementLevel(ctx, level, target); err != nil {
		return nil, err
	}
	tpl, err := s.placementTemplate(ctx, level, target, template)
	if err != nil {
		return nil, err
	}
	return s.placementsOf(ctx, level, target, tpl)
}

// placementsOf reads the placements of one level for one template (the
// caller checked the permission); the levels site and own add the tiles of
// the dashboard, which have no template.
func (s *Service) placementsOf(ctx context.Context, level, target, tpl string) (*PlacementLevel, error) {
	return placementsOfTx(ctx, s.pool, level, target, tpl)
}

// placementsOfTx is placementsOf within a transaction.
func placementsOfTx(ctx context.Context, q db.Querier, level, target, tpl string) (*PlacementLevel, error) {
	out := &PlacementLevel{Level: level, Target: target, Template: tpl, Placements: []Placement{}}
	rows, err := q.Query(ctx, `SELECT block, position, sort, required, options, include_pages, include_subcategories, updated_at FROM placements
		WHERE level=$1 AND target=$2 AND (level='template' OR template=$3 OR (level IN ('site', 'user') AND template='' AND position LIKE 'dashboard-%'))
		ORDER BY sort, id`, level, target, tpl)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var pl Placement
		var at time.Time
		if err := rows.Scan(&pl.Block, &pl.Position, &pl.Sort, &pl.Required, &pl.Options, &pl.IncludePages, &pl.IncludeSubcategories, &at); err != nil {
			return nil, err
		}
		if out.UpdatedAt == nil || at.After(*out.UpdatedAt) {
			out.UpdatedAt = &at
		}
		out.Placements = append(out.Placements, pl)
	}
	return out, rows.Err()
}

// requiredBlocks are the blocks that a template and the site (for this
// template) made required: lower levels cannot change them.
func (s *Service) requiredBlocks(ctx context.Context, tpl string) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT block FROM placements WHERE required AND ((level='site' AND template=$1) OR (level='template' AND target=$1))`, tpl)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			rows.Close()
			return nil, err
		}
		out[b] = true
	}
	rows.Close()
	return out, rows.Err()
}

// SetPlacements replaces the placements of one level for one template
// (template "": the one that applies there, see placementTemplate). The
// placements of the level for other templates stay.
func (s *Service) SetPlacements(ctx context.Context, level, target, template string, in []Placement) (*PlacementLevel, error) {
	if err := s.requirePlacementLevel(ctx, level, target); err != nil {
		return nil, err
	}
	tpl, err := s.placementTemplate(ctx, level, target, template)
	if err != nil {
		return nil, err
	}
	if max := limits.Value(s.cfg.Get(), limits.PlacementRows); int64(len(in)) > max {
		return nil, apperr.BadRequest("at most %d placements per level (expert setting %s)", max, limits.PlacementRows)
	}
	var required map[string]bool
	if level == LevelType || level == LevelCategory || level == LevelInstance || level == LevelUser {
		var err error
		if required, err = s.requiredBlocks(ctx, tpl); err != nil {
			return nil, err
		}
	}
	ui := s.cfg.Get().UI
	parts := map[string]ElementPart{}
	for _, p := range s.ElementParts() {
		parts[p.ID] = p
	}
	seen := map[string]bool{}
	anchors := map[string]bool{}
	for i, pl := range in {
		if !blockRe.MatchString(pl.Block) || !s.knownOwner(pluginOf(pl.Block)) {
			return nil, apperr.BadRequest("placement %d: unknown block %q", i+1, pl.Block)
		}
		if pl.Position != "" && !positionRe.MatchString(pl.Position) {
			return nil, apperr.BadRequest("placement %d: invalid position %q", i+1, pl.Position)
		}
		// a part of an element page goes only to the positions of a page,
		// and in the layout of a type only when it belongs to that type
		if part, ok := parts[blockBase(pl.Block)]; ok { // an instance is a part like its block
			if pl.Position != "" && !strings.HasPrefix(pl.Position, ElementPositionPrefix) {
				return nil, apperr.BadRequest("placement %d: %q is a part of an element page; it goes only to the positions of a page (%s…)", i+1, pl.Block, ElementPositionPrefix)
			}
			if level == LevelType && part.Type != "" && part.Type != target {
				return nil, apperr.BadRequest("placement %d: %q belongs to the pages of %q", i+1, pl.Block, part.Type)
			}
		}
		if level == LevelInstance && pl.Position != "" && !strings.HasPrefix(pl.Position, ElementPositionPrefix) {
			return nil, apperr.BadRequest("placement %d: one page places blocks only at the positions of the page (%s…)", i+1, ElementPositionPrefix)
		}
		if level == LevelType && pl.Position != "" && !strings.HasPrefix(pl.Position, ElementPositionPrefix) {
			return nil, apperr.BadRequest("placement %d: the layout of an element type places blocks only at the positions of a page (%s…)", i+1, ElementPositionPrefix)
		}
		if strings.HasPrefix(pl.Block, FeaturedBlockPrefix) {
			if level != LevelCategory {
				return nil, apperr.BadRequest("placement %d: default elements belong to one category (level %s)", i+1, LevelCategory)
			}
			if _, err := strconv.ParseInt(strings.TrimPrefix(pl.Block, FeaturedBlockPrefix), 10, 64); err != nil {
				return nil, apperr.BadRequest("placement %d: %q names no page", i+1, pl.Block)
			}
			// only for the category itself, at the positions of a page
			if pl.IncludePages || pl.IncludeSubcategories {
				return nil, apperr.BadRequest("placement %d: a default element is shown only on the start page of its category", i+1)
			}
			if pl.Position != "" && !strings.HasPrefix(pl.Position, ElementPositionPrefix) {
				return nil, apperr.BadRequest("placement %d: a default element goes only to the positions of a page (%s…)", i+1, ElementPositionPrefix)
			}
		}
		dash := strings.HasPrefix(pl.Position, DashboardPositionPrefix)
		if level == LevelUser && !ui.PersonalPlacement && pl.Position != "" && !dash {
			return nil, apperr.BadRequest("placement %d: personal placement is switched off (ui.personal_placement): only the own dashboard (%s…)", i+1, DashboardPositionPrefix)
		}
		if level == LevelUser && dash && len(ui.DashboardTiles) > 0 && !slices.Contains(ui.DashboardTiles, pl.Block) {
			return nil, apperr.BadRequest("placement %d: the tile %q is not offered (ui.dashboard_tiles)", i+1, pl.Block)
		}
		if pl.Sort < 0 || pl.Sort > 10000 {
			return nil, apperr.BadRequest("placement %d: sort must be between 0 and 10000", i+1)
		}
		if pl.Required && level != LevelTemplate && level != LevelSite {
			return nil, apperr.BadRequest("placement %d: only the template and the site make blocks required", i+1)
		}
		if (pl.IncludePages || pl.IncludeSubcategories) && level != LevelCategory {
			return nil, apperr.BadRequest("placement %d: only a placement for a category has a scope (its pages, its subcategories)", i+1)
		}
		// what the category Website shows below it is the placement of the
		// website (level site)
		if level == LevelCategory && target == "0" && pl.IncludeSubcategories {
			return nil, apperr.BadRequest("placement %d: the category Website applies to every category through the placement of the website, not through its subcategories", i+1)
		}
		if err := CheckBlockOptions(pl.Options); err != nil {
			return nil, apperr.BadRequest("placement %d (%s): %s", i+1, pl.Block, err.Error())
		}
		if pl.Position == "" && len(pl.Options) > 0 {
			return nil, apperr.BadRequest("placement %d: a hidden block has no options", i+1)
		}
		if a, _ := pl.Options["anchor"].(string); a != "" {
			if anchors[a] {
				return nil, apperr.BadRequest("placement %d: the anchor %q is used twice", i+1, a)
			}
			anchors[a] = true
		}
		if required[pl.Block] {
			return nil, apperr.BadRequest("placement %d: the block %q is required by the administration and cannot be changed here", i+1, pl.Block)
		}
		k := pl.Block + "@" + pl.Position
		if seen[k] {
			return nil, apperr.BadRequest("placement %d: %q is placed twice at %q", i+1, pl.Block, pl.Position)
		}
		seen[k] = true
		if pl.Position == "" && slices.ContainsFunc(in, func(x Placement) bool { return x.Block == pl.Block && x.Position != "" }) {
			return nil, apperr.BadRequest("placement %d: %q is hidden and placed at the same time", i+1, pl.Block)
		}
	}
	// blocks go only to positions the template brings (those of a category
	// page and of the dashboard are the core's)
	if positions, ok := s.TemplatePositions(ctx, tpl); ok {
		for i, pl := range in {
			if pl.Position != "" && !CorePosition(pl.Position) && rowTemplate(level, tpl, pl) != "" && !slices.Contains(positions, pl.Position) {
				return nil, apperr.BadRequest("placement %d: the template %q has no position %q", i+1, tpl, pl.Position)
			}
		}
	}
	if err := s.checkFeatured(ctx, target, in); err != nil {
		return nil, err
	}
	before, err := s.placementsOf(ctx, level, target, tpl)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// one change of a level at a time
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('placements:' || $1 || ':' || $2))`, level, target); err != nil {
			return err
		}
		// the tiles of the dashboard belong to Appearance → Dashboard: whoever
		// arranges the website only as manager of category 0 keeps them as
		// they are (read again under the lock)
		if level == LevelSite && !perm.Has(ctx, "core.settings.manage") {
			now, err := placementsOfTx(ctx, tx, level, target, tpl)
			if err != nil {
				return err
			}
			if !sameDashboard(now.Placements, in) {
				return apperr.Forbidden("the tiles of the dashboard are arranged under Appearance → Dashboard (permission core.settings.manage)")
			}
		}
		// the rows read with placementsOf: those of this template (and the
		// dashboard tiles of the site or the own); the other templates keep theirs
		if _, err := tx.Exec(ctx, `DELETE FROM placements WHERE level=$1 AND target=$2 AND (level='template' OR template=$3 OR (level IN ('site', 'user') AND template='' AND position LIKE 'dashboard-%'))`, level, target, tpl); err != nil {
			return err
		}
		for _, pl := range in {
			if _, err := tx.Exec(ctx, `INSERT INTO placements(level, target, template, block, position, sort, required, options, include_pages, include_subcategories, updated_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
				level, target, rowTemplate(level, tpl, pl), pl.Block, pl.Position, pl.Sort, pl.Required, optionsJSON(pl.Options), pl.IncludePages, pl.IncludeSubcategories, nullID(ctx)); err != nil {
				return err
			}
		}
		return audit.Log(ctx, tx, "placements.set", "placements", 0, before, PlacementLevel{Level: level, Target: target, Template: tpl, Placements: in})
	})
	if err != nil {
		return nil, err
	}
	return s.placementsOf(ctx, level, target, tpl)
}

// sameDashboard reports whether two lists of placements have the same
// tiles of the dashboard (block, position, order, required, options).
func sameDashboard(a, b []Placement) bool {
	tiles := func(in []Placement) []string {
		var out []string
		for _, pl := range in {
			if strings.HasPrefix(pl.Position, DashboardPositionPrefix) {
				out = append(out, pl.Block+"@"+pl.Position+"#"+strconv.Itoa(pl.Sort)+"/"+strconv.FormatBool(pl.Required)+"/"+string(optionsJSON(pl.Options)))
			}
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(tiles(a), tiles(b))
}

// CorePosition: a position of the core that no template brings – those of
// the own dashboard (the dashboard belongs to the people). Blocks may
// always be placed there. The page of a category has the positions of a
// page the template brings (decision of the project owner, 30.11.2026).
func CorePosition(p string) bool {
	return strings.HasPrefix(p, DashboardPositionPrefix)
}

// rowTemplate is the template a stored placement belongs to: the tiles of
// the dashboard – the defaults and required tiles of the site and those of
// the own dashboard – to none (the dashboard has no positions of a
// template; decision 17 of the project owner, 30.11.2026: its settings are
// under Appearance → Dashboard, the same for every template).
func rowTemplate(level, tpl string, pl Placement) string {
	if (level == LevelUser || level == LevelSite) && strings.HasPrefix(pl.Position, DashboardPositionPrefix) {
		return ""
	}
	return tpl
}

// placementTemplate is the template whose placements a level edits: the
// level template is its own target; a template asked for must be one the
// wiki knows; without one, the template that applies there (the category's
// own or inherited, of an element its category's, otherwise the site's).
func (s *Service) placementTemplate(ctx context.Context, level, target, template string) (string, error) {
	if level == LevelTemplate {
		if template != "" && template != target {
			return "", apperr.BadRequest("the level template is the template %q itself", target)
		}
		return target, nil
	}
	if template != "" {
		if !blockRe.MatchString(template) || !(template == "core.basic" || s.knownOwner(template) || s.TemplateOK(ctx, template)) {
			return "", apperr.BadRequest("unknown template %q", template)
		}
		return template, nil
	}
	site := s.cfg.Get().UI.Template
	// the category whose template applies; the category Website (0) is a
	// category like the others and may have a template of its own
	var cat int64
	hasCat := false
	switch level {
	case LevelCategory:
		c, err := strconv.ParseInt(target, 10, 64)
		cat, hasCat = c, err == nil && c >= 0
	case LevelInstance:
		id, _ := strconv.ParseInt(target, 10, 64)
		// the permission to arrange the element was checked before
		c, err := s.ElementCategory(ctx, id, acl.View)
		if err != nil {
			return "", err
		}
		cat, hasCat = c, true
	}
	if hasCat {
		c, err := s.loadCategory(ctx, s.pool, cat, false)
		if err != nil {
			return "", err
		}
		if c.EffectiveTemplate != "" {
			return c.EffectiveTemplate, nil
		}
	}
	return site, nil
}

// ValidBlockID reports whether id has the form of a block id
// (plugin-id.name, optionally /instance).
func ValidBlockID(id string) bool { return blockRe.MatchString(id) }

// checkFeatured checks the default elements of a category: each must be an
// element of this category (a page of another category comes through an
// element of its own, decision of the project owner, 30.11.2026) that the
// caller may view (all at once). Readers see a default element only when
// they may view it too (it is loaded with their permissions).
func (s *Service) checkFeatured(ctx context.Context, target string, in []Placement) error {
	ids := []int64{}
	for _, pl := range in {
		if strings.HasPrefix(pl.Block, FeaturedBlockPrefix) && pl.Position != "" {
			id, _ := strconv.ParseInt(strings.TrimPrefix(pl.Block, FeaturedBlockPrefix), 10, 64)
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if max := limits.Value(s.cfg.Get(), limits.CategoryFeatured); int64(len(ids)) > max {
		return apperr.BadRequest("at most %d featured pages (expert setting %s)", max, limits.CategoryFeatured)
	}
	vis, err := s.VisibleElements(ctx, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !vis[id] {
			return apperr.BadRequest("featured page %d: not found", id)
		}
	}
	// acl: checked above (VisibleElements); only the category is compared
	var others int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM elements WHERE id = ANY($1) AND category_id::text <> $2`, ids, target).Scan(&others); err != nil {
		return err
	}
	if others > 0 {
		return apperr.BadRequest("a default element must be an element of this category")
	}
	return nil
}

// removeFeaturedTx removes the placements of an element as a default
// element (on the start page of its category), in the transaction that
// moves it to another category or puts it into the trash.
func removeFeaturedTx(ctx context.Context, tx db.Querier, elementID int64) error {
	_, err := tx.Exec(ctx, `DELETE FROM placements WHERE block = $1`, FeaturedBlockPrefix+strconv.FormatInt(elementID, 10))
	return err
}

// optionsJSON is the options of a placement as stored ({} when none).
func optionsJSON(o map[string]any) []byte {
	if len(o) == 0 {
		return []byte("{}")
	}
	b, _ := json.Marshal(o)
	return b
}
