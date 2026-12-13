package app

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// Changes of the settings reach every process at once: a save sends a
// notification on the channel configChannel in the same statement (see
// configBackend.Save), delivered with the commit. The notification only
// says that a scope has a new version; the table stays the one truth. A
// listener that was not connected may miss notifications, so after every
// (re)connection all sites compare their versions (as a watch of
// Kubernetes lists again after a break), and the watcher of each site
// compares them once a minute besides (a net for a notification lost
// without a break of the connection).

// configChannel is the channel of the notifications.
const configChannel = "ewiki_config"

// configWakeAll wakes every site (after a (re)connection of the listener).
const configWakeAll = "*"

// configWatch hands the notifications to the watchers of the sites.
type configWatch struct {
	mu   sync.Mutex
	subs map[string][]chan struct{}
}

// subscribe returns a channel that receives when the scope may have
// changed; a wake that is not taken yet is not repeated.
func (w *configWatch) subscribe(scope string) <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.subs == nil {
		w.subs = map[string][]chan struct{}{}
	}
	ch := make(chan struct{}, 1)
	w.subs[scope] = append(w.subs[scope], ch)
	return ch
}

// wake signals the watchers of a scope (configWakeAll: of every scope).
func (w *configWatch) wake(scope string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for s, chs := range w.subs {
		if scope != configWakeAll && s != scope {
			continue
		}
		for _, ch := range chs {
			select {
			case ch <- struct{}{}:
			default: // a wake is already waiting
			}
		}
	}
}

// ConfigWake returns a channel that receives when the settings of the site
// may have changed in the database (a save of another process, or a
// reconnection of the listener). ListenConfig feeds it.
func (a *App) ConfigWake() <-chan struct{} { return a.Instance.configWatch.subscribe(a.configScope()) }

// ListenConfig listens for changes of the settings until ctx ends, on a
// connection of its own; it connects again after a break (waiting at most
// 30 seconds) and then wakes every site to compare its version.
func (in *Instance) ListenConfig(ctx context.Context) {
	wait := time.Second
	for ctx.Err() == nil {
		// a panic ends this round only: listening starts again
		err := safe.Do(in.Log, "listening for settings", func() error { return in.listenConfig(ctx, func() { wait = time.Second }) })
		if ctx.Err() != nil {
			return
		}
		in.Log.Warn("listening for changes of the settings failed; connecting again", "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, 30*time.Second)
	}
}

func (in *Instance) listenConfig(ctx context.Context, connected func()) error {
	pc, err := in.Shared.Acquire(ctx)
	if err != nil {
		return err
	}
	// the connection listens for good: it leaves the pool and is closed here
	conn := pc.Hijack()
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(ctx, "LISTEN "+configChannel); err != nil {
		return err
	}
	connected()
	// what changed while nobody listened
	in.configWatch.wake(configWakeAll)
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		scope, _, _ := strings.Cut(n.Payload, ":")
		in.configWatch.wake(scope)
	}
}
