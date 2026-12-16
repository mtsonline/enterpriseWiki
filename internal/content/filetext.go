package content

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// maxSearchBody is the longest body text kept in the search index (the
// same limit as index).
const maxSearchBody = 1 << 20

// AddFileText adds text that became known after a file was saved (an SDK
// plugin read the file, internal/app/sdkpreviews.go) to the search index of
// the files (core.attachment) whose latest revision holds the file with
// this hash. Text already in the index is not added twice; external search engines
// learn of the change from the trigger on search_docs (search_changes). A later save of such an
// element takes the text from the file store itself (storage.ExtractText).
func (s *Service) AddFileText(ctx context.Context, tx pgx.Tx, hash, text string) (int, error) {
	text = searchMarks.Replace(text)
	if text == "" {
		return 0, nil
	}
	// acl: internal – the index rows of the elements that hold the file
	rows, err := tx.Query(ctx, `UPDATE search_docs d SET body_text = x.body,
			tsv = setweight(to_tsvector('simple', d.title), 'A') || setweight(to_tsvector('simple', array_to_string(d.tags, ' ')), 'B') || setweight(to_tsvector('simple', x.body), 'C')
		FROM elements e, LATERAL (SELECT left(d.body_text || ' ' || $2, $3) AS body) x
		WHERE d.element_id = e.id AND e.type = 'core.attachment' AND strpos(d.body_text, $2) = 0
			AND (SELECT r.body->'file'->>'hash' FROM element_revisions r
				WHERE r.element_id = d.element_id AND r.lang = d.lang ORDER BY r.rev DESC LIMIT 1) = $1
		RETURNING d.element_id`, hash, text, maxSearchBody)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	return len(ids), err
}
