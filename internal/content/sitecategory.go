package content

import (
	"context"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// The category "Website" (category 0; decisions of the project owner,
// 01.12. and 02.12.2026): a real category for what belongs to the whole
// website. Everything can be in it, pages too, with permissions, trash,
// versions and audit like in any category. For permissions and placement it
// is the root above every top-level category (acl.SiteCategory): its rules
// apply to every category without rules on its path, and whoever manages it
// manages every category. By default signed-in people may view it (the
// basic setting of the whole wiki). It is hidden, has no parent and cannot
// be deleted, moved, copied, archived, shown or offered as a template. In this code
// base the parent 0 means "the top level", so nothing can be created below
// it either.

// SiteCategory is the id of the category "Website".
const SiteCategory = acl.SiteCategory

var (
	errSiteDelete   = apperr.BadRequest("the category Website cannot be deleted")
	errSiteMove     = apperr.BadRequest("the category Website cannot be moved")
	errSiteCopy     = apperr.BadRequest("the category Website cannot be copied")
	errSiteArchive  = apperr.BadRequest("the category Website cannot be archived")
	errSiteTemplate = apperr.BadRequest("the category Website cannot be a template")
	errSiteShown    = apperr.BadRequest("the category Website stays hidden from the tree")
)

// notSite returns err for the category Website and nil for every other one.
func notSite(id int64, err error) error {
	if id == SiteCategory {
		return err
	}
	return nil
}

// requireTopLevel checks that the caller may manage the top level (create,
// move, copy, reorder, delete and restore top-level categories): the global
// management of categories or Manage on the category Website, which is the
// root above them (decision of the project owner, 02.12.2026).
func (s *Service) requireTopLevel(ctx context.Context) error {
	if perm.Has(ctx, "core.categories.admin") || s.require(ctx, SiteCategory, acl.Manage) == nil {
		return nil
	}
	return perm.Require(ctx, "core.categories.admin")
}

// EnsureSiteCategory creates the category Website if it does not exist (at
// every start and after the site is reset), with its default rule: signed-in
// people may view it, and so every category without rules of its own
// (decision of the project owner, 02.12.2026). It never changes an existing
// one: its titles, rules and content belong to the administration.
func EnsureSiteCategory(ctx context.Context, q db.Querier) error {
	_, err := q.Exec(ctx, `WITH site AS (
			INSERT INTO categories(id, path, titles, hidden, site)
			VALUES ($1, text2ltree($2::text), '{"en": "Website", "de": "Website"}', true, true)
			ON CONFLICT DO NOTHING RETURNING id)
		INSERT INTO acl_rules(category_id, subject_type, permissions) SELECT id, 'authenticated', $3 FROM site`,
		SiteCategory, "0", int(acl.View))
	return err
}
