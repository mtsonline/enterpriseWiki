package mail

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/db"
)

// Leaving a list (one click, RFC 8058) is the wiki's own business, not
// the business of the plugin that sends the list: the address of each
// message names the plugin and its subscription and carries an HMAC of
// both, with a key of the wiki (derived from the key of the bounce marks,
// mail_secret). Whoever has the address may leave; nobody can make one
// for another subscription. The wiki records the leaving (table
// mail_unsubscribes) and never again sends list mail of that plugin to
// that subscription, even if the plugin has a bug; the plugin learns it
// as the event core.mail.unsubscribed.

func init() {
	// the mark lets anybody who has it leave in the subscriber's name: it
	// is never shown in the outbox and is removed once the message is
	// delivered (redact.go)
	RegisterRedaction(regexp.MustCompile(`(/api/v1/mail/unsubscribe/[a-z0-9.-]+/[0-9]+/)[0-9a-f]{32}`))
}

// listPlugin is the form of a plugin id in an unsubscribe address.
var listPlugin = regexp.MustCompile(`^[a-z][a-z0-9-]*(\.[a-z][a-z0-9-]*)+$`)

// unsubscribeKey derives the key of the unsubscribe marks from the key of
// the bounce marks (another purpose, another key).
func (s *Service) unsubscribeKey(ctx context.Context) ([]byte, error) {
	k, err := s.bounceKey(ctx)
	if err != nil {
		return nil, err
	}
	m := hmac.New(sha256.New, k)
	m.Write([]byte("ewiki-unsubscribe-key"))
	return m.Sum(nil), nil
}

// unsubscribeMark is the mark of plugin and subscription (128 bits).
func unsubscribeMark(key []byte, plugin string, sub int64) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("ewiki-unsubscribe:" + plugin + ":" + strconv.FormatInt(sub, 10)))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// UnsubscribePaths returns a function that makes the path (below the
// site's address) where the recipient of list mail of plugin leaves a
// subscription; the key is read once for all of them.
func (s *Service) UnsubscribePaths(ctx context.Context, plugin string) (func(sub int64) string, error) {
	key, err := s.unsubscribeKey(ctx)
	if err != nil {
		return nil, err
	}
	return func(sub int64) string {
		return "/api/v1/mail/unsubscribe/" + plugin + "/" + strconv.FormatInt(sub, 10) + "/" + unsubscribeMark(key, plugin, sub)
	}, nil
}

// CheckUnsubscribe reports whether mark is the mark of plugin and sub.
func (s *Service) CheckUnsubscribe(ctx context.Context, plugin string, sub int64, mark string) (bool, error) {
	if !listPlugin.MatchString(plugin) || len(plugin) > 64 || sub <= 0 || len(mark) != 32 {
		return false, nil
	}
	key, err := s.unsubscribeKey(ctx)
	if err != nil {
		return false, err
	}
	return hmac.Equal([]byte(mark), []byte(unsubscribeMark(key, plugin, sub))), nil
}

// Unsubscribe records that subscription sub of plugin left, in the
// transaction q; it reports whether this is new (leaving twice is
// harmless).
func Unsubscribe(ctx context.Context, q db.Querier, plugin string, sub int64) (bool, error) {
	tag, err := q.Exec(ctx, `INSERT INTO mail_unsubscribes (plugin_id, subscription) VALUES ($1, $2) ON CONFLICT DO NOTHING`, plugin, sub)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// Unsubscribed returns those of the subscriptions of plugin that left.
func Unsubscribed(ctx context.Context, q db.Querier, plugin string, subs []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(subs) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT subscription FROM mail_unsubscribes WHERE plugin_id = $1 AND subscription = ANY($2)`, plugin, subs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
