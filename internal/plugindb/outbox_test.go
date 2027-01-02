package plugindb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// outboxEnv is a plugin with audit.write confirmed and a connection of
// the plugin through the proxy.
func (e *env) outboxPlugin(t *testing.T, grants []string) (Account, *pgx.Conn) {
	t.Helper()
	return e.outboxPluginWith(t, Outbound{Grants: grants})
}

// outboxPluginWith is outboxPlugin with everything the plugin may put into
// its outbox (its notification kind is always <id>.assigned).
func (e *env) outboxPluginWith(t *testing.T, out Outbound) (Account, *pgx.Conn) {
	t.Helper()
	id := "test.outbox-" + randomHex(t, 4)
	lim := DefaultLimits()
	lim.Outbox.MaxOpen, lim.Outbox.PerMinute, lim.Outbox.MaxBytes = 20, 50, 2048
	out.NotifyKinds = []string{id + ".assigned"}
	acct, err := Ensure(context.Background(), e.pool, e.url, e.box, id, lim, out)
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

// TestOutboxAdmin: the administrator lists entries, tries a failed one
// again or discards it; only failed entries, and the record (audit) is
// part of the change.
func TestOutboxAdmin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acct, c := e.outboxPlugin(t, []string{"audit.write"})
	if got, err := Lookup(ctx, e.pool, acct.PluginID); err != nil || got.Role != acct.Role || got.Password != "" {
		t.Fatalf("lookup %+v %v", got, err)
	}
	if _, err := Lookup(ctx, e.pool, "test.none"); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("lookup of a plugin without database: %v", err)
	}
	for i := range 3 {
		if _, err := c.Exec(ctx, `SELECT ewiki_outbox.audit('main', $1, 'page', $2, '{}')`, acct.PluginID+".x", i); err != nil {
			t.Fatal(err)
		}
	}
	o := &Outbox{PluginID: acct.PluginID, Limits: OutboxLimits{MaxAttempts: 1}, Log: slog.New(slog.DiscardHandler),
		Apply: func(context.Context, string, Entry) error { return errors.New("the site is away") }}
	pdb := e.inDB(t, acct.Role)
	if _, err := o.Drain(ctx, pdb); err != nil {
		t.Fatal(err)
	}
	v, err := ListOutbox(ctx, pdb, "failed", 2)
	if err != nil || v.Failed != 3 || v.Open != 0 || len(v.Entries) != 2 || v.Entries[0].Error != "the site is away" {
		t.Fatalf("list %+v %v", v, err)
	}
	if _, err := ListOutbox(ctx, pdb, "done", 2); !errors.Is(err, ErrInvalid) {
		t.Fatalf("list of done entries: %v", err)
	}
	uid := v.Entries[0].UID

	// the record fails: nothing changes
	if _, err := RetryOutbox(ctx, pdb, uid, func(Entry) error { return errors.New("no audit") }); err == nil {
		t.Fatal("retry without record")
	}
	if _, err := DiscardOutbox(ctx, pdb, uid, func(Entry) error { return errors.New("no audit") }); err == nil {
		t.Fatal("discard without record")
	}
	if v, _ := ListOutbox(ctx, pdb, "failed", 10); v.Failed != 3 {
		t.Fatalf("after failed records: %+v", v)
	}

	var recorded []string
	rec := func(en Entry) error { recorded = append(recorded, en.UID); return nil }
	if en, err := RetryOutbox(ctx, pdb, uid, rec); err != nil || en.State != "open" || en.Attempts != 0 {
		t.Fatalf("retry %+v %v", en, err)
	}
	if _, err := RetryOutbox(ctx, pdb, uid, rec); !errors.Is(err, ErrNoEntry) {
		t.Fatalf("retry of an open entry: %v", err)
	}
	if _, err := DiscardOutbox(ctx, pdb, uid, rec); !errors.Is(err, ErrNoEntry) {
		t.Fatalf("discard of an open entry: %v", err)
	}
	other := v.Entries[1].UID
	if en, err := DiscardOutbox(ctx, pdb, other, rec); err != nil || en.UID != other || en.Kind != "audit" {
		t.Fatalf("discard %+v %v", en, err)
	}
	for _, bad := range []string{"x", "'; DROP TABLE x; --", strings.ToUpper(other)} {
		if _, err := DiscardOutbox(ctx, pdb, bad, rec); !errors.Is(err, ErrNoEntry) {
			t.Fatalf("discard of %q: %v", bad, err)
		}
	}
	if v, _ := ListOutbox(ctx, pdb, "open", 10); v.Open != 1 || v.Failed != 1 || len(v.Entries) != 1 || v.Entries[0].UID != uid {
		t.Fatalf("at the end %+v", v)
	}
	if strings.Join(recorded, ",") != uid+","+other {
		t.Fatalf("recorded %v", recorded)
	}
}

// TestOutboxPluginCrash: the plugin's connection breaks off in the middle
// of its transaction (as when the process is killed): neither its change
// nor the outbox entry remains.
func TestOutboxPluginCrash(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acct, c := e.outboxPlugin(t, []string{"audit.write"})
	if _, err := c.Exec(ctx, `CREATE TABLE things (id int PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO things VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT ewiki_outbox.audit('main', $1, 'thing', 1, '{}')`, acct.PluginID+".thing.made"); err != nil {
		t.Fatal(err)
	}
	// the socket goes away without a word, as with kill -9
	if err := c.PgConn().Conn().Close(); err != nil {
		t.Fatal(err)
	}
	pdb := e.inDB(t, acct.Role)
	deadline := time.Now().Add(10 * time.Second)
	for {
		var things, entries int
		if err := pdb.QueryRow(ctx, fmt.Sprintf(`SELECT (SELECT count(*) FROM %s.things), (SELECT count(*) FROM ewiki_outbox.entries)`,
			pgx.Identifier{acct.Role}.Sanitize())).Scan(&things, &entries); err != nil {
			t.Fatal(err)
		}
		if things != 0 || entries != 0 {
			t.Fatalf("after the crash: %d things, %d entries", things, entries)
		}
		var open int
		if err := pdb.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE usename = $1`, acct.Role).Scan(&open); err != nil {
			t.Fatal(err)
		}
		if open == 0 {
			break // the transaction is gone for good, not just still open
		}
		if time.Now().After(deadline) {
			t.Fatalf("the plugin's session stays open after the crash")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestOutboxRandomFailures: with consequences that fail at random and a
// worker that breaks off at random (before or after the wiki's
// transaction), every entry has its consequence exactly once in the end.
func TestOutboxRandomFailures(t *testing.T) {
	e := newEnv(t)
	if _, err := e.pool.Exec(context.Background(), `CREATE TABLE outbox_random (uid uuid PRIMARY KEY, n int NOT NULL DEFAULT 1)`); err != nil {
		t.Fatal(err)
	}
	// fixed seeds: the same failures in every run
	for seed := range uint64(4) {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) { outboxRandomRun(t, e, seed) })
	}
}

func outboxRandomRun(t *testing.T, e *env, seed uint64) {
	ctx := context.Background()
	acct, c := e.outboxPlugin(t, []string{"audit.write"})
	const n = 20
	for i := range n {
		if _, err := c.Exec(ctx, `SELECT ewiki_outbox.audit('main', $1, 'page', $2, '{}', $3, $4)`,
			acct.PluginID+".x", i, fmt.Sprint("k", i), fmt.Sprint("o", i%3)); err != nil {
			t.Fatal(err)
		}
	}
	rng := rand.New(rand.NewPCG(seed, 7)) // #nosec G404 -- random failures of a test
	var cancel context.CancelFunc
	o := &Outbox{PluginID: acct.PluginID, Limits: OutboxLimits{MaxAttempts: 1000}, Log: slog.New(slog.DiscardHandler),
		Apply: func(_ context.Context, pluginID string, en Entry) error {
			switch rng.IntN(5) {
			case 0:
				return errors.New("away for now")
			case 1:
				cancel() // the wiki goes away before its transaction
				return context.Canceled
			}
			err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
				first, err := TakeOnce(ctx, tx, pluginID, en.UID)
				if err != nil || !first {
					return err
				}
				// counts up: a second effect would show as n = 2
				_, err = tx.Exec(ctx, `INSERT INTO outbox_random (uid) VALUES ($1) ON CONFLICT (uid) DO UPDATE SET n = outbox_random.n + 1`, en.UID)
				return err
			})
			if err == nil && rng.IntN(4) == 0 {
				cancel() // the wiki goes away after its transaction, before the mark
			}
			return err
		}}
	pdb := e.inDB(t, acct.Role)
	for round := 0; ; round++ {
		if round > 500 {
			t.Fatal("the outbox does not empty")
		}
		var dctx context.Context
		dctx, cancel = context.WithCancel(ctx)
		_, err := o.Drain(dctx, pdb)
		cancel()
		if err != nil {
			// the broken-off round: a new connection, as after a restart
			_ = pdb.Close(ctx)
			pdb = e.inDB(t, acct.Role)
		}
		// waits are not part of this test
		if _, err := pdb.Exec(ctx, `UPDATE ewiki_outbox.entries SET next_at = now() WHERE state = 'open'`); err != nil {
			t.Fatal(err)
		}
		var open int
		if err := pdb.QueryRow(ctx, `SELECT count(*) FROM ewiki_outbox.entries WHERE state <> 'done'`).Scan(&open); err != nil {
			t.Fatal(err)
		}
		if open == 0 {
			break
		}
	}
	var rows, total int
	if err := e.pool.QueryRow(ctx, `SELECT count(*), coalesce(sum(r.n), 0) FROM outbox_random r JOIN sdk_outbox_done d ON d.uid = r.uid WHERE d.plugin_id = $1`, acct.PluginID).Scan(&rows, &total); err != nil {
		t.Fatal(err)
	}
	if rows != n || total != n {
		t.Fatalf("%d entries had %d consequences; want %d each", rows, total, n)
	}
}

// TestOutboxNotify: notifications only of the plugin's kinds (from the
// manifest), with recipients, texts per language, a link inside the wiki
// and an object of the wiki; only with the grant notify.send.
func TestOutboxNotify(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acct, c := e.outboxPlugin(t, []string{"notify.send"})
	kind := acct.PluginID + ".assigned"
	var created bool
	if err := c.QueryRow(ctx, `SELECT ewiki_outbox.notify('main', $1, '{3,4}', '{7}', '{"en": "Assigned", "de": "Zugewiesen"}', '{"en": ""}', '/c/5', 'category', 5)`,
		kind).Scan(&created); err != nil || !created {
		t.Fatalf("notify: %v %v", created, err)
	}
	title := `'{"en": "T"}'`
	refused := map[string]string{
		`SELECT ewiki_outbox.notify('main', 'other.assigned', '{3}', NULL, ` + title + `, '{"en": "x"}')`:                             "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', NULL, NULL, ` + title + `, '{"en": "x"}')`:                                "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{}', '{}', ` + title + `, '{"en": "x"}')`:                                "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{0}', NULL, ` + title + `, '{"en": "x"}')`:                               "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3,NULL}', NULL, ` + title + `, '{"en": "x"}')`:                          "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', array_fill(1::bigint, ARRAY[1001]), NULL, ` + title + `, '{}')`:           "54000",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, '{}', '{"en": "x"}')`:                                        "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, '{"en": ""}', '{"en": "x"}')`:                                "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, '{"en": 5}', '{"en": "x"}')`:                                 "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, '{"EN!": "x"}', '{"en": "x"}')`:                              "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, '["x"]', '{"en": "x"}')`:                                     "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, ` + title + `, jsonb_build_object('en', repeat('x', 2001)))`: "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, ` + title + `, '{"en": "x"}', 'https://example.com/')`:       "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, ` + title + `, '{"en": "x"}', '//example.com/')`:             "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, ` + title + `, '{"en": "x"}', '/\example.com/')`:             "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, ` + title + `, '{"en": "x"}', '/a b')`:                       "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, ` + title + `, '{"en": "x"}', NULL, 'user', 1)`:              "22023",
		`SELECT ewiki_outbox.notify('main', '` + kind + `', '{3}', NULL, ` + title + `, '{"en": "x"}', NULL, 'element', NULL)`:        "22023",
		`SELECT ewiki_outbox.notify('Main', '` + kind + `', '{3}', NULL, ` + title + `, '{"en": "x"}')`:                               "22023",
		// the kind of the plugin needs the grant notify.send; audit.write was not confirmed
		`SELECT ewiki_outbox.audit('main', '` + acct.PluginID + `.x', 'page', 1, '{}')`: "42501",
	}
	for q, want := range refused {
		if _, err := c.Exec(ctx, q); code(err) != want {
			t.Errorf("%s: %v, want %s", q, err, want)
		}
	}
	// without notify.send: no notification, even of its own kind
	other, oc := e.outboxPlugin(t, []string{"audit.write"})
	if _, err := oc.Exec(ctx, `SELECT ewiki_outbox.notify('main', $1, '{3}', NULL, '{"en": "T"}', '{"en": "x"}')`, other.PluginID+".assigned"); code(err) != "42501" {
		t.Fatalf("notify without the grant: %v", err)
	}
}

// TestOutboxMail: e-mails only with the grant mail.send, to people and
// groups of the wiki (never to other addresses), subject on one line.
func TestOutboxMail(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acct, c := e.outboxPlugin(t, []string{"mail.send"})
	var created bool
	if err := c.QueryRow(ctx, `SELECT ewiki_outbox.mail('main', '{3}', '{7}', '{"en": "Hello", "de": "Hallo"}', '{"en": "Text"}')`).Scan(&created); err != nil || !created {
		t.Fatalf("mail: %v %v", created, err)
	}
	subject := `'{"en": "S"}'`
	for q, want := range map[string]string{
		`SELECT ewiki_outbox.mail('main', NULL, NULL, ` + subject + `, '{"en": "x"}')`:                                 "22023",
		`SELECT ewiki_outbox.mail('main', '{-1}', NULL, ` + subject + `, '{"en": "x"}')`:                               "22023",
		`SELECT ewiki_outbox.mail('main', array_fill(1::bigint, ARRAY[1001]), NULL, ` + subject + `, '{"en": "x"}')`:   "54000",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "a\nBcc: x@example.com"}', '{"en": "x"}')`:              "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": ""}', '{"en": "x"}')`:                                   "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, ` + subject + `, '{"en": ""}')`:                                 "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, ` + subject + `, jsonb_build_object('en', repeat('x', 20001)))`: "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, ` + subject + `, '{"en": 1}')`:                                  "22023",
		`SELECT ewiki_outbox.mail('x y', '{3}', NULL, ` + subject + `, '{"en": "x"}')`:                                 "22023",
		// no other kinds without their grants
		`SELECT ewiki_outbox.audit('main', '` + acct.PluginID + `.x', 'page', 1, '{}')`: "42501",
	} {
		if _, err := c.Exec(ctx, q); code(err) != want {
			t.Errorf("%s: %v, want %s", q, err, want)
		}
	}
	_, oc := e.outboxPlugin(t, []string{"notify.send"})
	if _, err := oc.Exec(ctx, `SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}')`); code(err) != "42501" {
		t.Fatalf("mail without the grant: %v", err)
	}
}

// TestOutboxMailOptions: other addresses, HTML and attachments only where
// the administrator allowed them for the plugin, and well formed.
func TestOutboxMailOptions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	file := `'[{"name": "a.pdf", "content_type": "application/pdf", "data": "JVBERi0="}]'`
	calls := map[string]string{
		"address":    `SELECT ewiki_outbox.mail('main', NULL, NULL, '{"en": "S"}', '{"en": "x"}', addresses => '{x@example.com}')`,
		"html":       `SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', html => '{"en": "<p>x</p>"}')`,
		"attachment": `SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', attachments => ` + file + `)`,
	}
	_, off := e.outboxPlugin(t, []string{"mail.send"})
	for name, q := range calls {
		if _, err := off.Exec(ctx, q); code(err) != "42501" {
			t.Errorf("%s not allowed: %v", name, err)
		}
	}
	_, on := e.outboxPluginWith(t, Outbound{Grants: []string{"mail.send"}, MailExternal: true, MailHTML: true, MailAttachments: true})
	for name, q := range calls {
		if _, err := on.Exec(ctx, q); err != nil {
			t.Errorf("%s allowed: %v", name, err)
		}
	}
	for q, want := range map[string]string{
		`SELECT ewiki_outbox.mail('main', NULL, NULL, '{"en": "S"}', '{"en": "x"}', addresses => '{"Name <x@example.com>"}')`:                                             "22023",
		`SELECT ewiki_outbox.mail('main', NULL, NULL, '{"en": "S"}', '{"en": "x"}', addresses => '{"x@example.com, y@example.com"}')`:                                     "22023",
		`SELECT ewiki_outbox.mail('main', NULL, NULL, '{"en": "S"}', '{"en": "x"}', addresses => '{x}')`:                                                                  "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', html => '{"en": 1}')`:                                                                "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', attachments => '[]')`:                                                                "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', attachments => '[{"name": "a", "content_type": "text/plain"}]')`:                     "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', attachments => '[{"name": "a", "content_type": "text/plain; x=1", "data": ""}]')`:    "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', attachments => '[{"name": "a", "content_type": "text/plain", "data": "%%%"}]')`:      "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', attachments => '[{"name": "a", "content_type": "text/plain", "data": "", "x": 1}]')`: "22023",
	} {
		if _, err := on.Exec(ctx, q); code(err) != want {
			t.Errorf("%s: %v, want %s", q, err, want)
		}
	}
}

// TestOutboxMailImages: pictures of e-mails come as a set (put_images)
// only where HTML is allowed, well formed and within the size; an e-mail
// names an existing set; the wiki reads the set with the entry, and the
// set goes once no waiting or failed entry names it.
func TestOutboxMailImages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
	one := `'[{"cid": "a@example.com", "content_type": "image/png", "data": "` + png + `"}]'`
	_, off := e.outboxPlugin(t, []string{"mail.send"})
	if _, err := off.Exec(ctx, `SELECT ewiki_outbox.put_images('k', `+one+`)`); code(err) != "42501" {
		t.Fatalf("pictures without HTML: %v", err)
	}
	acct, on := e.outboxPluginWith(t, Outbound{Grants: []string{"mail.send"}, MailHTML: true})
	for q, want := range map[string]string{
		`SELECT ewiki_outbox.put_images('', ` + one + `)`: "22023",
		`SELECT ewiki_outbox.put_images('k', '[]')`:       "22023",
		`SELECT ewiki_outbox.put_images('k', '[{"cid": "a@example.com", "content_type": "image/svg+xml", "data": "PHN2Zy8+"}]')`:                                                                                                    "22023",
		`SELECT ewiki_outbox.put_images('k', '[{"cid": "a b", "content_type": "image/png", "data": "` + png + `"}]')`:                                                                                                               "22023",
		`SELECT ewiki_outbox.put_images('k', '[{"cid": "a@example.com", "content_type": "image/png", "data": "` + png + `", "x": 1}]')`:                                                                                             "22023",
		`SELECT ewiki_outbox.put_images('k', '[{"cid": "a@example.com", "content_type": "image/png", "data": "%%"}]')`:                                                                                                              "22023",
		`SELECT ewiki_outbox.put_images('k', '[{"cid": "a@example.com", "content_type": "image/png", "data": "` + png + `"}, {"cid": "a@example.com", "content_type": "image/png", "data": "` + png + `"}]')`:                       "22023",
		`SELECT ewiki_outbox.put_images('k', jsonb_build_array(jsonb_build_object('cid', 'a@example.com', 'content_type', 'image/png', 'data', translate(encode(convert_to(repeat('x', 6000000), 'UTF8'), 'base64'), E'\n', ''))))`: "54000",
		// an e-mail names an existing set, and has HTML
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', html => '{"en": "<p>x</p>"}', images_key => 'none')`: "22023",
	} {
		if _, err := on.Exec(ctx, q); code(err) != want {
			t.Errorf("%.120s: %v, want %s", q, err, want)
		}
	}
	var created bool
	if err := on.QueryRow(ctx, `SELECT ewiki_outbox.put_images('k', `+one+`)`).Scan(&created); err != nil || !created {
		t.Fatalf("a set: %v %v", created, err)
	}
	if err := on.QueryRow(ctx, `SELECT ewiki_outbox.put_images('k', `+one+`)`).Scan(&created); err != nil || created {
		t.Fatalf("the same set again: %v %v", created, err)
	}
	if _, err := on.Exec(ctx, `SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', images_key => 'k')`); code(err) != "22023" {
		t.Fatalf("pictures without HTML part: %v", err)
	}
	if _, err := on.Exec(ctx, `SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', html => '{"en": "<img src=\"cid:a@example.com\">"}', images_key => 'k')`); err != nil {
		t.Fatal(err)
	}
	// the wiki reads the entry with its pictures
	var got []Entry
	o := &Outbox{PluginID: acct.PluginID, Limits: DefaultOutboxLimits(), Log: slog.New(slog.DiscardHandler),
		Apply: func(_ context.Context, _ string, en Entry) error { got = append(got, en); return nil }}
	wc := e.inDB(t, acct.Role)
	if n, err := o.Drain(ctx, wc); err != nil || n != 1 {
		t.Fatalf("drain: %d %v", n, err)
	}
	if len(got) != 1 || len(got[0].Images) != 1 || got[0].Images[0].CID != "a@example.com" || got[0].Images[0].ContentType != "image/png" || len(got[0].Images[0].Data) == 0 {
		t.Fatalf("the entry with its pictures: %+v", got)
	}
	// done and older than a day: the set goes
	if _, err := wc.Exec(ctx, `UPDATE ewiki_outbox.images SET created_at = now() - interval '2 days'`); err != nil {
		t.Fatal(err)
	}
	if err := o.cleanup(ctx, wc); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := wc.QueryRow(ctx, `SELECT count(*) FROM ewiki_outbox.images`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("the set after its e-mail: %d %v", left, err)
	}
}

// TestOutboxMailPreheader: the preview text of an e-mail is per language
// one line of 1 to 200 characters, only with HTML, in mail and list mail;
// the wiki reads it with the entry.
func TestOutboxMailPreheader(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acct, on := e.outboxPluginWith(t, Outbound{Grants: []string{"mail.send"}, MailHTML: true, MailBulk: true})
	html := `html => '{"en": "<p>x {{unsubscribe_url}}</p>"}'`
	for q, want := range map[string]string{
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', preheader => '{"en": "P"}')`:                                                                  "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', ` + html + `, preheader => '{"en": ""}')`:                                                     "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', ` + html + `, preheader => '{"en": "two\nlines"}')`:                                           "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', ` + html + `, preheader => jsonb_build_object('en', repeat('x', 201)))`:                       "22023",
		`SELECT ewiki_outbox.mail('main', '{3}', NULL, '{"en": "S"}', '{"en": "x"}', ` + html + `, preheader => '{"EN!": "P"}')`:                                                   "22023",
		`SELECT ewiki_outbox.bulk_mail('main', '[{"address": "a@example.com", "subscription": 1}]', '{"en": "S"}', '{"en": "x {{unsubscribe_url}}"}', preheader => '{"en": "P"}')`: "22023",
	} {
		if _, err := on.Exec(ctx, q); code(err) != want {
			t.Errorf("%.140s: %v, want %s", q, err, want)
		}
	}
	if _, err := on.Exec(ctx, `SELECT ewiki_outbox.bulk_mail('main', '[{"address": "a@example.com", "subscription": 1}]', '{"en": "S"}', '{"en": "x {{unsubscribe_url}}"}', `+html+`, preheader => '{"en": "In short", "de": "Kurz gesagt"}')`); err != nil {
		t.Fatal(err)
	}
	var got []Entry
	o := &Outbox{PluginID: acct.PluginID, Limits: DefaultOutboxLimits(), Log: slog.New(slog.DiscardHandler),
		Apply: func(_ context.Context, _ string, en Entry) error { got = append(got, en); return nil }}
	if n, err := o.Drain(ctx, e.inDB(t, acct.Role)); err != nil || n != 1 {
		t.Fatalf("drain: %d %v", n, err)
	}
	var body struct {
		Preheader map[string]string `json:"preheader"`
	}
	if len(got) != 1 || json.Unmarshal(got[0].Body, &body) != nil || body.Preheader["de"] != "Kurz gesagt" {
		t.Fatalf("the entry with its preview text: %+v", got)
	}
}
