// Package safe runs background work so that a panic in it ends only that
// work, never the whole wiki. A panic in a goroutine of its own is not
// caught by the HTTP server or by the job runner: without a recover it
// stops the process with every request and job in it. Work that reads
// what others send (feeds, the database protocol of a plugin, messages of
// the collaborative editor) must not be able to do that (security review
// round 4).
//
// Every goroutine of the wiki starts through Go or GoErr; TestGoroutines
// finds any other go statement in internal/ and plugins/. The few that
// stay (the HTTP server, which recovers its handlers itself) carry a
// comment "// safe: reason" on the line before.
package safe

import (
	"fmt"
	"log/slog"
	"runtime/debug"
)

// Go runs f in a goroutine of its own. A panic in f is logged with its
// stack (what names the work) and ends only f; the deferred calls of f
// run as usual, so locks are released and wait groups are done.
func Go(log *slog.Logger, what string, f func()) {
	go func() {
		_ = Do(log, what, func() error { f(); return nil })
	}()
}

// GoErr runs f in a goroutine of its own and sends its result to done: the
// error f returns, or a panic in it as an error. For work whose end
// someone waits for, so the waiting side always learns that it ended.
func GoErr(log *slog.Logger, what string, done chan<- error, f func() error) {
	go func() { done <- Do(log, what, f) }()
}

// Do runs f and returns its error, or a panic in it as an error, logged
// with its stack (what names the work).
func Do(log *slog.Logger, what string, f func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			if log == nil {
				log = slog.Default()
			}
			log.Error("background work panicked", "work", what, "panic", v, "stack", string(debug.Stack()))
			err = fmt.Errorf("%s panicked: %v", what, v)
		}
	}()
	return f()
}
