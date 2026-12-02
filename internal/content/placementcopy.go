package content

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// PlacementCopy says what taking over the placements of one template for
// another did: how many placements were copied and how many were left out
// because the new template does not have their position.
type PlacementCopy struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Copied  int    `json:"copied"`
	Skipped int    `json:"skipped"`
}

// PlacementCounts is, per template, how many placements it has (those of
// every level but its own defaults). A template without any shows its
// defaults only, so on a switch to it the wiki offers to take over those of
// the template before it.
func (s *Service) PlacementCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT template, count(*) FROM placements WHERE template <> '' AND level <> $1 GROUP BY template ORDER BY template LIMIT $2`, LevelTemplate, maxTemplateUsage)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// CopyPlacements takes over the placements of the template from for the
// template to (decision of the project owner, 29.11.2026: when a template
// is switched to that has none yet). Every level is copied – website,
// element types, categories, pages, personal placements – but not the
// defaults of the template itself. A placement at a position the new
// template does not have is left out (counted). Only into a template that
// has no placements yet, so nothing is overwritten; one copy at a time per
// template; in one transaction, with an entry in the audit log.
func (s *Service) CopyPlacements(ctx context.Context, from, to string) (*PlacementCopy, error) {
	// every level is copied – categories with rules of their own too: only
	// with the permission to change settings (not as manager of category 0)
	if err := perm.Require(ctx, "core.settings.manage"); err != nil {
		return nil, err
	}
	if from == to {
		return nil, apperr.BadRequest("the templates to copy from and to are the same")
	}
	for _, t := range []string{from, to} {
		if !blockRe.MatchString(t) || !(t == "core.basic" || s.knownOwner(t) || s.TemplateOK(ctx, t)) {
			return nil, apperr.BadRequest("unknown template %q", t)
		}
	}
	positions, ok := s.TemplatePositions(ctx, to)
	fits := func(p string) bool { return p == "" || CorePosition(p) || !ok || slices.Contains(positions, p) }
	out := &PlacementCopy{From: from, To: to}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('placements-copy:' || $1))`, to); err != nil {
			return err
		}
		var have int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM placements WHERE template = $1 AND level <> $2`, to, LevelTemplate).Scan(&have); err != nil {
			return err
		}
		if have > 0 {
			return apperr.Conflict("the template %q has placements of its own already (%d); they are not overwritten", to, have)
		}
		// per position (a handful): what fits the new template is copied
		rows, err := tx.Query(ctx, `SELECT position, count(*) FROM placements WHERE template = $1 AND level <> $2 GROUP BY position`, from, LevelTemplate)
		if err != nil {
			return err
		}
		missing := []string{}
		for rows.Next() {
			var p string
			var n int
			if err := rows.Scan(&p, &n); err != nil {
				rows.Close()
				return err
			}
			if fits(p) {
				out.Copied += n
			} else {
				out.Skipped += n
				missing = append(missing, p)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		// one statement copies them all; those at positions the new template lacks stay behind
		if _, err := tx.Exec(ctx, `INSERT INTO placements(level, target, template, block, position, sort, required, options, include_pages, include_subcategories, updated_by)
			SELECT level, target, $2, block, position, sort, required, options, include_pages, include_subcategories, $4
			FROM placements WHERE template = $1 AND level <> $3 AND NOT (position = ANY($5::text[]))`, from, to, LevelTemplate, nullID(ctx), missing); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "placements.copy", "placements", 0, nil, out)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
