// Package cli implements the ewiki command line interface. Every API
// function is available through "ewiki api", plus convenience commands for
// installation, users, plugins and configuration.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/pluginmgr"
	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/server"
	"github.com/mtsonline/enterprisewiki/internal/version"
	"github.com/mtsonline/enterprisewiki/web"
)

type env struct {
	configPath string
	site       string // --site / EWIKI_SITE (default main)
	outErr     error  // first failed write to stdout (e.g. a closed pipe)
	stdout     io.Writer
	stderr     io.Writer
	stdin      io.Reader
	log        *slog.Logger
}

const usage = `Enterprise Wiki %s

Usage: ewiki [--config FILE] [--site NAME] <command> [arguments]

Server
  serve                         start the HTTP server (applies migrations)
  setup [--non-interactive]     install: write config, migrate DB, create admin
  migrate                       apply pending database migrations
  version                       print the version

Generic API access (every API function, as superadmin or --as USER)
  api METHOD PATH [BODY]        e.g. ewiki api GET /api/v1/categories
                                BODY: JSON string, @file.json or - (stdin)

Users
  user list [QUERY]
  user create NAME [--admin] [--display-name N] [--email E] [--password-stdin]
  user invite ADDRESS [--display-name N] [--groups A,B]   account before the first single sign-on
  user emails NAME | user email-add NAME ADDRESS [--unconfirmed]
  user email-primary NAME ADDRESS | user email-remove NAME ADDRESS
  user identities NAME | user unlink NAME PROVIDER SUBJECT
  user alias NAME [ALIAS]       wiki user name (sign-in with it); without ALIAS: remove
  directory sync PROVIDER [--dry-run] [--force]   users and groups from LDAP/AD without a sign-in
  directory runs PROVIDER       newest runs of the directory sync
  directory adopt PROVIDER USER same person with a new directory id: keep the account
  login-page show               settings of the sign-in page
  login-page set [--passkey-autofill on|off] [--auto-redirect PROVIDER|none]
                 [--password-reset on|off] [--registration on|off] [--registration-domains D,D|none] [--registration-groups ID,ID|none]
  login-page button PROVIDER [--order N] [--label TEXT] [--hidden|--visible] [--reset]
  user sessions NAME | user logout NAME [SESSION-ID]   sessions; sign out one or all
  scim list | scim create NAME --provider P [--subject-from userName|externalId] [--on-delete disable|delete]
  scim token ID | scim delete ID   SCIM 2.0 provisioning clients (Entra ID, Okta, ...)
  user-fields list [--all] | user-fields add KEY --label-en TEXT [--label-de TEXT] [--type T]
                [--visibility nobody|users|public] [--editable-by self|admins] [--required] [--sort N]
  user-fields set KEY [the same flags] | archive KEY | restore KEY | purge KEY   fields of all user accounts ({{person.KEY}})
  user signin-preview PROVIDER USERNAME [--email E] [--verified] [--groups A,B] [--subject S]
                                what a sign-in would lead to (mapping, JIT, linking)
  user passwd NAME [--password-stdin]
  user disable NAME | user enable NAME | user unlock NAME
  user mfa-reset NAME           remove the second factors (app and e-mail)
  user networks NAME [NET...]   allowed IP addresses / CIDR networks (none: everywhere)

Guest cache
  cache status | cache clear

Media library
  media list|files|sources|published|upload|info|update|replace|edit|versions|purge-versions|restore|usage|acl|download|delete|viewers|open   (ewiki media for details)
  demo status|create|remove|rebuild|settings|reset-site   demo content of all features (create --visitor: account demo/demo); rebuild it, daily with settings --rebuild-at HH:MM; reset the site

License (Business Source License 1.1, free for private use of natural persons)
  site list | create NAME --host H[,H] [--title T] | update NAME [...] | delete NAME --yes
  site admins | site admins add|remove USER_ID     instance administrators
  cluster nodes | token | join TOKEN | revoke ID | security | authority   network of the cluster (ewiki cluster for details)
  license show | install KEY|@file|- | remove
  license notices               licenses of the third-party components

Import of content from other systems (.ewikiimport)
  import upload FILE --sha256 SUM   upload in parts; the check follows in the background
  import resume RUN-ID FILE     go on with an interrupted upload

Watches (e-mail on changes)
  watch list --as USER
  watch add category|element ID [--mode link|content] [--frequency instant|daily|weekly]
            [--no-recursive] --as USER
  watch remove WATCH_ID --as USER
  watch assign list | remove ID
  watch assign add user|group|role SUBJECT category|element TARGET_ID
            [--mode link|content] [--frequency instant|daily|weekly] [--no-recursive]
            [--mandatory] [--note TEXT]       centrally assigned watches

Permissions, audit log, drafts, notifications
  perm list                     all permissions (core and plugins)
  perm overview user|group|role|authenticated|guest [ID|NAME]
                                direct and effective permissions per category
  perm defaults set KEY...      global permissions of every signed-in user
  audit search [--q T] [--area A] [--action A] [--actor N] [--ip IP] [--from T] [--to T]
               [--entity-type T --entity-id ID] [--limit N]
  audit export [--format csv|jsonl] [filters]
  audit settings | audit settings set @file|-
  audit forward-test @file|-    send a test entry to a forwarding target (JSON as in settings)
  draft list | show ID | delete ID --as USER
  draft publish ID [--at RFC3339] [--category ID] [--silent] --as USER
  inbox [list] [--limit N] [--before ID] [--unread] | inbox read [ID...] --as USER

Personal settings
  pref list --as USER           settings of the user and their allowed values
  pref set KEY VALUE --as USER  e.g. pref set editor simple ("" removes it)

Translations of the user interface
  i18n status                   progress of every language
  i18n strings LANG [--filter todo|missing|outdated|custom|all] [--source ID]
  i18n set LANG KEY TEXT        e.g. i18n set de inbox.new_one "{n} neue Nachricht"
  i18n export LANG [--format json|xliff|po] [--source ID] [--filter all|missing|custom] > FILE
  i18n import LANG FILE|- [--format json|xliff|po]
  i18n add LANG | i18n remove LANG
  category translations ID      translation state of a category per language
  category translate ID LANG [--title T] [--description D] [--confirm] [--as USER]

Plugins
  plugin list
  plugin enable ID | plugin disable ID
  plugin install SOURCE [--ref TAG] [--build] [--accept-external]
                                SOURCE: catalog id, git URL, github.com/owner/repo
                                or directory; core plugins run with full rights,
                                sources neither official nor trusted need
                                --accept-external
  plugin remove ID [--build]
  plugin updates                check core and plugins for new GitHub releases
  plugin update ID [--build] [--accept-external]
                                install the latest release of a plugin
  plugin sources list | add PREFIX [--note TEXT] | remove PREFIX
                                trusted sources of the organisation's core plugins
  plugin sources check SOURCE   origin level of a source (official, organisation, external)
  plugin sources external allow|forbid
                                allow or forbid core plugins from external sources
  plugin sdk list               SDK plugins of the development mode (plugins.sdk_dev) and
                                errors in their configuration; whether they run: the
                                server's interface or API
  plugin sdk call PLUGIN METHOD PATH [--json BODY] [--as USER]
                                call an action of an SDK plugin (checked like any request)
  plugin sdk inspect FILE.ewp    read the package of an SDK plugin as the wiki will: its
                                files, grants and events (nothing is installed)
  plugin sdk install FILE.ewp   hand in the package of an SDK plugin; it waits for an
                                administrator's decision (never active by itself)
  plugin sdk packages           the packages handed in: waiting and refused
  plugin sdk refuse ID REASON   refuse a waiting package
  plugin sdk approve ID [--grant G]... [--net TARGET]... [--allow-internal] [--data-change]
                                install a waiting package with the grants and
                                targets you confirm (what you leave out it does not get);
                                a newer version updates the installed one, --data-change
                                confirms that it changes stored data
  plugin sdk verify ID [--grant G]...
                                check the plugin of a package with its examples on the
                                API and the command line, against a wiki of their own
  plugin sdk verify --dev PLUGIN
                                the same for a plugin of the development mode
  plugin sdk disable|enable ID  switch an installed plugin off (its data stays) or on
  plugin sdk rollback ID        go back from an installed plugin to its previous version
                                (not after a version that changed stored data)
  plugin sdk remove ID          remove an installed plugin; its data stays
  plugin sdk keys               the keys the wiki trusts for packages (change them with a
                                request of the action core.plugins.sdk.keys: keys request)
  plugin sdk revocations [import FILE]
                                the revocation list of the project the wiki has; import a
                                newer one signed by the project (instance administrators)
  plugin sdk outbox list PLUGIN [--state open|failed] | retry PLUGIN UID | discard PLUGIN UID
                                the outbox of an SDK plugin: waiting or failed entries;
                                try a failed one again or discard it (audit log)
  plugin sdk events list PLUGIN [--state open|failed] | retry PLUGIN EVENT | discard PLUGIN EVENT
                                the events of an SDK plugin: waiting or failed ones;
                                deliver a failed one again or discard it (audit log)
  plugin sdk files PLUGIN        the own file area of an SDK plugin: use and first files
  plugin sdk jobs PLUGIN         the jobs of an SDK plugin with their latest runs
  plugin sdk run-job PLUGIN JOB [--dry-run]
                                start a job of an SDK plugin by hand (where its manifest
                                allows it) and wait for its end; audit log
  plugin sdk options PLUGIN [--mail-external on|off] [--mail-html on|off] [--mail-attachments on|off] [--mail-bulk on|off]
                                what an SDK plugin may do beyond its grants: e-mail to other
                                addresses, HTML and attachments in e-mails (audit log)
  plugin sdk leftovers          what removed SDK plugins left behind: database, files,
                                settings, events
  plugin sdk delete-data PLUGIN --confirm PLUGIN [--own-backup]
                                back up and delete what a removed SDK plugin left behind
                                (instance administrators, recent sign-in)
  plugin-runner --socket PATH --secret-file PATH --programs DIR --data DIR --wiki-uid UID [--sandbox off] [--uid-range FIRST-LAST --uid-state FILE [--user UID:GID]]
                                the runner of SDK plugins: a service of its own under
                                another Linux user, without network (plugins.runner)
  plugin generate               regenerate plugins/all/zz_generated.go
  plugin build                  rebuild the binary (scripts/build.sh)

Configuration (config.yaml is the single source of truth)
  config show | config path | config validate
  config get KEY                e.g. ewiki config get ui.site_name (the value in force)
  config export [FILE]          the settings as a settings file (secrets as placeholders)
  config import FILE [--apply]  shows what a settings file changes; --apply changes it
  config set KEY VALUE          e.g. ewiki config set retention.trash_days 60

E-mail queue
  mail status                   transport, queue counts, oldest undelivered message
  mail list [--status S] [--q TEXT] [--limit N]
  mail show ID                  message with the delivery state of every recipient
  mail retry ID | mail delete ID
  mail test ADDRESS             send a test message now
  mail send                     deliver queued messages now
  mail bounces                  read the bounce mailbox now

Signatures
  signature verify FILE [--offline]  check an exported signature (record, method, seal of this wiki)
  signature keys                public seal keys of the wiki (fingerprints)
  keys backup make ID [FILE]    make the backup of the key file of an approved request
                                (--as the person who asked; FILE: form password, the
                                password from EWIKI_BACKUP_PASSWORD or stdin)
  keys backup test FILE|--shares  test run of a backup (password or shares from stdin)
  secrets restore-key FILE|--shares  write the key file of the vault from a backup
  secrets tpm-wrap|tpm-unwrap        bind the key file of the vault to the TPM (secrets.tpm) or undo it
                                (on the server, never over an existing key file)
  smime list|add|set|remove|revocation|settings  S/MIME certificates, revocation check and settings (plugin signature.smime, see ewiki smime)

Maintenance
  retention run                 apply retention rules now
  retention preview             show what a retention run would remove, per category
  jobs list | jobs run NAME     background jobs (mail, workflow timers, ...)

Environment: EWIKI_CONFIG (config path), EWIKI_LOG_LEVEL (debug|info|warn|error),
EWIKI_LOG_FORMAT (text|json). Variables from .env next to config.yaml are loaded.
`

// Main runs the CLI and returns the exit code.
func Main(args []string) int { return MainIO(args, os.Stdin, os.Stdout, os.Stderr) }

// MainIO runs the CLI with its own input and outputs (tests, embedding).
func MainIO(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	e := &env{stdout: stdout, stderr: stderr, stdin: stdin}
	e.configPath = os.Getenv("EWIKI_CONFIG")
	if e.configPath == "" {
		e.configPath = "config.yaml"
	}
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch {
		case args[0] == "--config" && len(args) > 1:
			e.configPath, args = args[1], args[2:]
		case strings.HasPrefix(args[0], "--config="):
			e.configPath, args = strings.TrimPrefix(args[0], "--config="), args[1:]
		case args[0] == "--site" && len(args) > 1:
			e.site, args = args[1], args[2:]
		case strings.HasPrefix(args[0], "--site="):
			e.site, args = strings.TrimPrefix(args[0], "--site="), args[1:]
		case args[0] == "-h" || args[0] == "--help":
			args = []string{"help"}
		default:
			e.eprintf("unknown option %s\n", args[0])
			return 2
		}
	}
	if abs, err := filepath.Abs(e.configPath); err == nil {
		e.configPath = abs
	}
	e.log = newLogger()
	slog.SetDefault(e.log)
	if len(args) == 0 {
		args = []string{"help"}
	}
	// Docker images: hand over to the binary built with additional plugins
	if exe := pluginmgr.Launch(context.Background(), sourceRoot(filepath.Dir(e.configPath)), e.configPath, args[0] == "serve", e.log); exe != "" {
		self, _ := os.Executable()
		env := append(withoutEnv(os.Environ(), "EWIKI_CHILD", "EWIKI_LAUNCHER"), "EWIKI_CHILD=1", "EWIKI_LAUNCHER="+self)
		if err := syscall.Exec(exe, append([]string{exe}, args...), env); err != nil { // #nosec G204 G702 -- the binary built for this installation
			e.log.Error("starting the binary with the additional plugins failed; continuing without them", "exe", exe, "err", err)
		}
	}
	err := e.dispatch(args)
	if errors.Is(err, errUnknownCommand) {
		e.eprintf("unknown command %q (see ewiki help)\n", args[0])
		return 2
	}
	if err == nil && e.outErr != nil {
		err = fmt.Errorf("writing the output: %w", e.outErr)
	}
	if err != nil {
		_, _, msg := apperr.Status(err)
		var ae *apperr.Error
		if !errors.As(err, &ae) {
			msg = err.Error()
		}
		e.eprintln("error:", msg)
		return 1
	}
	return 0
}

func newLogger() *slog.Logger {
	lvl := slog.LevelInfo
	switch strings.ToLower(os.Getenv("EWIKI_LOG_LEVEL")) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: lvl}
	if os.Getenv("EWIKI_LOG_FORMAT") == "json" {
		return slog.New(slog.NewJSONHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, opts))
}

func (e *env) withApp(migrate bool, fn func(ctx context.Context, a *app.App) error) error {
	return e.withAppSettings(migrate, nil, fn)
}

// withAppSettings is withApp with the first settings of a new installation
// (see app.InstanceOptions.Settings).
func (e *env) withAppSettings(migrate bool, settings map[string]any, fn func(ctx context.Context, a *app.App) error) error {
	ctx := identity.WithSite(identity.With(context.Background(), identity.CLI()), e.siteName())
	a, err := app.New(ctx, app.Options{ConfigPath: e.configPath, Log: e.log, Migrate: migrate, Site: e.siteName(), Settings: settings})
	if err != nil {
		return err
	}
	defer func() {
		handlers.Delete(a)
		a.Close()
	}()
	return fn(identity.WithScope(ctx, a.Scope), a)
}

// serve runs the server with background jobs, config reloading and restart support.
func (e *env) serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	noMigrate := fs.Bool("no-migrate", false, "do not apply migrations on start")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(e.configPath); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s not found - run \"ewiki setup\" first", e.configPath)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	in, err := app.OpenInstance(ctx, app.InstanceOptions{ConfigPath: e.configPath, Log: e.log, Migrate: !*noMigrate})
	if err != nil {
		return err
	}
	defer in.Close()
	a := in.Site("main")
	if a == nil {
		return errors.New("site main is not available")
	}
	restart := make(chan struct{}, 1)
	pm := pluginmgr.New(sourceRoot(a.Root), a.Config, func() {
		select {
		case restart <- struct{}{}:
		default:
		}
		stop()
	})
	pm.Attach(pluginmgr.Cluster{Enabled: func() bool { return a.Config.Get().Mode == "cluster" }, DB: a.DB,
		Publish: a.Bus.Publish, Subscribe: a.Bus.Subscribe}, e.log)
	srv := server.NewInstance(in, web.FS(), pm)
	srv.Background = func(ctx context.Context, a *app.App) {
		safe.Go(e.log, "events", func() { a.Bus.Run(ctx) })
		safe.Go(e.log, "maintenance", func() { e.jobs(ctx, a) })
		a.Workers.Start(ctx)
		if a.Site != "main" {
			safe.Go(e.log, "watching the configuration", func() { e.watchConfig(ctx, a) })
		}
	}
	a.PGVersion.LogStatus(ctx)
	in.StartSDKPlugins() // stopped by in.Close
	safe.Go(e.log, "restart lease", func() { pluginmgr.ReleaseRestartLease(ctx, a.DB, a.Config.Get().Server.Listen) })
	safe.Go(e.log, "watching the plugin folder", func() { pm.Watch(ctx, 10*time.Second) })
	safe.Go(e.log, "listening for settings", func() { in.ListenConfig(ctx) }) // changes of the settings in the database, at once
	safe.Go(e.log, "watching the configuration", func() { e.watchConfig(ctx, a) })
	safe.Go(e.log, "site sync", func() { in.RunSync(ctx, 15*time.Second) })
	if err := srv.Run(ctx); err != nil {
		return err
	}
	select {
	case <-restart:
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		env := os.Environ()
		if l := os.Getenv("EWIKI_LAUNCHER"); l != "" {
			// Docker image: the image binary decides again which binary to run
			exe, env = l, withoutEnv(env, "EWIKI_CHILD", "EWIKI_LAUNCHER")
		}
		in.Close()
		e.log.Info("restarting", "exe", exe)
		return syscall.Exec(exe, append([]string{exe}, os.Args[1:]...), env) // #nosec G204 G702 -- restart of the own binary
	default:
	}
	return nil
}

// watchConfig reloads the settings on SIGHUP, when a file changes and when
// another node changed them in the database.
func (e *env) watchConfig(ctx context.Context, a *app.App) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	// the file is looked at every 3 seconds (a local stat); the database
	// announces its changes (app.ListenConfig), and is compared besides
	// in the interval of the expert setting core.settings.check_seconds,
	// in case a notification was lost
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	wake := a.ConfigWake()
	lastErr := ""
	// the fingerprint of the fixed values: at the start, after a reload
	// and every minute (the nodes of a cluster are compared with it)
	report := func() {
		if err := a.ReportConfig(ctx); err != nil && ctx.Err() == nil {
			e.log.Warn("reporting the fingerprint of the configuration failed", "err", err)
		}
	}
	report()
	ticks := 0
	lastDB := time.Now()
	for {
		hupped, checkDB := false, false
		select {
		case <-ctx.Done():
			return
		case <-hup:
			hupped = true
		case <-wake:
			checkDB = true
		case <-t.C:
			if ticks++; ticks%20 == 0 {
				report()
			}
			checkDB = time.Since(lastDB) >= time.Duration(limits.Value(a.Config.Get(), limits.SettingsCheck))*time.Second
		}
		if checkDB {
			lastDB = time.Now()
		}
		changed, file, err := a.Config.Poll(checkDB)
		// a database that cannot be read is reported once, not every time
		if msg := fmt.Sprint(err); err != nil && msg != lastErr {
			e.log.Error("reading the settings from the database failed, keeping the loaded ones", "err", err)
			lastErr = msg
		} else if err == nil && checkDB {
			lastErr = ""
		}
		// SIGHUP reloads the files in any case
		file = file || hupped
		if !changed && !hupped {
			continue
		}
		before := a.Config.Get()
		if err := a.Config.Reload(); err != nil {
			e.log.Error("config reload failed, keeping previous configuration", "err", err)
			continue
		}
		e.log.Info("configuration reloaded")
		report()
		// changes from outside the wiki (ewiki config set, editing the
		// file) are recorded: the keys only, values can be secrets; a
		// change in the database was recorded by the node that made it
		if keys := config.ChangedKeys(before, a.Config.Get()); file && len(keys) > 0 {
			if err := audit.Log(identity.WithSite(ctx, a.Site), a.DB, "settings.file_changed", "settings", 0, nil, map[string]any{"keys": keys}); err != nil {
				e.log.Error("audit of the changed configuration failed", "err", err)
			}
		}
	}
}

// jobs runs periodic maintenance. In cluster mode only the node holding the
// advisory lock (leader) runs them.
func (e *env) jobs(ctx context.Context, a *app.App) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	// round: a panic ends this round only, the next comes in an hour
	var run func()
	round := func() { _ = safe.Do(e.log, "maintenance", func() error { run(); return nil }) }
	run = func() {
		if a.Workers.Paused != nil && a.Workers.Paused() {
			return // maintenance: nothing is cleaned up or deleted now
		}
		jctx := identity.WithScope(identity.WithSite(identity.With(ctx, identity.CLI()), a.Site), a.Scope)
		if a.Config.Get().Mode == "cluster" {
			conn, err := a.DB.Acquire(jctx)
			if err != nil {
				return
			}
			defer conn.Release()
			var ok bool
			lock := "ewiki.maintenance." + a.Site
			if err := conn.QueryRow(jctx, `SELECT pg_try_advisory_lock(hashtext($1))`, lock).Scan(&ok); err != nil || !ok {
				return
			}
			defer func() { _, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtext($1))`, lock) }() // released with the connection anyway
		}
		if err := a.Auth.Cleanup(jctx); err != nil {
			e.log.Error("session cleanup", "err", err)
		}
		if n, err := a.Files.GC(jctx); err != nil {
			e.log.Error("file cleanup", "err", err)
		} else if n > 0 {
			e.log.Info("unused files removed", "count", n)
		}
		if n := a.Files.PruneCache(7 * 24 * time.Hour); n > 0 {
			e.log.Info("cached derived files removed", "count", n)
		}
		if res, err := a.Content.RunRetention(jctx); err != nil {
			e.log.Error("retention", "err", err)
		} else if res.Revisions+res.MediaVersions+res.Audit > 0 || res.Trash > 0 {
			e.log.Info("retention applied", "revisions", res.Revisions, "media_versions", res.MediaVersions, "trash", res.Trash, "audit", res.Audit)
		}
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
		round()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			round()
		}
	}
}

// ---------------------------------------------------------------- config

func (e *env) config(args []string) error {
	if len(args) == 0 {
		args = []string{"show"}
	}
	switch args[0] {
	case "path":
		st, err := e.configStore()
		if err != nil {
			return err
		}
		e.println(st.Path())
		return nil
	case "show":
		st, err := e.configStore()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(st.Path()) // #nosec G304 -- configuration file of the installation
		if errors.Is(err, os.ErrNotExist) && st.Site() != "" {
			b, err = []byte("# no differences to the instance settings\n"), nil
		}
		if err != nil {
			return err
		}
		_, err = e.stdout.Write(b)
		return err
	case "validate":
		if _, err := e.configStore(); err != nil {
			return err
		}
		e.println("configuration is valid")
		return nil
	case "get":
		if len(args) != 2 {
			return errors.New("usage: ewiki config get KEY")
		}
		// the value in force: config.yaml over the settings in the database
		// (secrets masked); without the database the value of the file
		var view struct {
			Config config.Config `json:"config"`
			Locked []string      `json:"locked"`
		}
		err := e.withApp(false, func(ctx context.Context, a *app.App) error {
			return cliAPI(ctx, a).do("GET", "/api/v1/admin/settings", nil, &view)
		})
		if err != nil {
			e.eprintf("note: the database is not reachable (%v); showing the value of %s only\n", err, e.configPath)
			st, err := e.configStore()
			if err != nil {
				return err
			}
			view.Config = *st.Raw()
		}
		v, err := config.GetKey(&view.Config, args[1])
		if err != nil {
			return err
		}
		e.println(v)
		return nil
	case "export":
		// ewiki config export [FILE]: the settings file (kind: settings)
		if len(args) > 2 {
			return errors.New("usage: ewiki config export [FILE]")
		}
		var res struct{ File string }
		if err := e.withApp(false, func(ctx context.Context, a *app.App) error {
			return cliAPI(ctx, a).do("GET", "/api/v1/admin/settings/export", nil, &res)
		}); err != nil {
			return err
		}
		if len(args) == 1 {
			_, err := e.stdout.Write([]byte(res.File))
			return err
		}
		if err := os.WriteFile(args[1], []byte(res.File), 0o600); err != nil {
			return err
		}
		e.printf("settings written to %s\n", args[1])
		return nil
	case "import":
		return e.configImport(args[1:])
	case "set":
		if len(args) != 3 {
			return errors.New("usage: ewiki config set KEY VALUE")
		}
		st, err := e.configStore()
		if err != nil {
			return err
		}
		if st.Site() != "" && config.IsInstanceOnly(args[1]) {
			return fmt.Errorf("%s applies to the whole instance: set it without --site", args[1])
		}
		// the operator on the server: values may reference the environment
		if err := st.SetFixed(args[1], args[2]); err != nil {
			return err
		}
		e.printf("%s updated (running servers reload it automatically)\n", args[1])
		// approved exception (15.11.2026): the command edits the file
		// directly, so it also works while the database is down; it is
		// recorded in the audit log when the database is reachable
		err = e.withApp(false, func(ctx context.Context, a *app.App) error {
			ctx = identity.WithSite(identity.With(ctx, identity.CLI()), a.Site)
			return audit.Log(ctx, a.DB, "settings.config_set", "settings", 0, nil, map[string]string{"key": args[1]})
		})
		if err != nil {
			e.eprintf("note: not recorded in the audit log (%v)\n", err)
		}
		return nil
	}
	return fmt.Errorf("unknown config command %q", args[0])
}

// configImport: ewiki config import FILE [--apply]. Without --apply it
// only shows what would change.
func (e *env) configImport(args []string) error {
	apply := slices.Contains(args, "--apply")
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--apply" })
	if len(args) != 1 {
		return errors.New("usage: ewiki config import FILE [--apply]")
	}
	b, err := os.ReadFile(args[0]) // #nosec G304 -- the file the operator names
	if err != nil {
		return err
	}
	var res struct {
		Changes []config.Change `json:"changes"`
		Locked  []string        `json:"locked"`
		Skipped []string        `json:"skipped"`
		Applied bool            `json:"applied"`
	}
	if err := e.withApp(false, func(ctx context.Context, a *app.App) error {
		return cliAPI(ctx, a).do("POST", "/api/v1/admin/settings/import", map[string]any{"file": string(b), "apply": apply}, &res)
	}); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(e.stdout, 0, 4, 2, ' ', 0)
	rowln(tw, "SETTING\tNOW\tFROM THE FILE")
	for _, c := range res.Changes {
		row(tw, "%s\t%v\t%v\n", c.Key, c.Old, c.New)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, k := range res.Locked {
		e.printf("left out, set in config.yaml: %s\n", k)
	}
	for _, k := range res.Skipped {
		e.printf("left out, not carried by a settings file: %s\n", k)
	}
	switch {
	case len(res.Changes) == 0:
		e.println("nothing to change")
	case res.Applied:
		e.printf("%d settings changed\n", len(res.Changes))
	default:
		e.println("nothing changed yet: run again with --apply")
	}
	return nil
}

// configStore returns the settings of the selected site (--site): the
// instance settings for "main", otherwise the site's own file on top.
func (e *env) configStore() (*config.Store, error) {
	base, err := config.Open(e.configPath)
	if err != nil || e.siteName() == "main" {
		return base, err
	}
	if !db.ValidSiteName(e.siteName()) {
		return nil, fmt.Errorf("invalid site name %q", e.siteName())
	}
	return config.OpenSite(base, e.siteName())
}

// withoutEnv removes variables from an environment list.
func withoutEnv(env []string, keys ...string) []string {
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(keys, k) {
			out = append(out, kv)
		}
	}
	return out
}

// siteName returns the site local commands work on (--site, EWIKI_SITE).
func (e *env) siteName() string {
	if e.site != "" {
		return e.site
	}
	if s := os.Getenv("EWIKI_SITE"); s != "" {
		return s
	}
	return "main"
}

// printf, println and print write command output to stdout; the first
// failed write makes the command fail at the end.
func (e *env) printf(format string, a ...any) { e.keep(fmt.Fprintf(e.stdout, format, a...)) }
func (e *env) println(a ...any)               { e.keep(fmt.Fprintln(e.stdout, a...)) }
func (e *env) print(a ...any)                 { e.keep(fmt.Fprint(e.stdout, a...)) }

func (e *env) keep(_ int, err error) {
	if err != nil && e.outErr == nil {
		e.outErr = err
	}
}

// eprintf, eprintln, eprint and ewrite write messages to stderr; there is
// nowhere left to report a failure of these writes.
func (e *env) eprintf(format string, a ...any) { _, _ = fmt.Fprintf(e.stderr, format, a...) }
func (e *env) eprintln(a ...any)               { _, _ = fmt.Fprintln(e.stderr, a...) }
func (e *env) eprint(a ...any)                 { _, _ = fmt.Fprint(e.stderr, a...) }
func (e *env) ewrite(b []byte)                 { _, _ = e.stderr.Write(b) }

// row and rowln write a line of a table; write errors of a tabwriter are
// reported by its Flush, which every caller checks.
func row(tw *tabwriter.Writer, format string, a ...any) { _, _ = fmt.Fprintf(tw, format, a...) }
func rowln(tw *tabwriter.Writer, a ...any)              { _, _ = fmt.Fprintln(tw, a...) }

// errUnknownCommand: no hand-written command and no command of the action
// register matches.
var errUnknownCommand = errors.New("unknown command")

// dispatch runs a command: a command of the action register for actions
// without a hand-written one, else the hand-written commands.
func (e *env) dispatch(args []string) error {
	if a, n, ok := generated(args); ok {
		return e.runAction(a, args[n:])
	}
	if len(args) > 1 && args[0] == "help" {
		if a, _, ok := generated(args[1:]); ok {
			e.printf("%s", actionUsage(a))
			return nil
		}
	}
	var err error
	switch args[0] {
	case "help":
		e.printf(usage, version.Version)
		e.printf("%s", registerHelp())
	case "version":
		e.printf("ewiki %s (%s)\n", version.Version, version.Commit)
	case "serve":
		err = e.serve(args[1:])
	case "setup":
		err = e.setup(args[1:])
	case "migrate":
		err = e.withApp(true, func(ctx context.Context, a *app.App) error { return nil })
	case "api":
		err = e.api(args[1:])
	case "user":
		err = e.user(args[1:])
	case "scim":
		err = e.scim(args[1:])
	case "user-fields":
		err = e.userFields(args[1:])
	case "plugin":
		err = e.plugin(args[1:])
	case "plugin-runner":
		err = e.pluginRunner(args[1:])
	case "config":
		err = e.config(args[1:])
	case "mail":
		err = e.mailCmd(args[1:])
	case "jobs":
		err = e.jobsCmd(args[1:])
	case "watch":
		err = e.watchCmd(args[1:])
	case "import":
		err = e.importCmd(args[1:])
	case "audit":
		err = e.auditCmd(args[1:])
	case "perm":
		err = e.permCmd(args[1:])
	case "draft":
		err = e.draftCmd(args[1:])
	case "inbox":
		err = e.inboxCmd(args[1:])
	case "i18n":
		err = e.i18nCmd(args[1:])
	case "pref":
		err = e.prefCmd(args[1:])
	case "category":
		err = e.categoryCmd(args[1:])
	case "cache":
		err = e.cacheCmd(args[1:])
	case "media":
		err = e.media(args[1:])
	case "demo":
		err = e.demoCmd(args[1:])
	case "site":
		err = e.siteCmd(args[1:])
	case "cluster":
		err = e.clusterCmd(args[1:])
	case "license":
		err = e.licenseCmd(args[1:])
	case "signature":
		err = e.signatureCmd(args[1:])
	case "keys":
		err = e.keysCmd(args[1:])
	case "secrets":
		err = e.secretsCmd(args[1:])
	case "smime":
		err = e.smimeCmd(args[1:])
	case "directory":
		err = e.directoryCmd(args[1:])
	case "login-page":
		err = e.loginPage(args[1:])
	case "retention":
		// run: apply the rules now; preview: what a run would remove
		method, path := "POST", "/api/v1/admin/retention/run"
		switch {
		case len(args) > 1 && args[1] == "preview":
			method, path = "GET", "/api/v1/admin/retention/preview"
		case len(args) > 1 && args[1] != "run":
			return errUnknownCommand
		}
		err = e.withApp(false, func(ctx context.Context, a *app.App) error {
			var res json.RawMessage
			if err := cliAPI(ctx, a).do(method, path, nil, &res); err != nil {
				return err
			}
			printJSON(e.stdout, res)
			return nil
		})
	default:
		return errUnknownCommand
	}
	return err
}
