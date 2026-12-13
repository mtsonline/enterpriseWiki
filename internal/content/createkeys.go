package content

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// CreateKey makes a creation safe to repeat: whoever repeats a creation
// with the same scope and key within CreateKeyHours gets the element
// created first, not a second one. A caller that lost the answer (a
// timeout, a restart) can so try again without making duplicates.
type CreateKey struct {
	// Scope is whose keys these are ("plugin:<id>"), so that callers
	// cannot collide.
	Scope string
	Key   string
}

// CreateKeyHours is how long a key of a creation holds.
const CreateKeyHours = 24

// maxCreateKey is the longest key (bytes).
const maxCreateKey = 128

// errKeyTaken: another creation with the same key committed first.
var errKeyTaken = errors.New("create key taken")

// checkCreateKey checks the key: printable, without spaces, within its
// limit.
func checkCreateKey(k *CreateKey) error {
	if k == nil {
		return nil
	}
	if k.Scope == "" || k.Key == "" || len(k.Key) > maxCreateKey || !utf8.ValidString(k.Key) ||
		strings.ContainsFunc(k.Key, func(r rune) bool { return !unicode.IsPrint(r) || unicode.IsSpace(r) }) {
		return apperr.BadRequest("idempotency key: 1 to %d printable characters without spaces", maxCreateKey)
	}
	return nil
}

// createdWithKey returns the element created with the key within its time,
// or 0.
func (s *Service) createdWithKey(ctx context.Context, q db.Querier, k *CreateKey) (int64, error) {
	var id int64
	// acl: internal – the caller's own key; the element is read with its rights afterwards
	err := q.QueryRow(ctx, `SELECT element_id FROM element_create_keys WHERE scope=$1 AND key=$2
		AND created_at > now() - make_interval(hours => $3)`, k.Scope, k.Key, CreateKeyHours).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// storeCreateKey records the key with the new element, in the transaction
// of the creation. Keys of the scope older than their time go first; if
// another creation took the key meanwhile, errKeyTaken rolls this one
// back.
func storeCreateKey(ctx context.Context, tx pgx.Tx, k *CreateKey, id int64) error {
	if k == nil {
		return nil
	}
	// acl: internal – keys of the caller's own scope
	if _, err := tx.Exec(ctx, `DELETE FROM element_create_keys WHERE scope=$1 AND created_at <= now() - make_interval(hours => $2)`,
		k.Scope, CreateKeyHours); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO element_create_keys(scope, key, element_id) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, k.Scope, k.Key, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errKeyTaken
	}
	return nil
}
