// Package sdkverify checks an SDK plugin before it is installed (plan
// P5e, decided by the project owner on 23.12.2026): its examples
// (actions[].examples in the manifest) run against a wiki of their own,
// with a database made for the check and thrown away after it, on the API
// and on the command line. They must give the same result on both ways;
// a person without the permission must be refused on every way; every
// action must have an example. Examples that need another system
// (requires) are reported as not checked until a test mode with simulated
// systems exists.
//
// The check runs in a process of its own: the server starts its own
// program with Arg first (like the sandbox launcher), the input as JSON on
// the standard input, the result as JSON on the standard output. A crash
// or a plugin that hangs never touches the server; the server ends the
// process after its time.
package sdkverify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/actions"
	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/plugindb"
	"github.com/mtsonline/enterprisewiki/internal/pluginmgr"
	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/sdkverify/contract"
	"github.com/mtsonline/enterprisewiki/internal/server"
)

// Arg, Input, Result: the contract between the server and the check
// (contract package, which the server uses without importing the check).
const Arg = contract.Arg

type (
	// Input is what the server hands to the check.
	Input = contract.Input
	// Check is the result of one example on one way, or of an action.
	Check = contract.Check
	// Result is the outcome: Passed when no check failed.
	Result = contract.Result
)

// States of a check.
const (
	Passed     = contract.Passed
	Failed     = contract.Failed
	NotChecked = contract.NotChecked
)

// maxInput bounds the input on the standard input.
const maxInput = 1 << 20

// Main is the check's process: Input on the standard input, Result on the
// standard output. The exit code is 0 when the check ran (passed or not).
func Main(_ []string) int {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	var in Input
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxInput))
	if err == nil {
		err = json.Unmarshal(raw, &in)
	}
	// the server ends a check that takes too long with SIGTERM first: the
	// check stops and still drops its databases
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	var res *Result
	if err != nil {
		res = &Result{Error: "the input of the check: " + err.Error()}
	} else if res, err = Run(ctx, in, log); err != nil {
		res = &Result{Error: err.Error()}
	}
	if err := json.NewEncoder(os.Stdout).Encode(res); err != nil {
		return 1
	}
	return 0
}

// Run makes the wiki of the check, starts the plugin in it, runs its
// examples and throws everything away again.
func Run(ctx context.Context, in Input, log *slog.Logger) (*Result, error) {
	switch {
	case in.PluginID == "" || !filepath.IsAbs(in.Program) || !filepath.IsAbs(in.Manifest):
		return nil, errors.New("plugin id, program and manifest (absolute paths) are needed")
	case in.DatabaseURL == "":
		return nil, errors.New("no database")
	}
	manifest, err := os.ReadFile(in.Manifest) // #nosec G304 -- the manifest of the package the server checks
	if err != nil {
		return nil, err
	}
	acts, err := ManifestActions(manifest, in.PluginID)
	if err != nil {
		return nil, err
	}

	// the database of the check
	dbURL, drop, err := throwawayDatabase(ctx, in.DatabaseURL)
	if err != nil {
		return nil, err
	}
	defer drop()

	dir, err := os.MkdirTemp("", "ewiki-verify-")
	if err != nil {
		return nil, err
	}
	// the plugin runs as the wiki's user below this folder, which only
	// that user may enter (MkdirTemp makes it 0700)
	defer os.RemoveAll(dir)

	c := config.Defaults()
	c.Database.URL = dbURL
	c.Storage.Path = filepath.Join(dir, "data")
	c.Server.RateLimit.Disabled = true // the examples run one after the other, quickly
	c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: in.Program, Manifest: in.Manifest, Grants: in.Grants}}
	if in.SandboxOff {
		c.Plugins.Sandbox = "off"
	}
	if r := in.Runner; r.Socket != "" {
		// the wiki's runner starts the plugin, in a directory of the check;
		// the plugin's user (its own or the runner's) passes through the
		// directories above it, never lists them
		if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(in.Token) || !filepath.IsAbs(r.Data) {
			return nil, errors.New("a check with the runner needs its token and the runner's data directory")
		}
		data := filepath.Join(r.Data, ".verify", in.Token)
		for _, d := range []string{filepath.Dir(data), data} {
			if err := os.Mkdir(d, 0o711); err != nil && !errors.Is(err, os.ErrExist) { // #nosec G301 -- only passing through (no listing), for the plugin's user
				return nil, err
			}
			if err := os.Chmod(d, 0o711); err != nil { // #nosec G302 -- only passing through, for the plugin's user
				return nil, err
			}
		}
		c.Plugins.Runner = config.PluginRunner{Socket: r.Socket, SecretFile: r.SecretFile, Data: data, Programs: r.Programs}
	}
	// this process is the check's: its instances (also the command line's
	// in-process one) give the runner the check's mark
	if err := os.Setenv(app.SDKCheckEnv, "1"); err != nil {
		return nil, err
	}
	adminPW, err := secret()
	if err != nil {
		return nil, err
	}
	adminPW = "Check-" + adminPW[:24] + "!" // the password rules want several kinds of characters
	ph := &phase{c: c, dir: dir, pluginID: in.PluginID, adminPW: adminPW, log: log}

	// the version to check
	var tolerate []config.ToleratedMigration
	if in.Previous != nil {
		if tolerate, err = newMigrations(in.Manifest, in.Previous.Manifest); err != nil {
			return nil, err
		}
	}
	newPlugin := config.SDKDevPlugin{Program: in.Program, Manifest: in.Manifest, Grants: in.Grants}
	res, err := ph.run(ctx, newPlugin, acts)
	if err != nil || !res.Passed || len(tolerate) == 0 {
		return res, err
	}
	rb, err := checkRollback(ctx, in, c, dir, adminPW, newPlugin, tolerate, log)
	if err != nil {
		return nil, err
	}
	res.Rollback = rb
	return res, nil
}

// checkRollback checks going back after an update's migrations, on a
// database of its own: the new version starts once, which migrates the
// plugin's own database, then the installed version runs its examples on
// it, tolerating exactly the update's migrations it lacks. The data of the
// examples of the update stay out, so that the installed version's
// examples find the state they expect.
func checkRollback(ctx context.Context, in Input, base *config.Config, dir, adminPW string, newPlugin config.SDKDevPlugin,
	tolerate []config.ToleratedMigration, log *slog.Logger) (*contract.Rollback, error) {
	prevManifest, err := os.ReadFile(in.Previous.Manifest) // #nosec G304 -- the manifest of the installed package
	if err != nil {
		return nil, err
	}
	prevActs, err := ManifestActions(prevManifest, in.PluginID)
	if err != nil {
		return nil, err
	}
	dbURL, drop, err := throwawayDatabase(ctx, in.DatabaseURL)
	if err != nil {
		return nil, err
	}
	defer drop()
	backDir := filepath.Join(dir, "back")
	if err := os.Mkdir(backDir, 0o700); err != nil {
		return nil, err
	}
	c := *base
	c.Database.URL = dbURL
	c.Storage.Path = filepath.Join(backDir, "data")
	ph := &phase{c: &c, dir: backDir, pluginID: in.PluginID, adminPW: adminPW, log: log}

	rb := &contract.Rollback{}
	for _, m := range tolerate {
		rb.Migrations = append(rb.Migrations, contract.Migration{Version: m.Version, Name: m.Name, Sum: m.Sum})
	}
	// the new version migrates (it runs no examples here)
	migrated, err := ph.run(ctx, newPlugin, nil)
	if err != nil {
		return nil, err
	}
	if !migrated.Passed {
		rb.Checks = migrated.Checks
		return rb, nil
	}
	back, err := ph.run(ctx, config.SDKDevPlugin{Program: in.Previous.Program, Manifest: in.Previous.Manifest, Grants: in.Previous.Grants,
		TolerateMigrations: tolerate}, prevActs)
	if err != nil {
		return nil, err
	}
	rb.Passed, rb.Checks = back.Passed, back.Checks
	return rb, nil
}

// newMigrations are the migrations of the plugin's own database in the
// package of manifest that the package of previous lacks (by version).
func newMigrations(manifest, previous string) ([]config.ToleratedMigration, error) {
	cur, err := readMigrations(manifest)
	if err != nil {
		return nil, err
	}
	old, err := readMigrations(previous)
	if err != nil {
		return nil, err
	}
	known := map[int]bool{}
	for _, m := range old {
		known[m.Version] = true
	}
	var out []config.ToleratedMigration
	for _, m := range cur {
		if !known[m.Version] {
			out = append(out, config.ToleratedMigration{Version: m.Version, Name: m.Name, Sum: m.Sum})
		}
	}
	return out, nil
}

// readMigrations reads the migrations next to a manifest (none: none).
func readMigrations(manifest string) ([]plugindb.Migration, error) {
	dir := filepath.Join(filepath.Dir(manifest), "migrations")
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return plugindb.ReadMigrations(dir)
}

// phase is one wiki of the check on its databases: the version to check
// and, after an update's migrations, the installed version on the same
// data. Each phase opens the wiki anew with its plugin in the development
// mode; the accounts and data of the phase before stay.
type phase struct {
	c        *config.Config
	dir      string
	pluginID string
	adminPW  string
	log      *slog.Logger
	n        int // phases so far
}

// run starts the wiki with plugin, runs the examples of acts and closes
// the wiki again. The plugin's own database is dropped afterwards, except
// after a phase without examples (acts nil): that one only migrates it for
// the next phase.
func (ph *phase) run(ctx context.Context, plugin config.SDKDevPlugin, acts []actions.Action) (*Result, error) {
	ph.n++
	c := *ph.c
	c.Plugins.SDKDev = []config.SDKDevPlugin{plugin}
	cfgPath := filepath.Join(ph.dir, "config.yaml")
	fileDoc, settings, err := config.SplitDocuments(&c)
	if err != nil {
		return nil, err
	}
	if err := config.WriteDocument(cfgPath, fileDoc); err != nil {
		return nil, err
	}
	a, err := app.New(ctx, app.Options{ConfigPath: cfgPath, Log: ph.log, Migrate: true, Settings: settings})
	if err != nil {
		return nil, fmt.Errorf("the wiki of the check: %w", err)
	}
	defer a.Close()
	// the plugin's own database of the check (made at its first start)
	drop := true
	defer func() {
		if drop {
			_ = plugindb.Drop(context.WithoutCancel(ctx), a.Instance.Shared, ph.pluginID)
		}
	}()

	if ph.n == 1 {
		cctx := identity.With(ctx, identity.CLI())
		rid, err := a.Auth.EnsureRole(cctx, "Administrators", "", true)
		if err != nil {
			return nil, err
		}
		if _, err := a.Auth.CreateLocalUserUnchecked(cctx, auth.NewUser{Username: "admin", Password: ph.adminPW, DisplayName: "Admin", Roles: []int64{rid}}); err != nil {
			return nil, err
		}
	}

	// the wiki on a socket only this process reaches
	sock := filepath.Join(ph.dir, fmt.Sprintf("wiki-%d.sock", ph.n))
	lis, err := net.Listen("unix", sock)
	if err != nil {
		return nil, err
	}
	web := fstest.MapFS{"index.html": {Data: []byte("<!DOCTYPE html><html><head><title>check</title></head><body><main id=\"app\"></main></body></html>")}}
	srv := server.NewInstance(a.Instance, web, pluginmgr.New(ph.dir, a.Config, nil))
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	safe.Go(ph.log, "sdk check: wiki", func() { _ = hs.Serve(lis) })
	defer hs.Close()

	a.Instance.SDK.Start()
	defer a.Instance.SDK.Stop()
	wctx, cancel := context.WithTimeout(ctx, time.Minute)
	err = a.Instance.SDK.WaitRunning(wctx, ph.pluginID)
	cancel()
	if err != nil {
		return &Result{Checks: []Check{{Action: ph.pluginID, State: Failed, Code: contract.CodeNoStart, Detail: err.Error()}}}, nil
	}

	// the command-line way reads the same configuration
	if err := os.Setenv("EWIKI_CONFIG", cfgPath); err != nil {
		return nil, err
	}
	r := newRunner(a, sock, ph.dir, ph.adminPW, acts)
	if err := r.admin.login("admin", ph.adminPW); err != nil {
		return nil, err
	}
	res := r.all(ctx)
	drop = acts != nil
	return res, nil
}

// databaseMade, when set (only by the tests), learns the name of every
// database of a check made, so that they can see it is dropped again.
var databaseMade func(name string)

// throwawayDatabase makes a database for the check next to the wiki's and
// returns its address and how to drop it.
func throwawayDatabase(ctx context.Context, wikiURL string) (string, func(), error) {
	u, err := url.Parse(os.ExpandEnv(wikiURL))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", nil, errors.New("the database address of the wiki must be a postgres:// address for the check")
	}
	pool, err := db.Open(ctx, u.String(), 2)
	if err != nil {
		return "", nil, err
	}
	n, err := secret()
	if err != nil {
		pool.Close()
		return "", nil, err
	}
	name := "ewiki_verify_" + n[:16]
	if _, err := pool.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		pool.Close()
		return "", nil, fmt.Errorf("the database of the check (the wiki's database user needs CREATEDB): %w", err)
	}
	if databaseMade != nil {
		databaseMade(name)
	}
	drop := func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		_, _ = pool.Exec(dctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
		pool.Close()
	}
	u.Path = "/" + name
	return u.String(), drop, nil
}

// secret is 32 random bytes in hex.
func secret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// IsCheckDatabase tells the databases of checks apart (the server drops
// those a check left behind).
func IsCheckDatabase(name string) bool { return strings.HasPrefix(name, "ewiki_verify_") }
