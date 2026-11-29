package content

import (
	"context"
	"slices"
)

// MissingPlacement is a placement at a position its template does not
// have (any more): a template of data whose design lost a position, a
// template of code changed by an update. Such a block is not shown; the
// administration warns about it (decision of the project owner,
// 29.11.2026).
type MissingPlacement struct {
	Level    string `json:"level"`
	Target   string `json:"target"`
	Block    string `json:"block"`
	Position string `json:"position"`
}

// MissingPositions are the placements of a template at positions it lacks:
// how many and, up to maxMissingShown in all, which.
type MissingPositions struct {
	Count int                `json:"count"`
	Items []MissingPlacement `json:"items"`
}

// maxMissingShown bounds the placements named in the warnings (the count
// is always complete); maxMissingPairs bounds the pairs of template and
// position read (far more than templates times positions).
const (
	maxMissingShown = 100
	maxMissingPairs = 5000
)

// MissingPositions finds, per template, the placements at positions the
// template does not bring. The personal placements of people are left
// out (theirs to see). Two queries: the pairs of template and position in
// use, then the placements at the missing ones.
func (s *Service) MissingPositions(ctx context.Context) (map[string]MissingPositions, error) {
	rows, err := s.pool.Query(ctx, `SELECT template, position, count(*) FROM placements
		WHERE template <> '' AND position <> '' AND level <> $1 GROUP BY template, position ORDER BY template, position LIMIT $2`, LevelUser, maxMissingPairs)
	if err != nil {
		return nil, err
	}
	type pair struct{ template, position string }
	var missing []pair
	out := map[string]MissingPositions{}
	known := map[string][]string{}
	for rows.Next() {
		var p pair
		var n int
		if err := rows.Scan(&p.template, &p.position, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if CorePosition(p.position) {
			continue
		}
		// the positions of each template once (a template of data reads its
		// design: one query per template in use, a handful)
		positions, ok := known[p.template]
		if !ok {
			// a template that is gone shows nothing: no warning for it
			if positions, ok = s.TemplatePositions(ctx, p.template); !ok {
				positions = nil
			}
			known[p.template] = positions
		}
		if positions == nil || slices.Contains(positions, p.position) {
			continue
		}
		m := out[p.template]
		m.Count += n
		out[p.template] = m
		missing = append(missing, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(missing) == 0 {
		return out, err
	}
	tpls, poss := make([]string, len(missing)), make([]string, len(missing))
	for i, p := range missing {
		tpls[i], poss[i] = p.template, p.position
	}
	rows, err = s.pool.Query(ctx, `SELECT p.template, p.level, p.target, p.block, p.position FROM placements p
		JOIN unnest($1::text[], $2::text[]) AS m(template, position) ON m.template = p.template AND m.position = p.position
		WHERE p.level <> $3 ORDER BY p.template, p.level, p.target, p.position, p.sort LIMIT $4`, tpls, poss, LevelUser, maxMissingShown)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var tpl string
		var m MissingPlacement
		if err := rows.Scan(&tpl, &m.Level, &m.Target, &m.Block, &m.Position); err != nil {
			return nil, err
		}
		x := out[tpl]
		x.Items = append(x.Items, m)
		out[tpl] = x
	}
	return out, rows.Err()
}
