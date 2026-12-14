package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// sdkEventType is the event of the core for a change of content ("" for
// changes no plugin can subscribe to). A rollback is an update.
func sdkEventType(event, etype string) string {
	if etype != "element" && etype != "category" {
		return ""
	}
	switch event {
	case "create":
		return "core." + etype + ".created"
	case "update", "rollback":
		return "core." + etype + ".updated"
	case "delete":
		return "core." + etype + ".deleted"
	case "move":
		return "core." + etype + ".moved"
	case "restore":
		return "core." + etype + ".restored"
	}
	return ""
}

// sdkEvents writes the event of a change for every SDK plugin that
// subscribed to it, in the transaction q of the change (stored with it or
// not at all), and wakes the delivery when it commits. Only ids: the
// plugin asks for details with its own rights.
func (a *App) sdkEvents(ctx context.Context, q db.Querier, event, etype string, id int64) error {
	typ := sdkEventType(event, etype)
	if typ == "" {
		return nil
	}
	return a.sdkEmit(ctx, q, typ, etype, id)
}

// sdkEmit writes the event typ about the object kind/id for every SDK
// plugin that subscribed to it, in the transaction q (see sdkEvents).
func (a *App) sdkEmit(ctx context.Context, q db.Querier, typ, kind string, id int64) error {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	plugins := a.Instance.SDK.Subscribers(typ)
	if len(plugins) == 0 {
		return nil
	}
	if a.Instance.events != nil {
		a.Instance.events.listen() // where events are written, old ones expire
	}
	var actor *int64
	if uid := identity.From(ctx).ID(); uid > 0 {
		actor = &uid
	}
	_, err := q.Exec(ctx, `WITH added AS (
			INSERT INTO sdk_events (plugin_id, site, type, object_kind, object_id, actor_id) SELECT unnest($1::text[]), $2, $3, $4, $5, $6 RETURNING 1)
		SELECT pg_notify('ewiki_sdk_events', '') FROM added LIMIT 1`, plugins, a.Site, typ, kind, id, actor)
	return err
}

// sdkEmitTo writes the event typ for exactly one plugin, if it subscribed
// to it: an event that concerns only that plugin (a subscription of its
// list mail that left) never reaches another.
func (a *App) sdkEmitTo(ctx context.Context, q db.Querier, pluginID, typ, kind string, id int64) error {
	if a.Instance == nil || a.Instance.SDK == nil || !slices.Contains(a.Instance.SDK.Subscribers(typ), pluginID) {
		return nil
	}
	if a.Instance.events != nil {
		a.Instance.events.listen()
	}
	_, err := q.Exec(ctx, `WITH added AS (
			INSERT INTO sdk_events (plugin_id, site, type, object_kind, object_id) VALUES ($1, $2, $3, $4, $5) RETURNING 1)
		SELECT pg_notify('ewiki_sdk_events', '') FROM added`, pluginID, a.Site, typ, kind, id)
	return err
}

// LeaveList records that subscription sub of the list mail of pluginID
// left (one click in the message, mail/unsubscribe.go) and tells the
// plugin in the same transaction (event core.mail.unsubscribed about the
// object mail.subscription/sub). Leaving twice changes nothing.
func (a *App) LeaveList(ctx context.Context, pluginID string, sub int64) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		added, err := mail.Unsubscribe(ctx, tx, pluginID, sub)
		if err != nil || !added {
			return err
		}
		return a.sdkEmitTo(ctx, tx, pluginID, "core.mail.unsubscribed", "mail.subscription", sub)
	})
}

// ListLeft reports whether subscription sub of the list mail of pluginID
// left.
func (a *App) ListLeft(ctx context.Context, pluginID string, sub int64) (bool, error) {
	left, err := mail.Unsubscribed(ctx, a.DB, pluginID, []int64{sub})
	return left[sub], err
}

// sdkEventStore is the wiki's side of Events.Subscribe (sdkhost.EventStore)
// on the table sdk_events of the shared schema. Every query names the
// plugin: a plugin never sees, acknowledges or delays another's events.
type sdkEventStore struct {
	pool *pgxpool.Pool         // the shared schema
	conf func() *config.Config // for the limits
	log  *slog.Logger
	ctx  context.Context // ends the background work
	wg   *sync.WaitGroup // waited for when the instance closes

	mu   sync.Mutex
	wake chan struct{}
	once sync.Once
}

func newEventStore(in *Instance) *sdkEventStore {
	return &sdkEventStore{pool: in.Shared, conf: in.Config.Get, log: in.Log, ctx: in.pluginsCtx, wg: &in.pluginsWG,
		wake: make(chan struct{})}
}

var _ sdkhost.EventStore = (*sdkEventStore)(nil)

func (s *sdkEventStore) limit(key string) int {
	return int(limits.Value(s.conf(), key)) // #nosec G115 -- bounded limits
}

// MaxCredit is the limit core.plugins.event_credit.
func (s *sdkEventStore) MaxCredit() int { return s.limit(limits.EventCredit) }

// Claim hands out due events, oldest first; an event waits while an older
// one of the same object is open (delivered and not acknowledged, or due).
// Each is leased for core.plugins.event_ack_seconds; after
// core.plugins.event_max_attempts deliveries it is failed instead.
func (s *sdkEventStore) Claim(ctx context.Context, pluginID string, n int) ([]*pluginv1.Event, error) {
	if n <= 0 {
		return nil, nil
	}
	s.listen()
	lease := time.Duration(s.limit(limits.EventAckSeconds)) * time.Second
	maxAttempts := s.limit(limits.EventMaxAttempts)
	var out []*pluginv1.Event
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		out = out[:0]
		if _, err := tx.Exec(ctx, `UPDATE sdk_events SET state = 'failed',
				last_error = CASE WHEN last_error = '' THEN 'not acknowledged after ' || attempts || ' deliveries' ELSE last_error END
			WHERE plugin_id = $1 AND state = 'open' AND next_at <= now() AND attempts >= $2`, pluginID, maxAttempts); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE sdk_events u SET attempts = u.attempts + 1, next_at = now() + $3::interval
			FROM (SELECT e.id FROM sdk_events e
			      WHERE e.plugin_id = $1 AND e.state = 'open' AND e.next_at <= now()
			        AND NOT EXISTS (SELECT 1 FROM sdk_events o WHERE o.plugin_id = e.plugin_id AND o.site = e.site
			            AND o.object_kind = e.object_kind AND o.object_id = e.object_id AND o.state = 'open' AND o.id < e.id)
			      ORDER BY e.id LIMIT $2 FOR UPDATE SKIP LOCKED) d
			WHERE u.id = d.id
			RETURNING u.id, u.type, u.site, u.object_kind, u.object_id, u.actor_id, u.payload, u.occurred_at, u.attempts, u.next_at`,
			pluginID, n, fmt.Sprintf("%d seconds", int(lease.Seconds())))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				id, objectID     int64
				typ, site, kind  string
				actor            *int64
				payload          []byte
				occurred, ackDue time.Time
				attempts         int32
			)
			if err := rows.Scan(&id, &typ, &site, &kind, &objectID, &actor, &payload, &occurred, &attempts, &ackDue); err != nil {
				return err
			}
			ev := &pluginv1.Event{Id: id, Type: typ, OccurredAt: timestamppb.New(occurred), Site: site,
				Object: &pluginv1.ObjectRef{Kind: kind, Id: strconv.FormatInt(objectID, 10)}, Attempt: attempts,
				AckDeadline: timestamppb.New(ackDue), PayloadJson: string(payload)}
			if actor != nil {
				ev.Actor = &pluginv1.Principal{Person: &pluginv1.PersonRef{Id: *actor}}
			}
			out = append(out, ev)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	// RETURNING keeps no order: the oldest first
	slices.SortFunc(out, func(a, b *pluginv1.Event) int { return cmp.Compare(a.GetId(), b.GetId()) })
	return out, nil
}

// Ack removes acknowledged events of the plugin (others' ids do nothing).
func (s *sdkEventStore) Ack(ctx context.Context, pluginID string, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM sdk_events WHERE plugin_id = $1 AND id = ANY($2) AND state = 'open'`, pluginID, ids)
	if err == nil {
		s.notify() // a later event of the same object may be due now
	}
	return err
}

// Retry makes an event of the plugin due again after wait.
func (s *sdkEventStore) Retry(ctx context.Context, pluginID string, id int64, wait time.Duration, reason string) error {
	_, err := s.pool.Exec(ctx, `UPDATE sdk_events SET next_at = now() + $3::interval, last_error = $4
		WHERE plugin_id = $1 AND id = $2 AND state = 'open'`, pluginID, id, fmt.Sprintf("%d milliseconds", wait.Milliseconds()), reason)
	return err
}

// Resync returns the types the plugin must sync again; confirmed clears
// them.
func (s *sdkEventStore) Resync(ctx context.Context, pluginID string, confirmed bool) ([]string, error) {
	if confirmed {
		_, err := s.pool.Exec(ctx, `DELETE FROM sdk_event_resync WHERE plugin_id = $1`, pluginID)
		return nil, err
	}
	var types []string
	err := s.pool.QueryRow(ctx, `SELECT types FROM sdk_event_resync WHERE plugin_id = $1`, pluginID).Scan(&types)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return types, err
}

// expire removes open events older than core.plugins.event_retention_days
// and notes their types for a full sync of the plugin, in one transaction:
// no event goes without its plugin learning of it. Failed events stay
// until an administrator decides.
func (s *sdkEventStore) expire(ctx context.Context) error {
	days := s.limit(limits.EventRetentionDays)
	_, err := s.pool.Exec(ctx, `WITH gone AS (
			DELETE FROM sdk_events WHERE state = 'open' AND occurred_at < now() - make_interval(days => $1) RETURNING plugin_id, type),
		types AS (SELECT plugin_id, array_agg(DISTINCT type) AS types FROM gone GROUP BY plugin_id)
		INSERT INTO sdk_event_resync (plugin_id, types) SELECT plugin_id, types FROM types
		ON CONFLICT (plugin_id) DO UPDATE SET types = ARRAY(SELECT DISTINCT unnest(sdk_event_resync.types || EXCLUDED.types) ORDER BY 1)`, days)
	return err
}

// Wake is closed when events may be due.
func (s *sdkEventStore) Wake() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wake
}

// notify wakes every stream of this process.
func (s *sdkEventStore) notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.wake)
	s.wake = make(chan struct{})
}

// listen starts, once, the wake-up by the database: a change anywhere in
// the cluster (pg_notify in its transaction) wakes the streams here. The
// streams also look every few seconds, so a lost notification only delays.
func (s *sdkEventStore) listen() {
	s.once.Do(func() {
		s.wg.Add(1)
		safe.Go(s.log, "SDK events: listening", func() {
			defer s.wg.Done()
			ctx := s.ctx
			// events that waited too long: hourly, on every node (the same
			// statement twice does no harm)
			s.wg.Add(1)
			safe.Go(s.log, "SDK events: removing old events", func() {
				defer s.wg.Done()
				t := time.NewTicker(time.Hour)
				defer t.Stop()
				for {
					// a panic ends this round only, the next comes in an hour
					if err := safe.Do(s.log, "SDK events: removing old events", func() error { return s.expire(ctx) }); err != nil && ctx.Err() == nil {
						s.log.Warn("SDK events: removing old events failed", "err", err)
					}
					select {
					case <-ctx.Done():
						return
					case <-t.C:
					}
				}
			})
			for ctx.Err() == nil {
				// a panic ends this round only: listening starts again
				if err := safe.Do(s.log, "SDK events: listening", func() error { return s.waitNotifications(ctx) }); err != nil && ctx.Err() == nil {
					s.log.Warn("SDK events: listening failed, trying again", "err", err)
					select {
					case <-ctx.Done():
					case <-time.After(5 * time.Second):
					}
				}
			}
		})
	})
}

func (s *sdkEventStore) waitNotifications(ctx context.Context) error {
	c, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	if _, err := c.Exec(ctx, `LISTEN ewiki_sdk_events`); err != nil {
		return err
	}
	defer func() { _, _ = c.Exec(context.Background(), `UNLISTEN ewiki_sdk_events`) }()
	for {
		if _, err := c.Conn().WaitForNotification(ctx); err != nil {
			return err
		}
		s.notify()
	}
}

// EventsView is what an administrator sees of a plugin's events: how many
// wait, since when the oldest, how many failed, and the newest of a state.
type EventsView struct {
	Open    int               `json:"open"`
	Failed  int               `json:"failed"`
	Resync  []string          `json:"resync"`
	Oldest  *time.Time        `json:"oldest,omitempty"`
	Entries []EventsViewEntry `json:"entries"`
}

// EventsViewEntry is one event in the administration.
type EventsViewEntry struct {
	ID         int64     `json:"id"`
	Type       string    `json:"type"`
	Site       string    `json:"site"`
	ObjectKind string    `json:"object_kind"`
	ObjectID   int64     `json:"object_id"`
	Occurred   time.Time `json:"occurred_at"`
	Attempts   int       `json:"attempts"`
	State      string    `json:"state"`
	Error      string    `json:"error,omitempty"`
}

// Events lists the waiting or failed events of an SDK plugin (at most
// OutboxLimitShown, newest first).
func (in *Instance) Events(ctx context.Context, pluginID, state string) (EventsView, error) {
	v := EventsView{Entries: []EventsViewEntry{}, Resync: []string{}}
	if err := in.Shared.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'open'), count(*) FILTER (WHERE state = 'failed'),
		min(occurred_at) FILTER (WHERE state = 'open') FROM sdk_events WHERE plugin_id = $1`, pluginID).Scan(&v.Open, &v.Failed, &v.Oldest); err != nil {
		return v, err
	}
	types, err := in.events.Resync(ctx, pluginID, false)
	if err != nil {
		return v, err
	}
	v.Resync = append(v.Resync, types...)
	rows, err := in.Shared.Query(ctx, `SELECT id, type, site, object_kind, object_id, occurred_at, attempts, state, last_error
		FROM sdk_events WHERE plugin_id = $1 AND state = $2 ORDER BY id DESC LIMIT $3`, pluginID, state, OutboxLimitShown)
	if err != nil {
		return v, err
	}
	v.Entries, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (EventsViewEntry, error) {
		var e EventsViewEntry
		err := r.Scan(&e.ID, &e.Type, &e.Site, &e.ObjectKind, &e.ObjectID, &e.Occurred, &e.Attempts, &e.State, &e.Error)
		return e, err
	})
	return v, err
}

// ErrNoFailedEvent: no failed event of the plugin with that id.
var ErrNoFailedEvent = errors.New("no failed event with this id")

// EventRetry makes a failed event of an SDK plugin due again, with its
// attempts from zero; record writes the administrator's audit entry in the
// same transaction of db (the pool of the site whose audit log records
// it; the events lie in the shared schema it reaches too).
func (in *Instance) EventRetry(ctx context.Context, db *pgxpool.Pool, pluginID string, id int64, record func(EventsViewEntry, pgx.Tx) error) error {
	err := changeFailedEvent(ctx, db, pluginID, id, `UPDATE sdk_events SET state = 'open', attempts = 0, next_at = now(), last_error = ''
		WHERE plugin_id = $1 AND id = $2 AND state = 'failed'
		RETURNING id, type, site, object_kind, object_id, occurred_at, attempts, state, last_error`, record)
	if err == nil {
		in.events.notify()
	}
	return err
}

// EventDiscard deletes a failed event of an SDK plugin; record writes the
// administrator's audit entry (with the event) in the same transaction of
// db (as in EventRetry).
func (in *Instance) EventDiscard(ctx context.Context, db *pgxpool.Pool, pluginID string, id int64, record func(EventsViewEntry, pgx.Tx) error) error {
	return changeFailedEvent(ctx, db, pluginID, id, `DELETE FROM sdk_events WHERE plugin_id = $1 AND id = $2 AND state = 'failed'
		RETURNING id, type, site, object_kind, object_id, occurred_at, attempts, state, last_error`, record)
}

func changeFailedEvent(ctx context.Context, db *pgxpool.Pool, pluginID string, id int64, sql string, record func(EventsViewEntry, pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var e EventsViewEntry
		err := tx.QueryRow(ctx, sql, pluginID, id).Scan(&e.ID, &e.Type, &e.Site, &e.ObjectKind, &e.ObjectID, &e.Occurred, &e.Attempts, &e.State, &e.Error)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoFailedEvent
		}
		if err != nil {
			return err
		}
		return record(e, tx)
	})
}
