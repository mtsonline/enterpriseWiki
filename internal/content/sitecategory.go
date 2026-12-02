package content

import (
	"context"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// The category "Website" (category 0; decisions of the project owner,
// 01.12.2026): a real category beside the tree for what belongs to the
// whole website. Everything can be in it, pages too, with permissions,
// trash, versions and audit like in any category. Its rules apply to every
// category without rules on its path (acl.SiteCategory); by default it has
// none, so only the administration sees it. It is hidden, has no parent and
// cannot be deleted, moved, copied, archived, shown or made a space. In
// this code base the parent 0 means "the top level", so nothing can be
// created below it either.

// SiteCategory is the id of the category "Website".
const SiteCategory = acl.SiteCategory

var (
	errSiteDelete  = apperr.BadRequest("the category Website cannot be deleted")
	errSiteMove    = apperr.BadRequest("the category Website cannot be moved")
	errSiteCopy    = apperr.BadRequest("the category Website cannot be copied")
	errSiteArchive = apperr.BadRequest("the category Website cannot be archived")
	errSiteSpace   = apperr.BadRequest("the category Website cannot be a space")
	errSiteShown   = apperr.BadRequest("the category Website stays hidden from the tree")
)

// notSite returns err for the category Website and nil for every other one.
func notSite(id int64, err error) error {
	if id == SiteCategory {
		return err
	}
	return nil
}

// EnsureSiteCategory creates the category Website if it does not exist (at
// every start and after the site is reset). It never changes an existing
// one: its titles, rules and content belong to the administration.
func EnsureSiteCategory(ctx context.Context, q db.Querier) error {
	_, err := q.Exec(ctx, `INSERT INTO categories(id, path, titles, hidden, site)
		VALUES ($1, text2ltree($2::text), '{"en": "Website", "de": "Website"}', true, true)
		ON CONFLICT DO NOTHING`, SiteCategory, "0")
	return err
}
