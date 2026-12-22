package site_seo

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// importRedirect adds a redirect of the full import from the path of an
// old address of the source to an imported page or category, with the
// checks of one added by hand: the permission site.seo.manage, a path that
// is no address of the wiki or of a page, no chains, the limit.
func (s *site) importRedirect(ctx context.Context, in content.ImportedRedirect) error {
	if err := perm.Require(ctx, id+".manage"); err != nil {
		return err
	}
	from, err := cleanFrom(in.From)
	if err != nil {
		return err
	}
	if _, err := s.host.Content.Resolve(ctx, from); err == nil {
		return apperr.Conflict("redirect: %q is the address of a page", from)
	}
	if in.Test {
		return nil // the targets are written by the import only
	}
	var t target
	switch {
	case in.ElementID > 0:
		t, err = s.pageTarget(ctx, "e", in.ElementID)
	case in.CategoryID > 0:
		t, err = s.pageTarget(ctx, "c", in.CategoryID)
	default:
		err = apperr.BadRequest("redirect: %q has no target", from)
	}
	if err != nil {
		return err
	}
	tx, err := s.host.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := s.insert(ctx, tx, []newRedirect{{from: from, to: t, status: http.StatusMovedPermanently}}); err != nil {
		return err
	}
	var rid int64
	// acl: internal – site.seo.manage checked above
	if err := tx.QueryRow(ctx, `SELECT id FROM plugin_seo_redirects WHERE from_path = $1`, from).Scan(&rid); err != nil {
		return err
	}
	if err := audit.Log(ctx, tx, "redirect.import", "redirect", rid, nil, map[string]any{"run": in.Run, "from": from, "element": in.ElementID, "category": in.CategoryID}); err != nil {
		return err
	}
	if in.InTx != nil {
		if err := in.InTx(ctx, tx, rid); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// removeImportRedirects removes the redirects a run of the full import
// added (undoing the run, decision of 22.12.2026), with the permission
// site.seo.manage, each in the audit log with what it was.
func (s *site) removeImportRedirects(ctx context.Context, run int64, ids []int64) ([]map[string]any, error) {
	if err := perm.Require(ctx, id+".manage"); err != nil {
		return nil, err
	}
	var out []map[string]any
	err := db.Tx(ctx, s.host.DB, func(tx pgx.Tx) error {
		// acl: internal – site.seo.manage checked above
		rows, err := tx.Query(ctx, `DELETE FROM plugin_seo_redirects WHERE id = ANY($1)
			RETURNING id, from_path, target_element, target_category, status, hits`, ids)
		if err != nil {
			return err
		}
		type gone struct {
			ID       int64
			From     string
			Element  *int64
			Category *int64
			Status   int
			Hits     int64
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[gone])
		if err != nil {
			return err
		}
		for _, g := range list {
			before := map[string]any{"run": run, "from": g.From, "element": g.Element, "category": g.Category, "status": g.Status, "hits": g.Hits}
			if err := audit.Log(ctx, tx, "redirect.import_undo", "redirect", g.ID, before, nil); err != nil {
				return err
			}
			out = append(out, before)
		}
		return nil
	})
	return out, err
}
