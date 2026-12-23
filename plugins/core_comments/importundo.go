package core_comments

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/content"
)

// importChanges names the comments on imported pages written, changed or
// deleted after a run was written (content.ImportChangeFinder): the run is
// then not undone. A comment is named by its page.
func (p *Plugin) importChanges(ctx context.Context, elements []int64, since time.Time, limit int) ([]content.ImportChange, error) {
	// acl: internal – the person undoing a run may import (core.import.run);
	// only numbers of pages of that run and times are returned
	rows, err := p.host.DB.Query(ctx, `SELECT element_id, greatest(created_at, updated_at, coalesce(deleted_at, updated_at))
		FROM plugin_comments WHERE element_id = ANY($1) AND (created_at > $2 OR updated_at > $2 OR deleted_at > $2)
		ORDER BY 2 DESC LIMIT $3`, elements, since, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (content.ImportChange, error) {
		c := content.ImportChange{Kind: "comment", What: "edited"}
		var at time.Time
		err := r.Scan(&c.ID, &at)
		c.At = &at
		return c, err
	})
}
