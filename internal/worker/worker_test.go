package worker

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/db"
)

// TestPanicEndsOnlyTheRun (security review T3): a panic in a job is an
// error of that run; the process and the other jobs go on, and the job
// runs again.
func TestPanicEndsOnlyTheRun(t *testing.T) {
	r := New(nil, slog.New(slog.DiscardHandler), nil)
	runs := 0
	r.Register(Job{Name: "bad", Interval: time.Minute, Run: func(context.Context) error {
		runs++
		panic("boom")
	}})
	ok := false
	r.Register(Job{Name: "good", Interval: time.Minute, Run: func(context.Context) error { ok = true; return nil }})
	for range 2 {
		if err := r.RunOnce(t.Context(), "bad"); err == nil || !strings.Contains(err.Error(), "panicked") {
			t.Fatalf("a panicking job: %v", err)
		}
	}
	if err := r.RunOnce(t.Context(), "good"); err != nil || !ok || runs != 2 {
		t.Fatalf("after a panic: %v, good ran %v, bad ran %d times", err, ok, runs)
	}
}

// TestClusterLocksKeepThePool: in cluster mode the locks of the jobs hold
// no connection of the pool. With as many running jobs as connections,
// every connection was held by a lock and the jobs waited for one in vain
// (found by the cluster test of tests/qa). Another node (a second
// registry) runs no job whose lock is held, and runs it after it is free.
func TestClusterLocksKeepThePool(t *testing.T) {
	url := os.Getenv("EWIKI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("EWIKI_TEST_DATABASE_URL not set")
	}
	pool, err := db.Open(t.Context(), url, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cluster := func() bool { return true }
	node1 := New(pool, slog.New(slog.DiscardHandler), cluster)
	defer node1.Close()
	node2 := New(pool, slog.New(slog.DiscardHandler), cluster)
	defer node2.Close()

	const jobs = 6 // more than the pool has connections
	var started sync.WaitGroup
	started.Add(jobs)
	all := make(chan struct{})
	go func() { started.Wait(); close(all) }()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for i := range jobs {
		node1.Register(Job{Name: fmt.Sprintf("job-%d", i), Interval: time.Minute, Run: func(ctx context.Context) error {
			started.Done()
			select { // all run at the same time
			case <-all:
			case <-ctx.Done():
				return fmt.Errorf("not all jobs started: %w", ctx.Err())
			}
			var one int
			return pool.QueryRow(ctx, `SELECT 1`).Scan(&one)
		}})
	}
	errs := make(chan error, jobs)
	for i := range jobs {
		go func() { errs <- node1.RunOnce(ctx, fmt.Sprintf("job-%d", i)) }()
	}
	for range jobs {
		if err := <-errs; err != nil {
			t.Fatalf("jobs at the same time with a small pool: %v", err)
		}
	}

	// a lock held by node 1 keeps node 2 from running the job
	hold, free := make(chan struct{}), make(chan struct{})
	node1.Register(Job{Name: "once", Interval: time.Minute, Run: func(context.Context) error {
		close(hold)
		<-free
		return nil
	}})
	ran := 0
	node2.Register(Job{Name: "once", Interval: time.Minute, Run: func(context.Context) error { ran++; return nil }})
	done := make(chan error, 1)
	go func() { done <- node1.RunOnce(ctx, "once") }()
	<-hold
	if err := node2.RunOnce(ctx, "once"); err != nil || ran != 0 {
		t.Fatalf("node 2 while node 1 holds the lock: %v, ran %d", err, ran)
	}
	close(free)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := node2.RunOnce(ctx, "once"); err != nil || ran != 1 {
		t.Fatalf("node 2 after node 1 is done: %v, ran %d", err, ran)
	}
}
