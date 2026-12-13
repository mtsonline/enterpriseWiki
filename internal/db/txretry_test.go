package db

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestTxRetry: two transactions lock two rows the other way round, which
// PostgreSQL resolves by breaking one of them off. With TxRetry both end
// up done (the site reset failed this way while jobs wrote).
func TestTxRetry(t *testing.T) {
	url := os.Getenv("EWIKI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("EWIKI_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := OpenSchema(ctx, url, 4, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	table := pgx.Identifier{"txretry_" + t.Name()}.Sanitize()
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS `+table+`; CREATE TABLE `+table+` (id int PRIMARY KEY, n int NOT NULL);
		INSERT INTO `+table+` VALUES (1, 0), (2, 0)`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = pool.Exec(ctx, `DROP TABLE `+table) }()

	var runs, conflicts atomic.Int32
	// both hold their first row until the other has its first row too
	var first sync.WaitGroup
	first.Add(2)
	work := func(a, b int) error {
		var once sync.Once
		return TxRetry(ctx, pool, func(tx pgx.Tx) error {
			runs.Add(1)
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET n = n + 1 WHERE id = $1`, a); err != nil {
				return err
			}
			once.Do(func() { first.Done(); first.Wait() })
			_, err := tx.Exec(ctx, `UPDATE `+table+` SET n = n + 1 WHERE id = $1`, b)
			if IsConflict(err) {
				conflicts.Add(1)
			}
			return err
		})
	}
	errs := make(chan error, 2)
	go func() { errs <- work(1, 2) }()
	go func() { errs <- work(2, 1) }()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("not run again after the deadlock: %v", err)
		}
	}
	if conflicts.Load() == 0 || runs.Load() < 3 {
		t.Fatalf("no deadlock happened (%d runs): the test proves nothing", runs.Load())
	}
	var n1, n2 int
	if err := pool.QueryRow(ctx, `SELECT (SELECT n FROM `+table+` WHERE id=1), (SELECT n FROM `+table+` WHERE id=2)`).Scan(&n1, &n2); err != nil {
		t.Fatal(err)
	}
	if n1 != 2 || n2 != 2 {
		t.Fatalf("rows %d and %d, want 2 and 2: a broken-off run was kept", n1, n2)
	}
}
