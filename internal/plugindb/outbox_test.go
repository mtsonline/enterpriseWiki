package plugindb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

// outboxEnv is a plugin with audit.write confirmed and a connection of
// the plugin through the proxy.
func (e *env) outboxPlugin(t *testing.T, grants []string) (Account, *pgx.Conn) {
	t.Helper()
	id := "test.outbox-" + randomHex(t, 4)
	lim := DefaultLimits()
	lim.Outbox.MaxOpen, lim.Outbox.PerMinute, lim.Outbox.MaxBytes = 20, 50, 2048
	acct, err := Ensure(context.Background(), e.pool, e.url, e.box, id, lim, grants)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.drop(acct.Role) })
	url, _ := e.serve(t, acct, lim)
	return acct, connect(t, url)
}

// TestOutboxWrite: the plugin writes entries only through the functions,
// only of confirmed kinds, in its own namespace, within size and quota;
// in its transaction (a rollback takes the entry away); a repeated key
// is skipped.
func TestOutboxWrite(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acct, c := e.outboxPlugin(t, []string{"audit.write"})
	action := acct.PluginID + ".thing.made"
	var created bool
	if err := c.QueryRow(ctx, `SELECT ewiki_outbox.audit('main', $1, 'page', 7, '{"title": "x"}', 'k1')`, action).Scan(&created); err != nil || !created {
		t.Fatalf("audit: %v %v", created, err)
	}
	if err := c.QueryRow(ctx, `SELECT ewiki_outbox.audit('main', $1, 'page', 7, '{"title": "x"}', 'k1')`, action).Scan(&created); err != nil || created {
		t.Fatalf("same key again: %v %v", created, err)
	}

	// in the plugin's transaction
	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT ewiki_outbox.audit('main', $1, 'page', 8, '{}', 'rolled-back')`, action); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	pdb := e.inDB(t, acct.Role)
	var keys []string
	rows, err := pdb.Query(ctx, `SELECT idempotency_key FROM ewiki_outbox.entries ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	if keys, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || strings.Join(keys, ",") != "k1" {
		t.Fatalf("entries %v %v", keys, err)
	}

	// refused, each in a transaction that then fails as a whole
	refused := map[string]string{
		`SELECT * FROM ewiki_outbox.entries`: "42501",
		`INSERT INTO ewiki_outbox.entries (idempotency_key, kind, body) VALUES ('x', 'audit', '{}')`: "42501",
		`SELECT * FROM ewiki_outbox.config`:                                                                            "42501",
		`UPDATE ewiki_outbox.config SET kinds = '{audit}'`:                                                             "42501",
		`SELECT ewiki_outbox.put('audit', '{}', NULL, NULL)`:                                                           "42501",
		`CREATE FUNCTION ewiki_outbox.evil() RETURNS int LANGUAGE sql AS 'SELECT 1'`:                                   "42501",
		`SELECT ewiki_outbox.audit('main', 'other.plugin.thing', 'page', 1, '{}')`:                                     "22023",
		`SELECT ewiki_outbox.audit('main', '` + action + `', 'page', 1, '{"api_token": "x"}')`:                         "22023",
		`SELECT ewiki_outbox.audit('main', '` + action + `', 'page', 1, '[]')`:                                         "22023",
		`SELECT ewiki_outbox.audit('main', '` + action + `', 'page', 1, '{"plugin": "other"}')`:                        "22023",
		`SELECT ewiki_outbox.audit('No Site', '` + action + `', 'page', 1, '{}')`:                                      "22023",
		`SELECT ewiki_outbox.audit('main', '` + action + `', 'page', 1, jsonb_build_object('big', repeat('x', 4000)))`: "54000",
	}
	for q, want := range refused {
		if _, err := c.Exec(ctx, q); code(err) != want {
			t.Errorf("%s: %v, want %s", q, err, want)
		}
	}

	// quota: at most 20 open entries
	var lastErr error
	for i := range 30 {
		if _, err := c.Exec(ctx, `SELECT ewiki_outbox.audit('main', $1, 'page', $2, '{}')`, action, i); err != nil {
			lastErr = err
			break
		}
	}
	if code(lastErr) != "53400" {
		t.Fatalf("quota: %v", lastErr)
	}
}

// TestOutboxNotGranted: without the grant, no kind can be written; the
// grant counts as it is at the plugin's start.
func TestOutboxNotGranted(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acct, c := e.outboxPlugin(t, nil)
	if _, err := c.Exec(ctx, `SELECT ewiki_outbox.audit('main', $1, 'page', 1, '{}')`, acct.PluginID+".x"); code(err) != "42501" {
		t.Fatalf("audit without grant: %v", err)
	}
}

// TestOutboxDrain: entries are taken over, retried after an error,
// failed after the limit or a withdrawn grant, and an entry with an
// ordering key waits for the older one.
func TestOutboxDrain(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acct, c := e.outboxPlugin(t, []string{"audit.write"})
	act := acct.PluginID + ".x"
	write := func(key, order string, id int) {
		t.Helper()
		var o any
		if order != "" {
			o = order
		}
		if _, err := c.Exec(ctx, `SELECT ewiki_outbox.audit('main', $1, 'page', $2, '{}', $3, $4)`, act, id, key, o); err != nil {
			t.Fatal(err)
		}
	}
	write("a", "", 1)
	write("b", "order", 2)
	write("c", "order", 3)
	write("d", "", 4)

	var seen []int
	fail := map[int]error{2: errors.New("not now"), 4: fmt.Errorf("site gone: %w", ErrNotGranted)}
	o := &Outbox{PluginID: acct.PluginID, Limits: OutboxLimits{MaxAttempts: 2}, Log: slog.New(slog.DiscardHandler),
		Apply: func(_ context.Context, pluginID string, en Entry) error {
			var b struct {
				EntityID int `json:"entity_id"`
			}
			if pluginID != acct.PluginID || en.Kind != "audit" || json.Unmarshal(en.Body, &b) != nil {
				t.Fatalf("entry %s %+v", pluginID, en)
			}
			seen = append(seen, b.EntityID)
			return fail[b.EntityID]
		}}
	pdb := e.inDB(t, acct.Role)
	if _, err := o.Drain(ctx, pdb); err != nil {
		t.Fatal(err)
	}
	// 3 waits for 2 (same ordering key), which failed for now
	if fmt.Sprint(seen) != "[1 2 4]" {
		t.Fatalf("first round %v", seen)
	}
	state := func(key string) (st string, attempts int) {
		t.Helper()
		if err := pdb.QueryRow(ctx, `SELECT state, attempts FROM ewiki_outbox.entries WHERE idempotency_key = $1`, key).Scan(&st, &attempts); err != nil {
			t.Fatal(err)
		}
		return
	}
	for key, want := range map[string]string{"a": "done", "b": "open", "c": "open", "d": "failed"} {
		if st, _ := state(key); st != want {
			t.Errorf("%s: %s, want %s", key, st, want)
		}
	}
	// due again now: the second failure of 2 reaches the limit
	if _, err := pdb.Exec(ctx, `UPDATE ewiki_outbox.entries SET next_at = now()`); err != nil {
		t.Fatal(err)
	}
	seen = nil
	if _, err := o.Drain(ctx, pdb); err != nil {
		t.Fatal(err)
	}
	if st, n := state("b"); st != "failed" || n != 2 {
		t.Fatalf("b after the limit: %s %d", st, n)
	}
	// 3 waits as long as 2 is open; a failed 2 no longer holds it back
	seen = nil
	if _, err := o.Drain(ctx, pdb); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(seen) != "[3]" {
		t.Fatalf("after 2 failed: %v", seen)
	}
}

// TestOutboxExactlyOnce: a crash between the wiki's transaction and the
// mark in the plugin's database makes the entry come again, but its
// consequence happens once (TakeOnce in the wiki's database).
func TestOutboxExactlyOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acct, c := e.outboxPlugin(t, []string{"audit.write"})
	for i := range 5 {
		if _, err := c.Exec(ctx, `SELECT ewiki_outbox.audit('main', $1, 'page', $2, '{}')`, acct.PluginID+".x", i); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.pool.Exec(ctx, `CREATE TABLE outbox_effects (uid uuid PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	var effects atomic.Int32
	crash := true
	dctx, cancel := context.WithCancel(ctx)
	o := &Outbox{PluginID: acct.PluginID, Limits: DefaultOutboxLimits(), Log: slog.New(slog.DiscardHandler),
		Apply: func(_ context.Context, pluginID string, en Entry) error {
			err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
				first, err := TakeOnce(ctx, tx, pluginID, en.UID)
				if err != nil || !first {
					return err
				}
				effects.Add(1)
				_, err = tx.Exec(ctx, `INSERT INTO outbox_effects VALUES ($1)`, en.UID)
				return err
			})
			if crash {
				cancel() // the wiki goes away before the entry is marked done
			}
			return err
		}}
	pdb := e.inDB(t, acct.Role)
	if _, err := o.Drain(dctx, pdb); err == nil {
		t.Fatal("the crash should break the round off")
	}
	_ = pdb.Close(ctx)
	pdb = e.inDB(t, acct.Role)
	crash = false
	for {
		n, err := o.Drain(ctx, pdb)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	var made, done int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM outbox_effects`).Scan(&made); err != nil {
		t.Fatal(err)
	}
	if err := pdb.QueryRow(ctx, `SELECT count(*) FROM ewiki_outbox.entries WHERE state = 'done'`).Scan(&done); err != nil {
		t.Fatal(err)
	}
	if made != 5 || done != 5 || effects.Load() != 5 {
		t.Fatalf("effects %d (counted %d), done %d; want 5 each", made, effects.Load(), done)
	}
}
