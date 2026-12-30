package core_comments

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/content"
)

// Names of the source without an account on imported comments
// (content.ImportNameKeeper, internal/app/importnames.go): listed,
// counted, assigned to an account and given back. The time of a comment
// stays that of the source, so undoing its import does not count it as
// changed, and nobody is told.

// importNames lists the distinct names after after that contain q, at
// most limit (content.ImportNamesSQL).
func (p *Plugin) importNames(ctx context.Context, q, after string, limit int) ([]string, error) {
	// acl: internal – names of the source only, for who may import
	rows, err := p.host.DB.Query(ctx, content.ImportNamesSQL("plugin_comments"), after, q, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// countImportNames says how many comments carry each of the names.
func (p *Plugin) countImportNames(ctx context.Context, names []string) (map[string]int, error) {
	// acl: internal – counts only, for who may import
	rows, err := p.host.DB.Query(ctx, `SELECT s.name, count(*) FROM unnest($1::text[]) AS s(name)
		JOIN plugin_comments c ON `+content.ImportNameEqualSQL("c.imported_author", "s.name")+` GROUP BY s.name`, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var n string
		var c int
		if err := rows.Scan(&n, &c); err != nil {
			return nil, err
		}
		out[n] = c
	}
	return out, rows.Err()
}

// assignImportName gives the comments of name the account user (and its
// name, as every comment shows the name of its author) and keeps which
// ones.
func (p *Plugin) assignImportName(ctx context.Context, tx pgx.Tx, assignment int64, name string, user int64, display string) (int, error) {
	// acl: internal – the core checked core.import.run
	tag, err := tx.Exec(ctx, `INSERT INTO plugin_comments_name_assigned(assignment_id, comment_id)
		SELECT $1, id FROM plugin_comments WHERE `+content.ImportNameEqualSQL("imported_author", "$2")+` FOR UPDATE`, assignment, name)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `UPDATE plugin_comments c SET author_id = $2, author = $3, imported_author = NULL
		FROM plugin_comments_name_assigned x WHERE x.assignment_id = $1 AND c.id = x.comment_id`, assignment, user, display); err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// unassignImportName gives the comments kept for the assignment that
// still have the account the name again.
func (p *Plugin) unassignImportName(ctx context.Context, tx pgx.Tx, assignment int64, name string, user int64) (int, error) {
	// acl: internal – the core checked core.import.run
	tag, err := tx.Exec(ctx, `UPDATE plugin_comments c SET author_id = NULL, author = $2, imported_author = $2
		FROM plugin_comments_name_assigned x WHERE x.assignment_id = $1 AND c.id = x.comment_id AND c.author_id = $3`, assignment, name, user)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
