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
// versions and audit like in any category. For permissions it is the
// administrative level above every top-level category (acl.SiteCategory):
// its rules apply everywhere and cannot be restricted below; it has none by
// default. Everybody opens it as the shell of the site (requireOpen); its
// pages show by their own element rules. It is hidden, has no parent and cannot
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

// requireOpen checks that the caller may open a category: View, except on
// the category Website. It is the shell of the site that everybody opens
// (its page "/", settings and overview, decision of the project owner,
// 02.12.2026): what it shows are only the elements the reader may view by
// their own rules, as everywhere (VisibleElements, CanElement). Its
// history, trash and everything else still need its permissions.
func (s *Service) requireOpen(ctx context.Context, id int64) error {
	if id == SiteCategory {
		return nil
	}
	return s.require(ctx, id, acl.View)
}

// errSiteEverybody: the rules of the category Website always apply and
// cannot be restricted below, so one for all signed-in people or for
// guests would open every category and every personal space (decision of
// the project owner, 02.12.2026). Access for everybody is given on the
// top-level categories.
var errSiteEverybody = apperr.BadRequest("the rules of the category Website apply everywhere and cannot be restricted: give them to people, groups or roles, and give access for everybody on the top-level categories")

// checkSiteSubject refuses a rule of the category Website for all
// signed-in people or for guests (errSiteEverybody).
func checkSiteSubject(categoryID int64, subjectType string) error {
	if categoryID == SiteCategory && (subjectType == "guest" || subjectType == "authenticated") {
		return errSiteEverybody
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

// requireTop checks one of the single permissions of the top level
// (core.categories.arrange_top, .delete_top): that permission, or managing
// the top level as a whole (requireTopLevel).
func (s *Service) requireTop(ctx context.Context, key string) error {
	if perm.Has(ctx, key) {
		return nil
	}
	return s.requireTopLevel(ctx)
}

// EnsureSiteCategory creates the category Website if it does not exist (at
// every start and after the site is reset), without rules: its rules are
// administrative rights that apply everywhere, so only administrators give
// them (decision of the project owner, 02.12.2026). It never changes an
// existing one: its titles, rules and content belong to the administration.
func EnsureSiteCategory(ctx context.Context, q db.Querier) error {
	_, err := q.Exec(ctx, `INSERT INTO categories(id, path, titles, hidden, site)
		VALUES ($1, text2ltree($2::text), '{"en": "Website", "de": "Website"}', true, true)
		ON CONFLICT DO NOTHING`, SiteCategory, "0")
	return err
}
