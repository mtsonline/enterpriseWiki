package core_carousel

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// waitFor polls until cond holds (no fixed waits: the goroutines signal
// through the state of the runs).
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func waiters(f *inflight, id int64) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.run[id]; r != nil {
		return r.waiters
	}
	return -1
}

// A second fetch of the same feeds while one runs waits and takes its
// result: the feeds (and their images) are loaded once (saving a carousel
// and "Refresh" right after).
func TestFetchOnceAtATime(t *testing.T) {
	var f inflight
	var calls atomic.Int64
	release := make(chan struct{})
	failed := errors.New("feed down")
	fetch := func() error { calls.Add(1); <-release; return failed }
	first := make(chan error, 1)
	go func() { first <- f.do(context.Background(), 7, []string{"https://example.com/a"}, false, fetch) }()
	waitFor(t, "the first fetch", func() bool { return calls.Load() == 1 })
	second := make(chan error, 1)
	go func() { second <- f.do(context.Background(), 7, []string{"https://example.com/a"}, false, fetch) }()
	waitFor(t, "the second fetch to wait", func() bool { return waiters(&f, 7) == 1 })
	// another carousel is not held up
	if err := f.do(context.Background(), 8, []string{"https://example.com/a"}, false, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-first; err != failed {
		t.Fatalf("first: %v", err)
	}
	if err := <-second; err != failed {
		t.Fatalf("second: %v, want the result of the first", err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("%d fetches, want 1", n)
	}
	// afterwards a fetch runs again
	if err := f.do(context.Background(), 7, []string{"https://example.com/a"}, false, func() error { calls.Add(1); return nil }); err != nil || calls.Load() != 2 {
		t.Fatalf("a later fetch: %v, %d fetches", err, calls.Load())
	}
}

// A fetch of other feeds or with another permission (the carousel was
// changed while one ran) waits for the running one and then fetches anew.
func TestFetchAnewWhenChanged(t *testing.T) {
	for name, change := range map[string]func() ([]string, bool){
		"other feeds":        func() ([]string, bool) { return []string{"https://example.com/b"}, false },
		"another permission": func() ([]string, bool) { return []string{"https://example.com/a"}, true },
	} {
		var f inflight
		var calls atomic.Int64
		release := make(chan struct{})
		go func() {
			_ = f.do(context.Background(), 1, []string{"https://example.com/a"}, false, func() error { calls.Add(1); <-release; return nil })
		}()
		waitFor(t, name+": the first fetch", func() bool { return calls.Load() == 1 })
		feeds, allow := change()
		second := make(chan error, 1)
		go func() {
			second <- f.do(context.Background(), 1, feeds, allow, func() error { calls.Add(1); return nil })
		}()
		waitFor(t, name+": the second fetch to wait", func() bool { return waiters(&f, 1) == 1 })
		close(release)
		if err := <-second; err != nil || calls.Load() != 2 {
			t.Fatalf("%s: %v, %d fetches, want 2", name, err, calls.Load())
		}
	}
}

// A waiting fetch ends with its context (a request that was cancelled).
func TestFetchWaitEndsWithContext(t *testing.T) {
	var f inflight
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	go func() {
		_ = f.do(context.Background(), 1, nil, false, func() error { close(started); <-release; return nil })
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.do(ctx, 1, nil, false, func() error { t.Error("fetched while another fetch ran"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait: %v", err)
	}
}
