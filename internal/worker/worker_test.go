package worker

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// TestPanicEndsOnlyTheRun (security review T3): a panic in a job is an
// error of that run; the process and the other jobs go on, and the job
// runs again.
func TestPanicEndsOnlyTheRun(t *testing.T) {
	r := New(nil, slog.New(slog.DiscardHandler), nil)
	runs := 0
	r.Register(Job{Name: "bad", Interval: time.Minute, Run: func(context.Context) error {
		runs++
		var m map[string]int
		m["x"] = 1 // a nil map: panics
		return nil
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
