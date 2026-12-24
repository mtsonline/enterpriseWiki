package mail

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/limits"
)

// Limits of sending (decision of 08.12.2026): any number of entries "at
// most N recipients per period", for all e-mail, per sender address or per
// source (the plugin or part of the wiki that sent it), each with a
// warning threshold. Before a worker delivers a message it reserves the
// number of its pending recipients with every entry that applies, in one
// transaction and with the condition in the database, so workers and nodes
// never pass a limit together. A message over a limit is not dropped: it
// waits in the queue until the period allows it again. The tables are
// shared by the sites of an instance, which send through the same way.

// Scopes of a limit.
const (
	LimitAll    = "all"
	LimitSender = "sender"
	LimitSource = "source"
)

// Limit is an entry of the limits of sending, with what it counted in its
// current period.
type Limit struct {
	ID            int64     `json:"id"`
	Scope         string    `json:"scope"`
	Key           string    `json:"key"` // "": all, or each sender or source on its own
	Max           int       `json:"max"`
	WarnAt        int       `json:"warn_at"` // 0: no warning
	PeriodSeconds int       `json:"period_seconds"`
	Enabled       bool      `json:"enabled"`
	Note          string    `json:"note"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	// Usage: the current period, the busiest keys first (at most 20).
	Usage []LimitUsage `json:"usage"`
}

// LimitUsage is what a limit counted for one key in its current period.
type LimitUsage struct {
	Key         string    `json:"key"`
	WindowStart time.Time `json:"window_start"`
	WindowEnd   time.Time `json:"window_end"`
	Count       int       `json:"count"`
}

// LimitInput is an entry as the administration sets it.
type LimitInput struct {
	Scope         string `json:"scope"`
	Key           string `json:"key"`
	Max           int    `json:"max"`
	WarnAt        int    `json:"warn_at"`
	PeriodSeconds int    `json:"period_seconds"`
	Enabled       *bool  `json:"enabled"`
	Note          string `json:"note"`
}

// LimitEvent is what the administrators are told, once per period: the
// warning threshold passed, or the limit reached (e-mail waits).
type LimitEvent struct {
	Limit     Limit
	Key       string // the sender or source counted ("" for all)
	Count     int
	Reached   bool
	WindowEnd time.Time
}

func (in *LimitInput) check() error {
	in.Key = strings.TrimSpace(in.Key)
	in.Note = strings.TrimSpace(in.Note)
	switch in.Scope {
	case LimitAll:
		if in.Key != "" {
			return apperr.BadRequest("a limit for all e-mail has no key")
		}
	case LimitSender:
		in.Key = strings.ToLower(in.Key)
		if in.Key != "" && (len(in.Key) > 320 || !strings.Contains(in.Key, "@") || strings.ContainsAny(in.Key, " \r\n<>")) {
			return apperr.BadRequest("the key of a limit per sender is an e-mail address, or empty for each sender")
		}
	case LimitSource:
		if len(in.Key) > 200 || strings.ContainsAny(in.Key, " \r\n") {
			return apperr.BadRequest("the key of a limit per source is a source (such as a plugin id), or empty for each source")
		}
	default:
		return apperr.BadRequest("the scope of a limit is all, sender or source")
	}
	if in.Max < 1 || in.Max > 100_000_000 {
		return apperr.BadRequest("the limit must be between 1 and 100000000 recipients")
	}
	if in.WarnAt < 0 || in.WarnAt >= in.Max {
		return apperr.BadRequest("the warning comes before the limit: 0 (none) or fewer than the limit")
	}
	if in.PeriodSeconds < 60 || in.PeriodSeconds > 30*24*3600 {
		return apperr.BadRequest("the period is between one minute and 30 days")
	}
	if len(in.Note) > 500 {
		return apperr.BadRequest("the note is at most 500 characters long")
	}
	return nil
}

const limitCols = `id, scope, key, max, warn_at, period_seconds, enabled, note, created_at, updated_at`

func scanLimit(r pgx.CollectableRow) (Limit, error) {
	var l Limit
	err := r.Scan(&l.ID, &l.Scope, &l.Key, &l.Max, &l.WarnAt, &l.PeriodSeconds, &l.Enabled, &l.Note, &l.CreatedAt, &l.UpdatedAt)
	l.Usage = []LimitUsage{}
	return l, err
}

// Limits lists the limits of sending with their current periods.
func (s *Service) Limits(ctx context.Context) ([]Limit, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+limitCols+` FROM mail_limits ORDER BY id`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, scanLimit)
	if err != nil {
		return nil, err
	}
	// the current period of every limit, the busiest keys first
	urows, err := s.pool.Query(ctx, `SELECT u.limit_id, u.key, u.window_start, u.window_start + make_interval(secs => l.period_seconds), u.count
		FROM mail_limits l JOIN LATERAL (
			SELECT * FROM mail_limit_usage u WHERE u.limit_id = l.id
				AND u.window_start = to_timestamp(floor(extract(epoch FROM now()) / l.period_seconds) * l.period_seconds)
			ORDER BY u.count DESC, u.key LIMIT 20) u ON true`)
	if err != nil {
		return nil, err
	}
	byID := map[int64]*Limit{}
	for i := range list {
		byID[list[i].ID] = &list[i]
	}
	defer urows.Close()
	for urows.Next() {
		var id int64
		var u LimitUsage
		if err := urows.Scan(&id, &u.Key, &u.WindowStart, &u.WindowEnd, &u.Count); err != nil {
			return nil, err
		}
		if l := byID[id]; l != nil {
			l.Usage = append(l.Usage, u)
		}
	}
	return list, urows.Err()
}

// Limit returns one limit.
func (s *Service) Limit(ctx context.Context, id int64) (*Limit, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+limitCols+` FROM mail_limits WHERE id=$1`, id)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectExactlyOneRow(rows, scanLimit)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("limit")
	}
	return &l, err
}

// CreateLimit adds a limit of sending.
func (s *Service) CreateLimit(ctx context.Context, in LimitInput, by *int64) (*Limit, error) {
	if err := in.check(); err != nil {
		return nil, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	var id int64
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		// one at a time, so that the bound holds
		if _, err := tx.Exec(ctx, `LOCK TABLE mail_limits IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM mail_limits`).Scan(&n); err != nil {
			return err
		}
		if most := limits.Value(s.cfg.Get(), limits.MailLimitsMax); int64(n) >= most {
			return apperr.Conflict("at most %d limits of sending", most)
		}
		return tx.QueryRow(ctx, `INSERT INTO mail_limits (scope, key, max, warn_at, period_seconds, enabled, note, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`, in.Scope, in.Key, in.Max, in.WarnAt, in.PeriodSeconds, enabled, in.Note, by).Scan(&id)
	})
	if err != nil {
		return nil, err
	}
	return s.Limit(ctx, id)
}

// UpdateLimit changes a limit; what it counted in its current period stays.
func (s *Service) UpdateLimit(ctx context.Context, id int64, in LimitInput) (*Limit, error) {
	if err := in.check(); err != nil {
		return nil, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	tag, err := s.pool.Exec(ctx, `UPDATE mail_limits SET scope=$2, key=$3, max=$4, warn_at=$5, period_seconds=$6, enabled=$7, note=$8, updated_at=now()
		WHERE id=$1`, id, in.Scope, in.Key, in.Max, in.WarnAt, in.PeriodSeconds, enabled, in.Note)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, apperr.NotFound("limit")
	}
	s.kick() // e-mail that waited for it may go now
	return s.Limit(ctx, id)
}

// DeleteLimit removes a limit; e-mail that waited for it goes out.
func (s *Service) DeleteLimit(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM mail_limits WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("limit")
	}
	s.kick()
	return nil
}

func (s *Service) kick() {
	if s.Kick != nil {
		s.Kick()
	}
}

// CleanupLimitUsage removes the counts of periods that ended more than a
// day ago.
func (s *Service) CleanupLimitUsage(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM mail_limit_usage u USING mail_limits l
		WHERE l.id = u.limit_id AND u.window_start + make_interval(secs => l.period_seconds) < now() - interval '1 day'`)
	return tag.RowsAffected(), err
}

// errLimited: a limit holds the message back until until.
type errLimited struct {
	until  time.Time
	reason string
}

func (e errLimited) Error() string { return e.reason }

// reserve reserves n recipients of the message from sender with source
// with every enabled limit that applies. A limit that has no room left
// returns errLimited with the end of its period; nothing is reserved then.
// Warnings and the reaching of a limit go to OnLimit once per period, in
// the transaction that counted them.
func (s *Service) reserve(ctx context.Context, from, source string, n int) error {
	if n <= 0 {
		return nil
	}
	from = strings.ToLower(from)
	var refused *errLimited
	var refusedBy *Limit
	var refusedKey string
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		refused, refusedBy = nil, nil
		rows, err := tx.Query(ctx, `SELECT `+limitCols+` FROM mail_limits WHERE enabled AND (scope = 'all'
			OR (scope = 'sender' AND key IN ('', $1)) OR (scope = 'source' AND key IN ('', $2))) ORDER BY id`, from, source)
		if err != nil {
			return err
		}
		limits, err := pgx.CollectRows(rows, scanLimit)
		if err != nil {
			return err
		}
		var events []LimitEvent
		for i := range limits {
			l := &limits[i]
			key := ""
			switch l.Scope {
			case LimitSender:
				key = from
			case LimitSource:
				key = source
			}
			var count int
			var warned, reached bool
			var start, end time.Time
			if n <= l.Max {
				err = tx.QueryRow(ctx, `INSERT INTO mail_limit_usage AS u (limit_id, key, window_start, count)
					VALUES ($1, $2, to_timestamp(floor(extract(epoch FROM now()) / $3::int) * $3::int), $4)
					ON CONFLICT (limit_id, key, window_start) DO UPDATE SET count = u.count + EXCLUDED.count
						WHERE u.count + EXCLUDED.count <= $5
					RETURNING count, warned, reached, window_start`,
					l.ID, key, l.PeriodSeconds, n, l.Max).Scan(&count, &warned, &reached, &start)
				end = start.Add(time.Duration(l.PeriodSeconds) * time.Second)
			} else {
				err = pgx.ErrNoRows // more recipients than the limit allows at all
			}
			if errors.Is(err, pgx.ErrNoRows) {
				var until time.Time
				if err := tx.QueryRow(ctx, `SELECT to_timestamp(floor(extract(epoch FROM now()) / $1::int) * $1::int) + make_interval(secs => $1::int)`,
					l.PeriodSeconds).Scan(&until); err != nil {
					return err
				}
				reason := fmt.Sprintf("held by limit %d of sending (%d recipients per %d seconds) until %s", l.ID, l.Max, l.PeriodSeconds, until.UTC().Format(time.RFC3339))
				if n > l.Max {
					reason = fmt.Sprintf("held: the message has %d recipients, more than limit %d of sending allows in any period (%d)", n, l.ID, l.Max)
				}
				refused, refusedBy, refusedKey = &errLimited{until: until, reason: reason}, l, key
				return errRollback
			}
			if err != nil {
				return err
			}
			if l.WarnAt > 0 && count >= l.WarnAt && !warned {
				if _, err := tx.Exec(ctx, `UPDATE mail_limit_usage SET warned = true WHERE limit_id=$1 AND key=$2 AND window_start = $3`,
					l.ID, key, start); err != nil {
					return err
				}
				events = append(events, LimitEvent{Limit: *l, Key: key, Count: count, WindowEnd: end})
			}
			if count >= l.Max && !reached {
				if _, err := tx.Exec(ctx, `UPDATE mail_limit_usage SET reached = true, warned = true WHERE limit_id=$1 AND key=$2 AND window_start = $3`,
					l.ID, key, start); err != nil {
					return err
				}
				events = append(events, LimitEvent{Limit: *l, Key: key, Count: count, Reached: true, WindowEnd: end})
			}
		}
		return s.tell(ctx, tx, events)
	})
	if errors.Is(err, errRollback) && refused != nil {
		// told once per period that e-mail waits (the reservation itself
		// was rolled back)
		if terr := s.toldReached(ctx, refusedBy, refusedKey); terr != nil {
			s.log.Warn("telling the administration about a limit of sending", "err", terr)
		}
		return *refused
	}
	return err
}

// reserveFor reserves the pending recipients of a claimed message.
func (s *Service) reserveFor(ctx context.Context, m claimed) error {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM mail_recipients WHERE message_id=$1 AND status='pending'`, m.id).Scan(&n); err != nil {
		return err
	}
	return s.reserve(ctx, m.from, m.source, n)
}

// errRollback ends a transaction without an error of its own.
var errRollback = errors.New("rollback")

// toldReached marks the current period of l for key as reached and tells
// the administration, once.
func (s *Service) toldReached(ctx context.Context, l *Limit, key string) error {
	return db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		var count int
		var end time.Time
		err := tx.QueryRow(ctx, `INSERT INTO mail_limit_usage AS u (limit_id, key, window_start, count, warned, reached)
			VALUES ($1, $2, to_timestamp(floor(extract(epoch FROM now()) / $3::int) * $3::int), 0, true, true)
			ON CONFLICT (limit_id, key, window_start) DO UPDATE SET reached = true, warned = true WHERE NOT u.reached
			RETURNING count, window_start + make_interval(secs => $3::int)`, l.ID, key, l.PeriodSeconds).Scan(&count, &end)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // told already in this period
		}
		if err != nil {
			return err
		}
		return s.tell(ctx, tx, []LimitEvent{{Limit: *l, Key: key, Count: count, Reached: true, WindowEnd: end}})
	})
}

func (s *Service) tell(ctx context.Context, tx pgx.Tx, events []LimitEvent) error {
	if s.OnLimit == nil {
		return nil
	}
	for _, ev := range events {
		if err := s.OnLimit(ctx, tx, ev); err != nil {
			return err
		}
	}
	return nil
}

// holdRecheck is how often a held message is checked again before its
// period ends: a limit removed or raised meanwhile lets it go (on every
// site, which keeps its own queue).
const holdRecheck = time.Minute

// holdBack keeps a message waiting until the limit allows it again.
func (s *Service) holdBack(ctx context.Context, id int64, l errLimited) {
	until := l.until
	if soon := time.Now().Add(holdRecheck); soon.Before(until) {
		until = soon
	}
	l.until = until
	if _, err := s.pool.Exec(ctx, `UPDATE mail_outbox SET next_attempt_at = $2, lease_until = NULL, last_error = $3 WHERE id = $1`,
		id, l.until, truncate(l.reason)); err != nil {
		s.log.Warn("holding back a message for a limit of sending", "id", id, "err", err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE mail_recipients SET next_attempt_at = $2 WHERE message_id = $1 AND status = 'pending'`, id, l.until); err != nil {
		s.log.Warn("holding back a message for a limit of sending", "id", id, "err", err)
	}
}
