package content

import (
	"context"
	"errors"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// Groups of a category (decision of the owner of 04.12.2026): whoever has
// the part core.categories.members of a category creates groups there and
// adds and removes their members. Such a group is used in its category
// (scope category), also below it (subtree) or, with core.groups.publish,
// on the whole site (global). It is always local, never has roles (the
// database refuses them, see group_roles_site_groups_only) and goes with
// its category when that is deleted for good (categories_drop_groups).
// Sign-in providers and directories never touch it: they find groups by
// name only among the groups of the site.

// Scopes of a group of a category.
const (
	GroupScopeCategory = "category"
	GroupScopeSubtree  = "subtree"
	GroupScopeGlobal   = "global"
)

// GroupPublishPerm is the global permission to use a group of a category on
// the whole site (part of core.groups.manage).
const GroupPublishPerm = "core.groups.publish"

// CategoryGroup is a group of a category with its members.
type CategoryGroup struct {
	ID          int64         `json:"id"`
	CategoryID  int64         `json:"category_id"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Scope       string        `json:"scope"`
	Members     []GroupMember `json:"members"`
}

// GroupMember is a member of a group of a category.
type GroupMember struct {
	ID          int64  `json:"id"`
	DisplayName string `json:"display_name"`
}

// CategoryGroupInput creates or changes a group of a category.
type CategoryGroupInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Scope       string `json:"scope"`
}

// place is where a rule is given: a category (cat -1: none, a new
// top-level category) or, with below, a new category below cat.
type place struct {
	cat   int64
	below bool
}

// categoryGroupUsable decides for a group whether it may be named in a rule
// at place: handled is false for a group of the site (the normal checks
// apply). A group of a category of this site counts in its category (scope
// category), also below it (subtree) or everywhere (global, then also the
// normal checks of the site apply); a group of another site never.
func (s *Service) categoryGroupUsable(ctx context.Context, at place, id int64) (handled bool, err error) {
	var cat int64
	var scope string
	var here bool
	// acl: internal – which category a group belongs to (the rule's own permission was checked by the caller)
	err = s.pool.QueryRow(ctx, `SELECT category_id, scope, category_site = current_schema() FROM groups
		WHERE id=$1 AND category_id IS NOT NULL`, id).Scan(&cat, &scope, &here)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	if !here {
		return true, SubjectUnavailable("group", id)
	}
	switch scope {
	case GroupScopeGlobal:
		return false, nil
	case GroupScopeCategory:
		if at.cat == cat && !at.below {
			return true, nil
		}
	case GroupScopeSubtree:
		if at.cat >= 0 {
			var inside bool
			// acl: internal – is the place in the subtree of the group's category
			if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM categories g JOIN categories c ON c.path <@ g.path
				WHERE g.id=$1 AND c.id=$2)`, cat, at.cat).Scan(&inside); err != nil {
				return true, err
			}
			if inside {
				return true, nil
			}
		}
	}
	return true, apperr.BadRequest("this group belongs to a category and can only be used there")
}

func checkGroupInput(in *CategoryGroupInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 100 {
		return apperr.BadRequest("the name of a group has 1 to 100 characters")
	}
	if strings.Contains(in.Name, " / ") {
		return apperr.BadRequest("the name of a group may not contain %q", " / ")
	}
	if utf8.RuneCountInString(in.Description) > 500 {
		return apperr.BadRequest("the description of a group has at most 500 characters")
	}
	switch in.Scope {
	case "":
		in.Scope = GroupScopeCategory
	case GroupScopeCategory, GroupScopeSubtree, GroupScopeGlobal:
	default:
		return apperr.BadRequest("scope must be category, subtree or global")
	}
	return nil
}

// CategoryGroups lists the groups of a category with their members (part
// core.categories.members).
func (s *Service) CategoryGroups(ctx context.Context, categoryID int64) ([]CategoryGroup, error) {
	if err := s.requirePart(ctx, categoryID, "core.categories.members"); err != nil {
		return nil, err
	}
	// acl: checked above (requirePart)
	rows, err := s.pool.Query(ctx, `SELECT g.id, g.category_id, g.name, g.description, g.scope,
		COALESCE((SELECT json_agg(json_build_object('id', u.id, 'display_name', u.display_name) ORDER BY lower(u.display_name), u.id)
			FROM user_groups ug JOIN users u ON u.id = ug.user_id WHERE ug.group_id = g.id), '[]')
		FROM groups g WHERE g.category_site = current_schema() AND g.category_id = $1 ORDER BY lower(g.name)`, categoryID)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (CategoryGroup, error) {
		var g CategoryGroup
		return g, r.Scan(&g.ID, &g.CategoryID, &g.Name, &g.Description, &g.Scope, &g.Members)
	})
	if out == nil {
		out = []CategoryGroup{}
	}
	return out, err
}

// CreateCategoryGroup creates a group of a category (part
// core.categories.members; scope global also core.groups.publish).
func (s *Service) CreateCategoryGroup(ctx context.Context, categoryID int64, in CategoryGroupInput) (*CategoryGroup, error) {
	if err := s.requirePart(ctx, categoryID, "core.categories.members"); err != nil {
		return nil, err
	}
	if err := checkGroupInput(&in); err != nil {
		return nil, err
	}
	if categoryID == SiteCategory {
		return nil, apperr.BadRequest("the category Website has no groups of its own: groups of the site are managed in the administration")
	}
	if err := s.notArchived(ctx, categoryID); err != nil {
		return nil, err
	}
	if in.Scope == GroupScopeGlobal {
		if err := perm.Require(ctx, GroupPublishPerm); err != nil {
			return nil, err
		}
	}
	g := &CategoryGroup{CategoryID: categoryID, Name: in.Name, Description: in.Description, Scope: in.Scope, Members: []GroupMember{}}
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		// acl: internal – row lock of the category after requirePart (counting its groups)
		if _, err := tx.Exec(ctx, `SELECT 1 FROM categories WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, categoryID); err != nil {
			return err
		}
		var n int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM groups WHERE category_site = current_schema() AND category_id = $1`, categoryID).Scan(&n); err != nil {
			return err
		}
		if max := limits.Value(s.cfg.Get(), limits.CategoryGroups); n >= max {
			return apperr.BadRequest("at most %d groups per category (expert setting %s)", max, limits.CategoryGroups)
		}
		err := tx.QueryRow(ctx, `INSERT INTO groups(name, description, category_site, category_id, scope)
			VALUES ($1, $2, current_schema(), $3, $4) RETURNING id`, in.Name, in.Description, categoryID, in.Scope).Scan(&g.ID)
		if db.IsUniqueViolation(err) {
			return apperr.Conflict("the category has a group %q already", in.Name)
		}
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, "category.group.create", "category", categoryID, nil, map[string]any{"group": g.ID, "name": g.Name, "scope": g.Scope})
	})
	if err != nil {
		return nil, err
	}
	return g, nil
}

// categoryGroup loads a group of a category of this site and checks the part
// core.categories.members there.
func (s *Service) categoryGroup(ctx context.Context, id int64) (*CategoryGroup, error) {
	var g CategoryGroup
	// acl: checked below (requirePart on its category)
	err := s.pool.QueryRow(ctx, `SELECT id, category_id, name, description, scope FROM groups
		WHERE id=$1 AND category_site = current_schema() AND category_id IS NOT NULL`, id).Scan(&g.ID, &g.CategoryID, &g.Name, &g.Description, &g.Scope)
	if errors.Is(err, pgx.ErrNoRows) {
		if identity.From(ctx) == nil {
			return nil, apperr.ErrUnauthorized
		}
		return nil, apperr.NotFound("group")
	}
	if err != nil {
		return nil, err
	}
	if err := s.requirePart(ctx, g.CategoryID, "core.categories.members"); err != nil {
		if errors.Is(err, apperr.ErrForbidden) {
			return nil, apperr.NotFound("group") // nothing about groups of categories one does not manage
		}
		return nil, err
	}
	return &g, nil
}

// UpdateCategoryGroup changes name, description and scope of a group of a
// category. Publishing it for the site or taking that back needs
// core.groups.publish; a narrower scope is refused while rules outside it
// still name the group.
func (s *Service) UpdateCategoryGroup(ctx context.Context, id int64, in CategoryGroupInput) (*CategoryGroup, error) {
	g, err := s.categoryGroup(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := checkGroupInput(&in); err != nil {
		return nil, err
	}
	if (in.Scope == GroupScopeGlobal) != (g.Scope == GroupScopeGlobal) {
		if err := perm.Require(ctx, GroupPublishPerm); err != nil {
			return nil, err
		}
	}
	before := *g
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		// acl: internal – row lock of the group after categoryGroup
		if _, err := tx.Exec(ctx, `SELECT 1 FROM groups WHERE id=$1 FOR UPDATE`, id); err != nil {
			return err
		}
		if n, err := groupUsesOutside(ctx, tx, g, in.Scope); err != nil {
			return err
		} else if n > 0 {
			return apperr.Conflict("%d rules outside the new scope name this group: remove them first", n)
		}
		_, err := tx.Exec(ctx, `UPDATE groups SET name=$2, description=$3, scope=$4 WHERE id=$1`, id, in.Name, in.Description, in.Scope)
		if db.IsUniqueViolation(err) {
			return apperr.Conflict("the category has a group %q already", in.Name)
		}
		if err != nil {
			return err
		}
		g.Name, g.Description, g.Scope = in.Name, in.Description, in.Scope
		return audit.Log(ctx, tx, "category.group.update", "category", g.CategoryID,
			map[string]any{"group": id, "name": before.Name, "scope": before.Scope}, map[string]any{"group": id, "name": g.Name, "scope": g.Scope})
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return s.withMembers(ctx, g)
}

// groupUsesOutside counts the rules naming group g outside scope (rules of
// categories, pages and instances): a narrower scope would leave them
// behind.
func groupUsesOutside(ctx context.Context, tx pgx.Tx, g *CategoryGroup, scope string) (int64, error) {
	if scope == GroupScopeGlobal {
		return 0, nil
	}
	// the categories where the group may be used with scope
	inside := `SELECT c.id FROM categories c WHERE c.id = $2`
	if scope == GroupScopeSubtree {
		inside = `SELECT c.id FROM categories c JOIN categories g ON c.path <@ g.path WHERE g.id = $2`
	}
	var n int64
	// acl: internal – counting rules for the check of the scope
	err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM acl_rules WHERE subject_type='group' AND subject_id=$1 AND category_id NOT IN (`+inside+`)) +
		(SELECT count(*) FROM element_rules r JOIN elements e ON e.id = r.element_id
			WHERE r.subject_type='group' AND r.subject_id=$1 AND e.category_id NOT IN (`+inside+`)) +
		(SELECT count(*) FROM instance_rules r JOIN elements e ON e.id = r.element_id
			WHERE r.subject_type='group' AND r.subject_id=$1 AND e.category_id NOT IN (`+inside+`))`, g.ID, g.CategoryID).Scan(&n)
	return n, err
}

func (s *Service) withMembers(ctx context.Context, g *CategoryGroup) (*CategoryGroup, error) {
	// acl: checked by the caller (categoryGroup)
	err := s.pool.QueryRow(ctx, `SELECT COALESCE((SELECT json_agg(json_build_object('id', u.id, 'display_name', u.display_name) ORDER BY lower(u.display_name), u.id)
		FROM user_groups ug JOIN users u ON u.id = ug.user_id WHERE ug.group_id = $1), '[]')`, g.ID).Scan(&g.Members)
	return g, err
}

// DeleteCategoryGroup deletes a group of a category and every rule that
// names it, in one transaction.
func (s *Service) DeleteCategoryGroup(ctx context.Context, id int64) error {
	g, err := s.categoryGroup(ctx, id)
	if err != nil {
		return err
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		for _, q := range []string{
			`DELETE FROM acl_rules WHERE subject_type='group' AND subject_id=$1`,
			`DELETE FROM element_rules WHERE subject_type='group' AND subject_id=$1`,
			`DELETE FROM instance_rules WHERE subject_type='group' AND subject_id=$1`,
			`DELETE FROM groups WHERE id=$1`,
		} {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		return audit.Log(ctx, tx, "category.group.delete", "category", g.CategoryID, map[string]any{"group": id, "name": g.Name}, nil)
	})
	if err != nil {
		return err
	}
	s.membersChanged(ctx)
	return nil
}

// guardGroupRules: a group of a category can get rules elsewhere (scope
// subtree or global): whoever adds a member must have every right those
// rules give outside the category, or an addition would give more than
// they have (decision of the project owner, 10.12.2026). Inside the
// category, the members of its groups are theirs to choose (04.12.2026).
// Administrators have all.
func (s *Service) guardGroupRules(ctx context.Context, groupID, categoryID int64) error {
	p := identity.From(ctx)
	if p.Admin() {
		return nil
	}
	where := "the permission rules (not checked)"
	if s.ruleGuard != nil {
		var err error
		if where, err = s.ruleGuard(ctx, p, &identity.Principal{UserID: math.MaxInt64, Groups: []int64{groupID}}, categoryID); err != nil {
			return err
		}
	}
	if where != "" {
		return apperr.Forbidden("the group gives rights in %s that you do not have", where)
	}
	return nil
}

// SetCategoryGroupMember adds (member) or removes a person. A new member
// must be someone the caller may choose (the rules for finding people).
func (s *Service) SetCategoryGroupMember(ctx context.Context, id, userID int64, member bool) error {
	g, err := s.categoryGroup(ctx, id)
	if err != nil {
		return err
	}
	if member {
		if err := s.subjectChoosable(ctx, place{cat: g.CategoryID}, "user", userID); err != nil {
			return err
		}
		if err := s.guardGroupRules(ctx, id, g.CategoryID); err != nil {
			return err
		}
	}
	changed := false
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		var tag interface{ RowsAffected() int64 }
		var err error
		if member {
			tag, err = tx.Exec(ctx, `INSERT INTO user_groups(user_id, group_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, userID, id)
		} else {
			tag, err = tx.Exec(ctx, `DELETE FROM user_groups WHERE user_id=$1 AND group_id=$2`, userID, id)
		}
		if err != nil {
			return err
		}
		if changed = tag.RowsAffected() > 0; !changed {
			return nil
		}
		action := "category.group.member_add"
		if !member {
			action = "category.group.member_remove"
		}
		return audit.Log(ctx, tx, action, "category", g.CategoryID, nil, map[string]int64{"group": id, "user": userID})
	})
	if err != nil {
		return err
	}
	if changed {
		s.membersChanged(ctx)
	}
	return nil
}

// membersChanged renews the accounts (their groups) and the permission
// snapshot after a change of groups.
func (s *Service) membersChanged(ctx context.Context) {
	s.bus.Publish(ctx, "auth", "")
	s.aclChanged(ctx)
}

// UsableGroup is a group of a category that rules at a place may name.
type UsableGroup struct {
	ID          int64             `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Scope       string            `json:"scope"`
	CategoryID  int64             `json:"category_id"`
	Category    map[string]string `json:"category"` // titles of the category of the group
}

// UsableCategoryGroups lists the groups of categories that rules in category
// id may name besides the groups of the site: those of id itself and those of
// the categories above it with scope subtree (View on id). Published groups
// are groups of the site (auth.Service.ListGroups).
func (s *Service) UsableCategoryGroups(ctx context.Context, id int64) ([]UsableGroup, error) {
	if err := s.require(ctx, id, acl.View); err != nil {
		return nil, err
	}
	// acl: checked above (View on the category; the groups belong to it or to a category above it)
	rows, err := s.pool.Query(ctx, `SELECT g.id, g.name, g.description, g.scope, g.category_id, a.titles
		FROM categories c JOIN categories a ON c.path <@ a.path
		JOIN groups g ON g.category_site = current_schema() AND g.category_id = a.id
		WHERE c.id = $1 AND (g.scope = 'subtree' OR (g.scope = 'category' AND a.id = c.id))
		ORDER BY nlevel(a.path) DESC, lower(g.name)`, id)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (UsableGroup, error) {
		var g UsableGroup
		return g, r.Scan(&g.ID, &g.Name, &g.Description, &g.Scope, &g.CategoryID, &g.Category)
	})
	if out == nil {
		out = []UsableGroup{}
	}
	return out, err
}

// VisibleCategoryTitles returns the titles of those of the categories the
// caller may view (for naming the category of a published group: a hidden
// category keeps its name).
func (s *Service) VisibleCategoryTitles(ctx context.Context, ids []int64) (map[int64]map[string]string, error) {
	return s.visibleCategoryTitles(ctx, ids)
}

// SiteGroupsAt checks the groups of a use at category cat outside the rules
// (sharing, assigned watches, people of a workflow step …): a group of a
// category must apply at cat, otherwise the answer is the same as for a
// group the caller may not choose. It returns the other groups – those of
// the site and published ones – for the checks of the site
// (auth.Service.SubjectsVisible). One query for all groups.
func (s *Service) SiteGroupsAt(ctx context.Context, cat int64, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return ids, nil
	}
	// acl: internal – which of the groups belong to a category and whether cat lies where they apply
	rows, err := s.pool.Query(ctx, `SELECT g.id, g.scope, g.category_site = current_schema(),
		g.category_id = $2,
		EXISTS (SELECT 1 FROM categories gc JOIN categories c ON c.path <@ gc.path WHERE gc.id = g.category_id AND c.id = $2)
		FROM groups g WHERE g.id = ANY($1) AND g.category_id IS NOT NULL`, ids, cat)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	handled := map[int64]bool{}
	for rows.Next() {
		var id int64
		var scope string
		var here, same, inside bool
		if err := rows.Scan(&id, &scope, &here, &same, &inside); err != nil {
			return nil, err
		}
		switch {
		case !here:
			return nil, SubjectUnavailable("group", id)
		case scope == GroupScopeGlobal:
			continue // the checks of the site
		case scope == GroupScopeCategory && same, scope == GroupScopeSubtree && inside:
			handled[id] = true
		default:
			return nil, apperr.BadRequest("this group belongs to a category and can only be used there")
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	site := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !handled[id] {
			site = append(site, id)
		}
	}
	return site, nil
}

// TargetCategory returns the category of a target ("category": itself,
// "element": the category of the page) for checking where a group of a
// category applies; 404 for one that does not exist.
func (s *Service) TargetCategory(ctx context.Context, target string, id int64) (int64, error) {
	switch target {
	case "category":
		return id, nil
	case "element":
		var cat int64
		// acl: internal – only the category of the target, for the scope of a group (the caller's own checks follow)
		if err := s.pool.QueryRow(ctx, `SELECT category_id FROM elements WHERE id=$1 AND deleted_at IS NULL`, id).Scan(&cat); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, apperr.NotFound("element")
			}
			return 0, err
		}
		return cat, nil
	}
	return 0, apperr.BadRequest("target_type must be category or element")
}

// CategoryGroupsAmong returns those of ids that are groups of a category.
func (s *Service) CategoryGroupsAmong(ctx context.Context, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id FROM groups WHERE id = ANY($1) AND category_id IS NOT NULL ORDER BY id`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// ImportCategoryGroup creates a group of a category for the full import
// (decision of the project owner of 21.12.2026: a group of the source that
// matches no group becomes a group of the category the import goes into,
// valid below it too), or finishes one an interrupted run created: the
// description marks it as the run's own. Members are added one by one where
// they may be chosen there; skipped returns the others. In the test run
// only the part core.categories.members is checked.
func (s *Service) ImportCategoryGroup(ctx context.Context, categoryID int64, name, marker string, members []int64, test bool) (id int64, skipped []int64, err error) {
	if err := s.requirePart(ctx, categoryID, "core.categories.members"); err != nil {
		return 0, nil, err
	}
	in := CategoryGroupInput{Name: name, Description: marker, Scope: GroupScopeSubtree}
	if err := checkGroupInput(&in); err != nil {
		return 0, nil, err
	}
	if test {
		return 0, nil, nil
	}
	// acl: checked above (requirePart) – a group this run created before
	err = s.pool.QueryRow(ctx, `SELECT id FROM groups WHERE category_site = current_schema() AND category_id = $1 AND lower(name) = lower($2)
		AND description = $3`, categoryID, in.Name, marker).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		var g *CategoryGroup
		if g, err = s.CreateCategoryGroup(ctx, categoryID, in); err != nil {
			return 0, nil, err
		}
		id = g.ID
	} else if err != nil {
		return 0, nil, err
	}
	for _, uid := range members {
		if err := s.SetCategoryGroupMember(ctx, id, uid, true); err != nil {
			if st, _, _ := apperr.Status(err); st >= 500 {
				return id, skipped, err
			}
			skipped = append(skipped, uid)
		}
	}
	return id, skipped, nil
}
