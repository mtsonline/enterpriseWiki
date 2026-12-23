package core_properties

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/content"
)

// importChanges names the imported pages whose properties changed after a
// run was written (content.ImportChangeFinder): the run is then not
// undone. Every change of a value is kept in the history.
func (p *Plugin) importChanges(ctx context.Context, elements []int64, since time.Time, limit int) ([]content.ImportChange, error) {
	// acl: internal – the person undoing a run may import (core.import.run);
	// only numbers of pages of that run and times are returned
	rows, err := p.host.DB.Query(ctx, `SELECT element_id, max(changed_at) FROM plugin_prop_history
		WHERE element_id = ANY($1) AND changed_at > $2 GROUP BY element_id ORDER BY 2 DESC LIMIT $3`, elements, since, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (content.ImportChange, error) {
		c := content.ImportChange{Kind: "property", What: "edited"}
		var at time.Time
		err := r.Scan(&c.ID, &at)
		c.At = &at
		return c, err
	})
}
