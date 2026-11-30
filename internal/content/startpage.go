package content

import (
	"context"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/limits"
)

// StartPagePosition is where the box "Show on the category start page"
// places an element: the content of the page.
const StartPagePosition = ElementPositionPrefix + "content"

// StartPage is what the start page of a category shows in its content.
type StartPage struct {
	// Template: the template whose placements are meant (the one that
	// applies in the category)
	Template string `json:"template"`
	// Elements: the default elements in the content, in their order (only
	// those the caller may view); the first gives the start page its title
	Elements []int64 `json:"elements"`
	// Manage: the caller may change them (Manage on the category)
	Manage bool `json:"manage"`
}

// StartPage reads the default elements in the content of the start page of
// a category: the elements placed on the category at StartPagePosition, for
// the template that applies there. Placements at other positions do not
// count (decision of the project owner, 30.11.2026).
func (s *Service) StartPage(ctx context.Context, categoryID int64) (*StartPage, error) {
	if err := s.require(ctx, categoryID, acl.View); err != nil {
		return nil, err
	}
	target := strconv.FormatInt(categoryID, 10)
	tpl, err := s.placementTemplate(ctx, LevelCategory, target, "")
	if err != nil {
		return nil, err
	}
	ids, err := startPageIDs(ctx, s.pool, target, tpl)
	if err != nil {
		return nil, err
	}
	vis, err := s.VisibleElements(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := &StartPage{Template: tpl, Elements: []int64{}, Manage: s.require(ctx, categoryID, acl.Manage) == nil}
	for _, id := range ids {
		if vis[id] {
			out.Elements = append(out.Elements, id)
		}
	}
	return out, nil
}

// startPageIDs: the elements placed in the content of a category, in order.
func startPageIDs(ctx context.Context, q db.Querier, target, tpl string) ([]int64, error) {
	rows, err := q.Query(ctx, `SELECT substr(block, length($3) + 1)::bigint FROM placements
		WHERE level = 'category' AND target = $1 AND template = $2 AND position = $4 AND starts_with(block, $3)
		ORDER BY sort, id`, target, tpl, FeaturedBlockPrefix, StartPagePosition)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// SetStartPage is the box "Show on the category start page" of an element:
// shown places the element on its category in the content, for the
// category itself only and after the others there (the first one ticked
// stays the first); not shown removes exactly that placement. Placements at
// other positions stay. It changes the placements of the category, so it
// needs Manage there, and the element must be one of the category that the
// caller may view.
func (s *Service) SetStartPage(ctx context.Context, categoryID, elementID int64, shownIn *bool) (*StartPage, error) {
	target := strconv.FormatInt(categoryID, 10)
	if err := s.requirePlacementLevel(ctx, LevelCategory, target); err != nil {
		return nil, err
	}
	if shownIn == nil {
		return nil, apperr.BadRequest("shown is required")
	}
	shown := *shownIn
	tpl, err := s.placementTemplate(ctx, LevelCategory, target, "")
	if err != nil {
		return nil, err
	}
	block := FeaturedBlockPrefix + strconv.FormatInt(elementID, 10)
	if shown {
		if err := s.checkFeatured(ctx, target, []Placement{{Block: block, Position: StartPagePosition}}); err != nil {
			return nil, err
		}
	}
	before, err := s.placementsOf(ctx, LevelCategory, target, tpl)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// the same lock as SetPlacements: one change of a level at a time
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('placements:' || $1 || ':' || $2))`, LevelCategory, target); err != nil {
			return err
		}
		ids, err := startPageIDs(ctx, tx, target, tpl)
		if err != nil {
			return err
		}
		placed := false
		for _, id := range ids {
			placed = placed || id == elementID
		}
		switch {
		case shown && placed, !shown && !placed:
			return nil // already as asked: never placed twice
		case shown:
			var featured, rows int64
			if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE starts_with(block, $3) AND position <> ''), count(*) FROM placements
				WHERE level = 'category' AND target = $1 AND template = $2`, target, tpl, FeaturedBlockPrefix).Scan(&featured, &rows); err != nil {
				return err
			}
			if lim := limits.Value(s.cfg.Get(), limits.CategoryFeatured); featured+1 > lim {
				return apperr.BadRequest("at most %d featured pages (expert setting %s)", lim, limits.CategoryFeatured)
			}
			if lim := limits.Value(s.cfg.Get(), limits.PlacementRows); rows+1 > lim {
				return apperr.BadRequest("at most %d placements per level (expert setting %s)", lim, limits.PlacementRows)
			}
			// a hidden placement of the same block (position "") would contradict it
			if _, err := tx.Exec(ctx, `DELETE FROM placements WHERE level = 'category' AND target = $1 AND template = $2 AND block = $3 AND position = ''`, target, tpl, block); err != nil {
				return err
			}
			// after the others in the content (the sort is at most 10000)
			if _, err := tx.Exec(ctx, `INSERT INTO placements(level, target, template, block, position, sort, required, options, include_pages, include_subcategories, updated_by)
				SELECT 'category', $1, $2, $3, $4, LEAST(COALESCE(max(sort), 0) + 10, 10000), false, '{}', false, false, $5
				FROM placements WHERE level = 'category' AND target = $1 AND template = $2 AND position = $4`, target, tpl, block, StartPagePosition, nullID(ctx)); err != nil {
				return err
			}
		default:
			if _, err := tx.Exec(ctx, `DELETE FROM placements WHERE level = 'category' AND target = $1 AND template = $2 AND block = $3 AND position = $4`, target, tpl, block, StartPagePosition); err != nil {
				return err
			}
		}
		after, err := placementsOfTx(ctx, tx, LevelCategory, target, tpl)
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, "placements.set", "placements", 0, before, after)
	})
	if err != nil {
		return nil, err
	}
	return s.StartPage(ctx, categoryID)
}
