package plugindb

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// Plugin is the database of one plugin as the host uses it
// (sdkhost.Database): before each run the database, the role, the schema
// and the migrations are made ready, then the proxy serves the run's
// socket.
type Plugin struct {
	// Pool is a pool of the wiki's shared schema (it makes the role).
	Pool *pgxpool.Pool
	// Box seals the role's password.
	Box *secrets.Box
	// URL is the wiki's connection string (database.url).
	URL string
	// ID is the plugin's id; Migrations the directory of its SQL files.
	ID, Migrations string
	// Outbound is what the plugin may put into its outbox: its confirmed
	// grants and the notification kinds of its manifest.
	Outbound Outbound
	Limits   Limits
	// Tolerate are applied migrations the plugin's package does not have
	// that it may still run with: proven by the check of the update that
	// brought them (see Migrate). Empty for every ordinary start.
	Tolerate []Migration
	Log      *slog.Logger
	// Outbox starts the worker that takes over the plugin's outbox, once
	// its database is ready (nil: none, e.g. in tests of the host).
	Outbox func(acct Account, lim Limits)

	mu      sync.Mutex
	srv     *Server
	started sync.Once
}

var _ sdkhost.Database = (*Plugin)(nil)

// Prepare makes the database, role and schema if needed and runs the migrations
// not yet applied. What an administrator or the plugin's developer must
// fix (rights, a broken migration) is a refusal: the plugin is switched
// off with the reason.
func (p *Plugin) Prepare(ctx context.Context) error {
	acct, err := Ensure(ctx, p.Pool, p.URL, p.Box, p.ID, p.Limits, p.Outbound)
	if err != nil {
		return refusal(err)
	}
	if p.Limits.TempMB > 0 && !TempLimited(ctx, p.Pool, acct.Role) {
		p.Log.Warn("the temporary files of the plugin's database role are not limited: the wiki's database user may not set temp_file_limit (superuser or GRANT SET ON PARAMETER temp_file_limit)", "plugin", p.ID)
	}
	list, err := ReadMigrations(p.Migrations)
	if err != nil {
		return refusal(err)
	}
	applied, err := Migrate(ctx, p.URL, acct, list, p.Tolerate)
	for _, name := range applied {
		p.Log.Info("plugin migration applied", "plugin", p.ID, "migration", name)
	}
	if err != nil {
		return refusal(err)
	}
	srv, err := NewServer(p.URL, acct, p.Limits, p.Log)
	if err != nil {
		return refusal(err)
	}
	p.mu.Lock()
	p.srv = srv
	p.mu.Unlock()
	if p.Outbox != nil {
		p.started.Do(func() { p.Outbox(acct, p.Limits) })
	}
	return nil
}

// Serve answers the plugin's connections on lis (after Prepare).
func (p *Plugin) Serve(lis net.Listener, token string) {
	p.mu.Lock()
	srv := p.srv
	p.mu.Unlock()
	if srv == nil {
		_ = lis.Close()
		return
	}
	srv.Serve(lis, token)
}

// refusal marks what the host must not try again as such.
func refusal(err error) error {
	if errors.Is(err, ErrRefused) {
		return fmt.Errorf("%w: %v", sdkhost.ErrSpawnRefused, err)
	}
	return err
}
