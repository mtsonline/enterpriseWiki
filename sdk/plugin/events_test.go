package plugin

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // the driver "pgx"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestAnswer: nil acknowledges; RetryAfter asks again after its wait
// (at most a day); any other error after DefaultRetryWait.
func TestAnswer(t *testing.T) {
	ev := &pluginv1.Event{Id: 7}
	if a := answer(ev, nil).GetAck(); a == nil || a.GetIds()[0] != 7 {
		t.Fatalf("ack %v", a)
	}
	if r := answer(ev, RetryAfter(2*time.Second, "down")).GetRetry(); r.GetAfterMs() != 2000 || r.GetReason() != "down" {
		t.Fatalf("retry %v", r)
	}
	if r := answer(ev, RetryAfter(48*time.Hour, "long")).GetRetry(); r.GetAfterMs() != (24 * time.Hour).Milliseconds() {
		t.Fatalf("a wait over a day %v", r)
	}
	if r := answer(ev, errors.New("broken")).GetRetry(); r.GetAfterMs() != DefaultRetryWait.Milliseconds() || r.GetReason() != "broken" {
		t.Fatalf("an error %v", r)
	}
}

// TestExactlyOnce: an event that comes again takes no second effect; a
// handler's error leaves no trace, so the event takes effect when it
// comes again.
func TestExactlyOnce(t *testing.T) {
	url := os.Getenv("EWIKI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("EWIKI_TEST_DATABASE_URL not set")
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	schema := "sdkinbox_" + hex.EncodeToString(b)
	ctx := context.Background()
	admin, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if _, err := admin.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.ExecContext(context.Background(), `DROP SCHEMA `+schema+` CASCADE`) })
	db, err := sql.Open("pgx", url+"&search_path="+schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `CREATE TABLE counted (n int NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	fail := true
	h := ExactlyOnce(db, func(ctx context.Context, tx *sql.Tx, ev *pluginv1.Event) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO counted VALUES (1)`); err != nil {
			return err
		}
		if fail {
			return errors.New("not now")
		}
		return nil
	})
	ev := &pluginv1.Event{Id: 41}
	if err := h(ctx, ev); err == nil {
		t.Fatal("the handler's error was lost")
	}
	fail = false
	for range 3 {
		if err := h(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM counted`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("took effect %d times %v", n, err)
	}
}
