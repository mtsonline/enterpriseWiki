package content

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// Spaces: in everyday words the top-level categories (and the personal
// spaces in the category Personal, see personal.go). Since 02.12.2026 they
// are categories like any other (decision of the project owner): every
// category has the settings below, inherited by its subcategories, and can
// be offered as a template for new categories. A space has no key of its
// own any more; its address is its path or a short URL.

// SpaceLink is a shortcut in the navigation of a space.
type SpaceLink struct {
	Label map[string]string `json:"label"`
	URL   string            `json:"url"`
}

// Space holds the settings of a category (stored in categories.space).
type Space struct {
	// OwnTree: the navigation shows only this space (with its shortcuts)
	OwnTree   bool        `json:"own_tree"`
	Shortcuts []SpaceLink `json:"shortcuts"`
	// AllowedTypes limits the element types (empty: all active types)
	AllowedTypes []string `json:"allowed_types"`
	// AllowedMacros limits the macros (empty: all active macros)
	AllowedMacros []string `json:"allowed_macros"`
	// Accent: color of links and buttons in the space (#rrggbb, contrast
	// at least 4.5:1 with white); Logo: picture of the wiki (files or media)
	Accent string `json:"accent"`
	Logo   string `json:"logo"`
	// Language of new elements ("" = the default language of the site)
	Language string `json:"language"`
	// IsTemplate: offered as template for new categories (not inherited)
	IsTemplate bool `json:"is_template"`
	// Personal: the owner of a personal space (set when it is created)
	Personal int64 `json:"personal,omitempty"`
	// Display: how the category page shows its pages (inherited as a whole
	// until a subcategory chooses its own; nil = as above)
	Display *CategoryDisplay `json:"display,omitempty"`
}

// SpaceInfo is the top-level category of a category (its space) with its
// texts and the settings that apply there.
type SpaceInfo struct {
	ID           int64             `json:"id"`
	Titles       map[string]string `json:"titles"`
	Descriptions map[string]string `json:"descriptions"`
	// Archived: read-only, out of navigation and search (directory: separately)
	Archived bool `json:"archived"`
	// CanManage: the caller may manage the page templates of the space
	// (core.templates.manage)
	CanManage bool `json:"can_manage"`
	// Member: the caller has own permissions here (as user, group or role)
	Member bool `json:"member"`
	// TreeRoot: the category the own navigation starts from (0: the space
	// itself or no own navigation; see effectiveSettings)
	TreeRoot int64 `json:"tree_root,omitempty"`
	Space
}

var (
	accentRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	logoRe   = regexp.MustCompile(`^/api/v1/(files|media)/[A-Za-z0-9._/-]{1,200}$`)
)

// contrastWithWhite is the WCAG contrast ratio of a #rrggbb color with white.
func contrastWithWhite(hex string) float64 {
	lin := func(i int) float64 {
		v, _ := strconv.ParseUint(hex[i:i+2], 16, 8)
		c := float64(v) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	l := 0.2126*lin(1) + 0.7152*lin(3) + 0.0722*lin(5)
	return 1.05 / (l + 0.05)
}

const maxShortcuts = 30

func (s *Service) loadSpace(ctx context.Context, top int64) (*SpaceInfo, error) {
	info := &SpaceInfo{ID: top}
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT c.titles, c.descriptions, c.space, c.archived_at IS NOT NULL FROM categories c LEFT JOIN categories p ON p.id = c.parent_id
		WHERE c.id=$1 AND (c.parent_id IS NULL OR p.personal_root) AND c.deleted_at IS NULL AND NOT c.site`, top).
		Scan(&info.Titles, &info.Descriptions, &raw, &info.Archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("space")
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(raw, &info.Space)
	info.CanManage = s.requirePart(ctx, top, "core.templates.manage") == nil
	info.Member = s.acl.Member(ctx, identity.From(ctx), top)
	if info.Shortcuts == nil {
		info.Shortcuts = []SpaceLink{}
	}
	if info.AllowedTypes == nil {
		info.AllowedTypes = []string{}
	}
	if info.AllowedMacros == nil {
		info.AllowedMacros = []string{}
	}
	return info, nil
}

// topOf returns the space of a category: its top-level category, or in the
// category Personal the personal space it is in.
func (s *Service) topOf(ctx context.Context, categoryID int64) (int64, error) {
	var top int64
	err := s.pool.QueryRow(ctx, `SELECT CASE WHEN r.personal_root AND nlevel(c.path) > 1 THEN split_part(c.path::text, '.', 2) ELSE split_part(c.path::text, '.', 1) END::bigint
		FROM categories c JOIN categories r ON r.id = split_part(c.path::text, '.', 1)::bigint WHERE c.id=$1`, categoryID).Scan(&top)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, apperr.NotFound("category")
	}
	return top, err
}

// SpaceOf returns the space of a category, nil when the caller may not
// view the space's top-level category (its name and links stay hidden).
func (s *Service) SpaceOf(ctx context.Context, categoryID int64) (*SpaceInfo, error) {
	if categoryID == SiteCategory {
		return nil, nil // the category Website is in no space
	}
	top, err := s.topOf(ctx, categoryID)
	if err != nil {
		return nil, err
	}
	if s.require(ctx, top, acl.View) != nil {
		return nil, nil
	}
	info, err := s.loadSpace(ctx, top)
	if err != nil {
		return nil, err
	}
	// the general settings apply as the category and its ancestors set them
	st, err := s.effectiveSettings(ctx, s.pool, categoryID)
	if err != nil {
		return nil, err
	}
	e := st.Effective
	info.OwnTree, info.Shortcuts, info.AllowedTypes, info.AllowedMacros = e.OwnTree, e.Shortcuts, e.AllowedTypes, e.AllowedMacros
	info.Accent, info.Logo, info.Language, info.TreeRoot = e.Accent, e.Logo, e.Language, st.TreeRoot
	return info, nil
}

func (s *Service) cleanSpace(in Space) (Space, error) {
	out := Space{OwnTree: in.OwnTree, IsTemplate: in.IsTemplate, Shortcuts: []SpaceLink{}, AllowedTypes: []string{}, AllowedMacros: []string{}}
	if len(in.Shortcuts) > maxShortcuts {
		return out, apperr.BadRequest("at most %d shortcuts", maxShortcuts)
	}
	for _, l := range in.Shortcuts {
		u := strings.TrimSpace(l.URL)
		if !safeLink(u) {
			return out, apperr.BadRequest("shortcut %q: use a path of the wiki (/…) or an http(s) address", u)
		}
		label := map[string]string{}
		for lang, v := range l.Label {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			if !s.validLang(lang) || utf8.RuneCountInString(v) > 100 {
				return out, apperr.BadRequest("shortcut label: unknown language or longer than 100 characters")
			}
			label[lang] = v
		}
		if len(label) == 0 {
			return out, apperr.BadRequest("shortcut %q needs a label", u)
		}
		out.Shortcuts = append(out.Shortcuts, SpaceLink{Label: label, URL: u})
	}
	for _, t := range in.AllowedTypes {
		if s.Type(t) == nil {
			return out, apperr.BadRequest("unknown or disabled element type %q", t)
		}
		if !slices.Contains(out.AllowedTypes, t) {
			out.AllowedTypes = append(out.AllowedTypes, t)
		}
	}
	if in.Accent != "" {
		if !accentRe.MatchString(in.Accent) {
			return out, apperr.BadRequest("accent: a color like #0b5cad")
		}
		if contrastWithWhite(in.Accent) < 4.5 {
			return out, apperr.BadRequest("accent %s is too light: it needs a contrast of at least 4.5:1 with white (WCAG)", in.Accent)
		}
		out.Accent = strings.ToLower(in.Accent)
	}
	if in.Logo != "" {
		if !logoRe.MatchString(in.Logo) || strings.Contains(in.Logo, "..") {
			return out, apperr.BadRequest("logo: choose a picture of the wiki (files or media library)")
		}
		out.Logo = in.Logo
	}
	for _, m := range in.AllowedMacros {
		if s.macro(m) == nil {
			return out, apperr.BadRequest("unknown or disabled block %q", m)
		}
		if !slices.Contains(out.AllowedMacros, m) {
			out.AllowedMacros = append(out.AllowedMacros, m)
		}
	}
	if in.Language != "" && !s.validLang(in.Language) {
		return out, apperr.BadRequest("language %q is not enabled", in.Language)
	}
	out.Language = in.Language
	if in.Display != nil {
		d, err := cleanDisplay(*in.Display)
		if err != nil {
			return out, err
		}
		out.Display = &d
	}
	return out, nil
}

// safeLink accepts paths of the wiki and http(s) addresses.
func safeLink(u string) bool {
	if u == "" || len(u) > 2000 || strings.ContainsAny(u, "\x00\r\n\t\\") {
		return false
	}
	if strings.HasPrefix(u, "/") {
		return !strings.HasPrefix(u, "//")
	}
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "https" || p.Scheme == "http") && p.Host != ""
}

// spaceAllows checks the element types allowed in a category (its own
// setting and those above, see effectiveSettings).
func (s *Service) spaceAllows(ctx context.Context, typ string, categoryID int64) error {
	st, err := s.effectiveSettings(ctx, s.pool, categoryID)
	if err != nil {
		return err
	}
	if a := st.Effective.AllowedTypes; len(a) > 0 && !slices.Contains(a, typ) {
		return apperr.BadRequest("element type %q is not allowed in this category", typ)
	}
	return nil
}

// spaceLanguage is the language of new elements in a category.
func (s *Service) spaceLanguage(ctx context.Context, categoryID int64) string {
	st, err := s.effectiveSettings(ctx, s.pool, categoryID)
	if err != nil || st.Effective.Language == "" || !s.validLang(st.Effective.Language) {
		return s.DefaultLanguage()
	}
	return st.Effective.Language
}

// SetArchived archives a category with everything below it (read-only for
// everybody, out of navigation and search) or restores it; needs Manage.
func (s *Service) SetArchived(ctx context.Context, id int64, on bool) (*Category, error) {
	if err := s.requirePart(ctx, id, "core.categories.archive"); err != nil {
		return nil, err
	}
	if err := notSite(id, errSiteArchive); err != nil {
		return nil, err
	}
	if err := s.notPersonal(ctx, id, false, errPersonalArchive); err != nil {
		return nil, err
	}
	q := `UPDATE categories SET archived_at = now(), updated_at = now() WHERE id=$1 AND deleted_at IS NULL AND archived_at IS NULL`
	if !on {
		q = `UPDATE categories SET archived_at = NULL, updated_at = now() WHERE id=$1 AND deleted_at IS NULL`
	}
	var noted int64
	changed := false
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q, id)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		changed = true
		event := "category.archive"
		if !on {
			event = "category.unarchive"
		}
		return s.andNote(ctx, tx, &noted, "update", "category", id, audit.Log(ctx, tx, event, "category", id, nil, nil))
	})
	if err != nil {
		return nil, err
	}
	if changed {
		s.aclChanged(ctx)
		s.fireNoted(ctx, noted, "update", "category", id)
	}
	return s.GetCategory(ctx, id)
}

// notArchived refuses changes of the structure below archived categories.
func (s *Service) notArchived(ctx context.Context, categoryID int64) error {
	if categoryID != 0 && s.acl.Archived(ctx, categoryID) {
		return apperr.BadRequest("the category is archived (read-only); restore it first")
	}
	return nil
}

// NewFromTemplate creates a category from a category offered as template.
type NewFromTemplate struct {
	TemplateID int64 `json:"template_id"`
	// ParentID: where the new category goes (0 = the top level)
	ParentID int64             `json:"parent_id"`
	Titles   map[string]string `json:"titles"`
	// WithPages copies the pages too (else only the structure: categories,
	// permissions, settings and the page templates of the category)
	WithPages bool `json:"with_pages"`
}

// CreateCategoryFrom creates a new category from a category offered as
// template (any category since 02.12.2026): structure, permissions,
// website template, settings and page templates; optionally its pages. It
// needs View on the template and the permission to create at the parent
// (the checks of copying a category).
func (s *Service) CreateCategoryFrom(ctx context.Context, in NewFromTemplate) (*Category, error) {
	var raw []byte
	var descs map[string]string
	err := s.pool.QueryRow(ctx, `SELECT space, descriptions FROM categories WHERE id=$1 AND deleted_at IS NULL AND NOT site`, in.TemplateID).Scan(&raw, &descs)
	var sp Space
	_ = json.Unmarshal(raw, &sp)
	if err != nil || !sp.IsTemplate || s.require(ctx, in.TemplateID, acl.View) != nil {
		return nil, apperr.NotFound("category template")
	}
	titles, err := s.normalizeTexts(in.Titles, 200, true)
	if err != nil {
		return nil, err
	}
	c, err := s.duplicateCategory(ctx, in.TemplateID, in.ParentID, in.WithPages) // checks the permissions at the parent
	if err != nil {
		return nil, err
	}
	// (the copy is no template itself, see duplicateCategory)
	_, err = s.UpdateCategory(ctx, c.ID, CategoryInput{Titles: titles, Descriptions: descs})
	if err == nil {
		_, err = s.pool.Exec(ctx, `INSERT INTO element_templates(name, description, kind, type, lang, title, body, tags, space_id, created_by, variables)
			SELECT name, description, kind, type, lang, title, body, tags, $2, $3, variables FROM element_templates WHERE space_id=$1`, in.TemplateID, c.ID, nullID(ctx))
	}
	if err != nil {
		// do not leave a half-made category behind
		_, _ = s.pool.Exec(ctx, `DELETE FROM categories WHERE path <@ (SELECT path FROM categories WHERE id=$1)`, c.ID)
		s.aclChanged(ctx)
		return nil, err
	}
	_ = audit.Log(ctx, s.pool, "category.from_template", "category", c.ID, nil, map[string]any{"template": in.TemplateID, "parent": in.ParentID, "pages": in.WithPages})
	return s.GetCategory(ctx, c.ID)
}

// CategoryTemplates lists the categories offered as templates that the
// caller may view (for "New category from template").
func (s *Service) CategoryTemplates(ctx context.Context) ([]Category, error) {
	rows, err := s.pool.Query(ctx, `SELECT id FROM categories WHERE deleted_at IS NULL AND NOT site AND (space->>'is_template')::boolean IS TRUE ORDER BY path LIMIT $1`, CategoryTemplatesMax)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	if ids, err = s.acl.Filter(ctx, identity.From(ctx), ids, acl.View); err != nil {
		return nil, err
	}
	return s.CategoriesByID(ctx, ids)
}

// CategoryTemplatesMax is the most templates the choice offers.
const CategoryTemplatesMax = 500

type personalSpaceKey struct{}

// CreatePersonalSpace creates the personal space of the caller (permission
// core.spaces.personal; one per person) or returns the existing one; created
// tells which. It is a subcategory of the category Personal (personal.go);
// only its owner has permissions until they share it.
func (s *Service) CreatePersonalSpace(ctx context.Context) (space *Category, created bool, err error) {
	p := identity.From(ctx)
	if p == nil || p.ID() <= 0 {
		return nil, false, apperr.ErrUnauthorized
	}
	if err := perm.Require(ctx, "core.spaces.personal"); err != nil {
		return nil, false, err
	}
	owner := strconv.FormatInt(p.ID(), 10)
	existing := func() (*Category, bool, error) {
		var id int64
		if err := s.pool.QueryRow(ctx, `SELECT id FROM categories WHERE deleted_at IS NULL AND space->>'personal' = $1`, owner).Scan(&id); err != nil {
			return nil, false, err
		}
		c, err := s.GetCategory(ctx, id)
		return c, false, err
	}
	sp, _, err := existing()
	if err == nil {
		return sp, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, err
	}
	name := p.DisplayName
	if name == "" {
		name = p.Username
	}
	titles := map[string]string{}
	for _, l := range s.Languages() {
		titles[l] = name
	}
	if err := s.EnsurePersonalCategory(ctx); err != nil {
		return nil, false, err
	}
	root, err := s.personalRoot(ctx)
	if err != nil {
		return nil, false, err
	}
	c, err := s.CreateCategory(context.WithValue(ctx, personalSpaceKey{}, true), CategoryInput{ParentID: &root, Titles: titles})
	if err != nil {
		return nil, false, err
	}
	raw, _ := json.Marshal(Space{OwnTree: true, Personal: p.ID(), Shortcuts: []SpaceLink{}, AllowedTypes: []string{}})
	if _, err := s.pool.Exec(ctx, `UPDATE categories SET space=$2 WHERE id=$1`, c.ID, raw); err != nil {
		_, _ = s.pool.Exec(ctx, `DELETE FROM categories WHERE id=$1`, c.ID)
		// a second request of the same person was faster (unique index
		// categories_personal): theirs is the space
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23505" {
			return existing()
		}
		return nil, false, err
	}
	_ = audit.Log(ctx, s.pool, "space.personal", "category", c.ID, nil, nil)
	c, err = s.GetCategory(ctx, c.ID)
	return c, err == nil, err
}

// Member reports whether the caller has rules of their own (as a person, a
// group or a role) on a category or above it.
func (s *Service) Member(ctx context.Context, categoryID int64) bool {
	return s.acl.Member(ctx, identity.From(ctx), categoryID)
}

// spaceMacros returns the macros allowed in a category (nil: all; see
// effectiveSettings).
func (s *Service) spaceMacros(ctx context.Context, categoryID int64) []string {
	if categoryID == 0 {
		return nil
	}
	st, err := s.effectiveSettings(ctx, s.pool, categoryID)
	if err != nil || len(st.Effective.AllowedMacros) == 0 {
		return nil
	}
	return st.Effective.AllowedMacros
}

// SpaceBrief is a space as a list of spaces shows it (macro spacelist).
type SpaceBrief struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Logo        string `json:"logo"`
	Archived    bool   `json:"archived"`
	Personal    bool   `json:"personal"`
}

// SpaceListMax is the most spaces a list of spaces shows.
const SpaceListMax = 200

// SpaceList lists the spaces the caller may view – the top-level
// categories, without the category Personal; archived ones and the personal
// spaces in it only if asked –, not hidden ones, in the order of the
// navigation, in one query and one check of the permissions.
func (s *Service) SpaceList(ctx context.Context, lang string, archived, personal bool, max int) ([]SpaceBrief, error) {
	max = min(max, SpaceListMax)
	rows, err := s.pool.Query(ctx, `SELECT c.id, c.titles, c.descriptions, COALESCE(c.space->>'logo', ''), c.archived_at IS NOT NULL,
			COALESCE((c.space->>'personal')::bigint, 0) > 0
		FROM categories c LEFT JOIN categories p ON p.id = c.parent_id
		WHERE c.deleted_at IS NULL AND NOT c.hidden AND NOT c.site AND NOT c.personal_root AND ($1 OR c.archived_at IS NULL)
			AND (c.parent_id IS NULL OR ($2 AND p.personal_root AND c.space ? 'personal'))
		ORDER BY c.parent_id IS NOT NULL, c.position, c.id LIMIT 2000`, archived, personal)
	if err != nil {
		return nil, err
	}
	type row struct {
		b      SpaceBrief
		titles map[string]string
		descs  map[string]string
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.b.ID, &x.titles, &x.descs, &x.b.Logo, &x.b.Archived, &x.b.Personal)
	})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(all))
	for i, x := range all {
		ids[i] = x.b.ID
	}
	if ids, err = s.acl.Filter(ctx, identity.From(ctx), ids, acl.View); err != nil {
		return nil, err
	}
	ok := make(map[int64]bool, len(ids))
	for _, id := range ids {
		ok[id] = true
	}
	out := []SpaceBrief{}
	for _, x := range all {
		if !ok[x.b.ID] || len(out) >= max {
			continue
		}
		x.b.Title = firstText(x.titles, lang, s.DefaultLanguage())
		x.b.Description = firstText(x.descs, lang, s.DefaultLanguage())
		if !logoRe.MatchString(x.b.Logo) {
			x.b.Logo = ""
		}
		out = append(out, x.b)
	}
	return out, nil
}
