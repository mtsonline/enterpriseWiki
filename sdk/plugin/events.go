package plugin

// Events of the wiki the plugin subscribed to (manifest: events), over one
// long-lived stream of the host. Every event comes until the plugin
// acknowledges it: at least once. ExactlyOnce makes it take effect exactly
// once, with the plugin's own database.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// EventHandler handles one event. Nil acknowledges it. An error asks for
// it again later: after the wait of RetryAfter, else after
// DefaultRetryWait. Each delivery counts; after the host's limit
// core.plugins.event_max_attempts the event is failed and waits for an
// administrator.
type EventHandler func(ctx context.Context, ev *pluginv1.Event) error

// retryError asks the host to deliver an event again later.
type retryError struct {
	wait   time.Duration
	reason string
}

func (e *retryError) Error() string { return "retry after " + e.wait.String() + ": " + e.reason }

// RetryAfter is the answer of a handler that cannot handle an event now
// (a remote system is down): the host delivers it again after wait (at
// most a day). It counts as a delivery.
func RetryAfter(wait time.Duration, reason string) error {
	return &retryError{wait: min(max(wait, 0), 24*time.Hour), reason: reason}
}

// DefaultRetryWait is the wait after a handler's error without RetryAfter.
const DefaultRetryWait = 30 * time.Second

// heartbeatTimeout: without a heartbeat or an event for this long the
// stream counts as broken and is opened again.
const heartbeatTimeout = 20 * time.Second

// Subscribe receives the plugin's events until ctx ends, one at a time,
// and opens the stream again when it breaks (what was not acknowledged
// comes again). credit is how many events the host may send ahead (at most
// its limit core.plugins.event_credit); 0 takes 10.
func (h *Host) Subscribe(ctx context.Context, credit int, handle EventHandler) error {
	if credit <= 0 {
		credit = 10
	}
	wait := time.Second
	for {
		err := h.subscribeOnce(ctx, credit, handle)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var resync *ResyncError
		if errors.As(err, &resync) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, 30*time.Second)
	}
}

// ResyncError: events were removed before the plugin read them; it must
// sync the named event types again fully through the API, call
// ResyncDone and subscribe again. Until then every new subscription ends
// with the same ResyncError, so a crash during the sync loses nothing.
type ResyncError struct{ Types []string }

func (e *ResyncError) Error() string {
	return fmt.Sprintf("events were removed; sync %v again fully", e.Types)
}

// ResyncDone tells the host, with the next subscription, that the plugin
// finished the full sync a ResyncError asked for.
func (h *Host) ResyncDone() { h.resynced.Store(true) }

func (h *Host) subscribeOnce(ctx context.Context, credit int, handle EventHandler) error {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := h.events.Subscribe(sctx)
	if err != nil {
		return err
	}
	resynced := h.resynced.Load()
	if err := stream.Send(&pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Start{Start: &pluginv1.SubscribeStart{Credit: int32(credit), Resynced: resynced}}}); err != nil { // #nosec G115 -- a small credit
		return err
	}
	deliveries := make(chan *pluginv1.EventDelivery)
	failed := make(chan error, 1)
	go func() {
		for {
			d, err := stream.Recv()
			if err != nil {
				failed <- err
				return
			}
			select {
			case deliveries <- d:
			case <-sctx.Done():
				return
			}
		}
	}()
	watchdog := time.NewTimer(heartbeatTimeout)
	defer watchdog.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-failed:
			return err
		case <-watchdog.C:
			return errors.New("plugin: no heartbeat from the host")
		case d := <-deliveries:
			watchdog.Reset(heartbeatTimeout)
			if resynced {
				h.resynced.CompareAndSwap(true, false) // the host has it
			}
			if r := d.GetResyncRequired(); r != nil {
				return &ResyncError{Types: r.GetTypes()}
			}
			ev := d.GetEvent()
			if ev == nil {
				continue // a heartbeat
			}
			if err := stream.Send(answer(ev, handle(ctx, ev))); err != nil {
				return err
			}
			if err := stream.Send(&pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Credit{Credit: 1}}); err != nil {
				return err
			}
		}
	}
}

// answer is the message for the outcome of a handler.
func answer(ev *pluginv1.Event, err error) *pluginv1.EventFlow {
	if err == nil {
		return &pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Ack{Ack: &pluginv1.EventAck{Ids: []int64{ev.GetId()}}}}
	}
	retry := &retryError{wait: DefaultRetryWait, reason: err.Error()}
	_ = errors.As(err, &retry) // the wait and reason of RetryAfter, if given
	reason := retry.reason
	if len(reason) > 1000 {
		reason = reason[:1000]
	}
	return &pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Retry{Retry: &pluginv1.EventRetry{Id: ev.GetId(),
		AfterMs: retry.wait.Milliseconds(), Reason: reason}}}
}

// TxHandler handles an event in a transaction of the plugin's own
// database.
type TxHandler func(ctx context.Context, tx *sql.Tx, ev *pluginv1.Event) error

// inboxSQL makes the table of handled events in the plugin's schema.
const inboxSQL = `CREATE TABLE IF NOT EXISTS ewiki_inbox (
    event_id   bigint PRIMARY KEY,
    handled_at timestamptz NOT NULL DEFAULT now()
)`

// ExactlyOnce makes every event take effect exactly once: in one
// transaction of db (the plugin's own database, Host.DatabaseURL) it first
// records the event's id in the table ewiki_inbox, then runs handle. An
// id already recorded is skipped and only acknowledged: the event came
// again because an acknowledgement was lost. Records older than 90 days
// are removed now and then.
func ExactlyOnce(db *sql.DB, handle TxHandler) EventHandler {
	var ready bool
	var handled int
	return func(ctx context.Context, ev *pluginv1.Event) error {
		if !ready {
			if _, err := db.ExecContext(ctx, inboxSQL); err != nil {
				return err
			}
			ready = true
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		res, err := tx.ExecContext(ctx, `INSERT INTO ewiki_inbox (event_id) VALUES ($1) ON CONFLICT DO NOTHING`, ev.GetId())
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err // seen before (n == 0): acknowledge only
		}
		if err := handle(ctx, tx, ev); err != nil {
			return err
		}
		if handled++; handled%1000 == 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM ewiki_inbox WHERE handled_at < now() - interval '90 days'`); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
}
