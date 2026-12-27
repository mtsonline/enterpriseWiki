// Package worker runs periodic background jobs of the core and of plugins
// (sending e-mail, workflow timers, search index synchronization).
//
// In cluster mode a job runs on one node at a time (PostgreSQL advisory lock
// per job name, held on one connection of its own per registry); jobs must
// nevertheless be safe to run concurrently (use FOR UPDATE SKIP LOCKED).
package worker

import (
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"runtime/debug"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// Job is a periodic job.
type Job struct {
	Name     string
	Interval time.Duration
	// Active reports whether the job should run (e.g. its plugin is enabled).
	Active func() bool
	Run    func(ctx context.Context) error
}

// Registry holds the jobs.
type Registry struct {
	mu      sync.Mutex
	jobs    map[string]*Job
	pool    *pgxpool.Pool
	log     *slog.Logger
	cluster func() bool
	running map[string]*sync.Mutex
	kick    map[string]chan struct{}
	locks   lockConn
	// Site separates the cluster locks of the sites of an instance.
	Site string
	// Scope of the app (see identity.Scope), carried by the contexts of jobs
	Scope identity.Scope
	// Paused: the jobs wait (maintenance mode); running a job by hand still
	// works
	Paused func() bool
}

// New creates a registry.
func New(pool *pgxpool.Pool, log *slog.Logger, cluster func() bool) *Registry {
	return &Registry{jobs: map[string]*Job{}, pool: pool, log: log, cluster: cluster, running: map[string]*sync.Mutex{}, kick: map[string]chan struct{}{}}
}

// Register adds a job (the name must be unique).
func (r *Registry) Register(j Job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j.Interval < time.Second {
		j.Interval = time.Second
	}
	if j.Active == nil {
		j.Active = func() bool { return true }
	}
	r.jobs[j.Name] = &j
	r.running[j.Name] = &sync.Mutex{}
	r.kick[j.Name] = make(chan struct{}, 1)
}

// Trigger asks a job to run as soon as possible (no-op if unknown or
// already triggered). Used e.g. to send e-mail right after it was queued.
func (r *Registry) Trigger(name string) {
	r.mu.Lock()
	ch := r.kick[name]
	r.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Names lists the registered jobs.
func (r *Registry) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.jobs))
	for n := range r.jobs {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (r *Registry) lockID(name string) int64 {
	h := fnv.New64a()
	key := "ewiki-job:" + name
	if r.Site != "" && r.Site != "main" {
		key = "ewiki-job:" + r.Site + ":" + name
	}
	_, _ = h.Write([]byte(key))
	return int64(h.Sum64() >> 1)
}

// RunOnce runs a job now (also used by tests and the admin "run now"). A
// panic in the job ends only this run, as an error: it never takes the
// whole process down (security review T3).
func (r *Registry) RunOnce(ctx context.Context, name string) (err error) {
	defer func() {
		if v := recover(); v != nil {
			r.log.Error("background job panicked", "job", name, "panic", v, "stack", string(debug.Stack()))
			err = fmt.Errorf("job %s panicked: %v", name, v)
		}
	}()
	if r.Site != "" {
		ctx = identity.WithSite(ctx, r.Site)
	}
	if r.Scope != 0 {
		ctx = identity.WithScope(ctx, r.Scope)
	}
	r.mu.Lock()
	j, ok := r.jobs[name]
	mu := r.running[name]
	r.mu.Unlock()
	if !ok {
		return apperr.NotFound("job " + name)
	}
	if !j.Active() {
		return nil
	}
	mu.Lock() // one run per process at a time
	defer mu.Unlock()
	ctx = identity.With(ctx, identity.CLI())
	if r.cluster != nil && r.cluster() {
		id := r.lockID(name)
		got, err := r.locks.try(ctx, r.pool, id)
		if err != nil || !got {
			return err
		}
		defer r.locks.release(id)
	}
	return j.Run(ctx)
}

// Close ends the connection of the cluster locks (the locks end with it).
func (r *Registry) Close() { r.locks.close() }

// lockConn is the one connection that holds the cluster locks of the jobs
// of a registry. A session lock lives on the connection that took it; a
// pool connection held for each running job starved the pool: with as
// many jobs as connections, every connection was held by a lock and the
// jobs inside waited for one in vain (found by the cluster test of
// tests/qa). If the connection breaks, its locks end with it, as they did
// with a pool connection; the next run connects again.
type lockConn struct {
	mu   sync.Mutex
	conn *pgx.Conn
}

// try takes the lock id without waiting; false: another node holds it.
func (l *lockConn) try(ctx context.Context, pool *pgxpool.Pool, id int64) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn == nil || l.conn.IsClosed() {
		c, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
		if err != nil {
			return false, fmt.Errorf("connection for the cluster locks: %w", err)
		}
		l.conn = c
	}
	var got bool
	if err := l.conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, id).Scan(&got); err != nil {
		l.drop()
		return false, err
	}
	return got, nil
}

// release gives the lock id back; a failure ends the connection and with
// it all its locks, so no lock stays behind.
func (l *lockConn) release(id int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn == nil || l.conn.IsClosed() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := l.conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, id); err != nil {
		l.drop()
	}
}

func (l *lockConn) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drop()
}

// drop closes the connection; the caller holds mu.
func (l *lockConn) drop() {
	if l.conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = l.conn.Close(ctx)
		l.conn = nil
	}
}

// Start runs all jobs periodically until ctx is cancelled.
func (r *Registry) Start(ctx context.Context) {
	if r.Site != "" {
		ctx = identity.WithSite(ctx, r.Site)
	}
	if r.Scope != 0 {
		ctx = identity.WithScope(ctx, r.Scope)
	}
	r.mu.Lock()
	jobs := make([]*Job, 0, len(r.jobs))
	for _, j := range r.jobs {
		jobs = append(jobs, j)
	}
	r.mu.Unlock()
	for _, j := range jobs {
		r.mu.Lock()
		kick := r.kick[j.Name]
		r.mu.Unlock()
		// RunOnce recovers a panic of the job; safe.Go one of the loop
		safe.Go(r.log, "job loop "+j.Name, func() {
			// small initial delay so the server is up first
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
			t := time.NewTicker(j.Interval)
			defer t.Stop()
			for {
				// while paused nothing runs; checked again at the next tick
				if r.Paused == nil || !r.Paused() {
					if err := r.RunOnce(ctx, j.Name); err != nil && ctx.Err() == nil {
						r.log.Error("background job failed", "job", j.Name, "err", err)
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				case <-kick:
				}
			}
		})
	}
}
