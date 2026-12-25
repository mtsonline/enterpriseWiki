package app

// Installing a waiting package of an SDK plugin (plan P5c, part 2). An
// instance administrator confirms the grants and network targets one by
// one (what is not confirmed the plugin does not get); the wiki checks the
// package again (trust may have changed while it waited), unpacks it below
// the file storage, read-only, starts the plugin and waits until it runs.
// Only then is it active; anything that fails leaves nothing half active
// and says why. The processes of the wiki learn about a change through
// pg_notify and a check every 30 seconds, and start or stop the plugin.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/sdk/manifest"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// providerGrants see all data of an area, not only what a person may see
// (concept of the plugin contract, section 3): only for packages of the
// levels official, verified and organization.
var providerGrants = []string{"auth.provide", "content.index", "content.inspect", "files.inspect", "storage.provide", "office.provide",
	"mail.sign", "audit.export", "analytics.read", "ai.provide", "federation.provide"}

// sdkInstallWait bounds the wait for a newly installed plugin to run.
const sdkInstallWait = time.Minute

// sdkPackagesChannel tells the processes of the wiki that an installed
// package changed.
const sdkPackagesChannel = "ewiki_sdk_packages"

// SDKInstallInput is what the administrator confirms.
type SDKInstallInput struct {
	Grants        []string `json:"grants"`
	Net           []string `json:"net"`
	AllowInternal bool     `json:"allow_internal"`
	// DataChange: the administrator confirms that an update which changes
	// stored data (new migrations) can go back only through the backup.
	DataChange bool `json:"data_change"`
}

// InstallSDKPackage installs a waiting package with the confirmed grants
// and targets. It returns the record afterwards (active or failed).
func (a *App) InstallSDKPackage(ctx context.Context, id int64, in SDKInstallInput, by *int64) (*SDKPackage, error) {
	if a.Site != "main" || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.Forbidden("packages of SDK plugins are installed on the main site")
	}
	rec, err := a.SDKPackage(ctx, id)
	if err != nil {
		return nil, err
	}
	if rec.State != "pending" {
		return nil, apperr.Conflict("only a waiting package can be installed")
	}
	// checked again: keys may have been removed or revoked while it waited
	file := a.sdkPackagePath(rec.SHA256)
	view, err := a.readSDKPackageFile(ctx, file)
	if err != nil {
		return nil, err
	}
	if view.ID != rec.PluginID || view.Version != rec.Version {
		return nil, apperr.BadRequest("the package file no longer matches its record")
	}
	if view.Signature.Level == pkg.LevelUnsigned && !a.Config.Get().Plugins.SDKUnsigned {
		return nil, apperr.BadRequest("the package is not signed; unsigned packages are allowed only with plugins.sdk_unsigned in config.yaml")
	}
	if err := checkConfirmed(view, in); err != nil {
		return nil, err
	}
	if in.Grants == nil {
		in.Grants = []string{}
	}
	if in.Net == nil {
		in.Net = []string{}
	}
	if loaded, dev := a.Instance.SDK.Loaded(view.ID); loaded && dev {
		return nil, apperr.Conflict("the plugin %s runs in the development mode (plugins.sdk_dev); remove it there first", view.ID)
	}
	prog := path.Join("bin", "linux-"+runtime.GOARCH, view.ID)
	progSum := ""
	for _, f := range view.Files {
		if f.Path == prog {
			progSum = f.SHA256
		}
	}
	if progSum == "" {
		return nil, apperr.BadRequest("the package has no program for this server (%s)", prog)
	}
	if err := a.checkSDKInstallPlace(); err != nil {
		return nil, err
	}
	cur, err := a.installedSDKRecord(ctx, a.DB, view.ID)
	if err != nil {
		return nil, err
	}
	if cur != nil {
		return a.updateSDKPackage(ctx, rec, cur, view, in, by, prog, progSum)
	}
	// the check with its examples, after every other check of the input and
	// before anything changes (plan P5e)
	if err := a.requireSDKCheck(ctx, rec, in.Grants); err != nil {
		return nil, err
	}
	// claimed: at most one package of a plugin installs or is installed
	tag, err := a.DB.Exec(ctx, `UPDATE sdk_packages SET state='installing', decided_at=now(), decided_by=$2,
		grants=$3, net=$4, allow_internal=$5 WHERE id=$1 AND state='pending'`, id, by, in.Grants, in.Net, in.AllowInternal)
	if err != nil {
		if db.IsUniqueViolation(err) {
			return nil, apperr.Conflict("the plugin %s was installed meanwhile; try again", view.ID)
		}
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, apperr.Conflict("only a waiting package can be installed")
	}
	dir := a.sdkInstallDir(view.ID, view.Version, rec.SHA256, rec.ID)
	if err := a.installSDK(ctx, rec, view, in, dir, prog, progSum); err != nil {
		a.Instance.SDK.Remove(view.ID)
		_ = os.RemoveAll(dir)
		msg := err.Error()
		if _, uerr := a.DB.Exec(context.WithoutCancel(ctx), `UPDATE sdk_packages SET state='failed', error=$2 WHERE id=$1`, id, msg); uerr != nil {
			return nil, uerr
		}
		a.Log.Warn("installing an SDK plugin failed", "plugin", view.ID, "version", view.Version, "err", msg)
		return a.SDKPackage(ctx, id)
	}
	return a.SDKPackage(ctx, id)
}

// installSDK unpacks, starts and waits; then the package is active.
func (a *App) installSDK(ctx context.Context, rec *SDKPackage, view *SDKPackageView, in SDKInstallInput, dir, prog, progSum string) error {
	if err := a.unpackSDKPackage(a.sdkPackagePath(rec.SHA256), dir); err != nil {
		return fmt.Errorf("unpacking: %w", err)
	}
	if a.Config.Get().Mode == "cluster" {
		if err := a.waitSDKNodes(ctx, rec.ID, dir); err != nil {
			return err
		}
	}
	// From adding the plugin until its record is active, this process does
	// not sync: the sync would see a loaded plugin without an active record
	// and remove it. Taken only after the nodes' check, which needs the
	// sync of this process.
	a.Instance.sdkSyncMu.Lock()
	defer a.Instance.sdkSyncMu.Unlock()
	it := installedOf(rec.ID, view.Signature.Level, dir, prog, progSum, in, nil)
	if _, err := a.Instance.SDK.Add(it); err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, sdkInstallWait)
	defer cancel()
	if err := a.Instance.SDK.Ensure(wctx, view.ID); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE sdk_packages SET state='active', dir=$2, error='' WHERE id=$1 AND state='installing'`, rec.ID, dir); err != nil {
			return err
		}
		// the plugin's own account, visible from the start (sites with
		// accounts of their own get it on first use)
		if _, err := auth.PluginAccount(ctx, tx, view.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, sdkPackagesChannel, view.ID)
		return err
	})
}

// tolerate are the migrations the version runs with although it lacks
// them (the record's tolerate_migrations; never from an administrator's
// input).
func installedOf(pkgID int64, level, dir, prog, progSum string, in SDKInstallInput, tolerate []config.ToleratedMigration) sdkplugins.Installed {
	return sdkplugins.Installed{SDKDevPlugin: config.SDKDevPlugin{Program: filepath.Join(dir, filepath.FromSlash(prog)),
		Manifest: filepath.Join(dir, pkg.ManifestYAML), Net: slices.Clone(in.Net), AllowInternal: in.AllowInternal, Grants: slices.Clone(in.Grants),
		TolerateMigrations: slices.Clone(tolerate)},
		Package: pkgID, Level: level, ProgramSHA256: progSum}
}

// checkConfirmed: every confirmed grant and target is one the manifest
// asks for; provider grants only from the level organization up.
func checkConfirmed(view *SDKPackageView, in SDKInstallInput) error {
	asked := map[string]bool{}
	for _, g := range view.Grants {
		asked[g.Key] = true
	}
	if len(in.Grants) > 100 || len(in.Net) > 50 {
		return apperr.BadRequest("too many grants or targets")
	}
	for _, g := range in.Grants {
		if strings.HasPrefix(g, "net:") || !asked[g] {
			return apperr.BadRequest("the grant %s is not one the package asks for", g)
		}
		if slices.Contains(providerGrants, g) && view.Signature.Level == pkg.LevelUnsigned {
			return apperr.BadRequest("the grant %s sees all data of an area: only for signed packages (official, verified, organization)", g)
		}
	}
	for _, t := range in.Net {
		if !asked["net:"+strings.ToLower(t)] && !asked["net:"+t] {
			return apperr.BadRequest("the target %s is not one the package asks for", t)
		}
	}
	return nil
}

// readSDKPackageFile reads a kept package file as installing will.
func (a *App) readSDKPackageFile(ctx context.Context, file string) (*SDKPackageView, error) {
	f, err := os.Open(file) // #nosec G304 -- a package file below the wiki's storage, named by its SHA-256
	if err != nil {
		return nil, fmt.Errorf("the package file: %w", err)
	}
	defer f.Close()
	return a.ReadSDKPackage(ctx, f)
}

// unpackSDKPackage writes the files of a package into dest: through a
// directory of its own that is renamed when everything is written and
// checked, so dest is complete or absent. Programs are 0550, other files
// 0440 (in the runner's programs directory 0551 and folders 0751). The
// reader allows only the paths of the layout; every path is checked again
// to stay inside.
func (a *App) unpackSDKPackage(file, dest string) error {
	return UnpackSDKPackage(file, dest, a.sdkRunnerUnpack(), a.sdkPackageLimits())
}

// UnpackSDKPackage unpacks the package file into dest (which must not
// exist), checking it as it is read; forRunner: for the runner, whose
// plugins of users of their own pass through and run the program.
func UnpackSDKPackage(file, dest string, forRunner bool, lim pkg.Limits) error {
	f, err := os.Open(file) // #nosec G304 -- a package file below the wiki's storage, named by its SHA-256
	if err != nil {
		return err
	}
	defer f.Close()
	// with the runner, plugins of users of their own pass through and run
	// the program: x for others (no reading, no listing)
	dirMode, progMode := os.FileMode(0o750), os.FileMode(0o550)
	if forRunner {
		dirMode, progMode = 0o751, 0o551
	}
	if err := os.MkdirAll(filepath.Dir(dest), dirMode); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".unpack-*")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(tmp)
		}
	}()
	if err := os.Chmod(tmp, dirMode); err != nil { // #nosec G302 -- see dirMode
		return err
	}
	write := func(name string, mode os.FileMode, r io.Reader) error {
		full := filepath.Join(tmp, filepath.FromSlash(name))
		if rel, err := filepath.Rel(tmp, full); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%q leaves the package", name)
		}
		if err := os.MkdirAll(filepath.Dir(full), dirMode); err != nil {
			return err
		}
		out, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode) // #nosec G304 -- a path of the package's layout, checked above
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, r); err != nil { // #nosec G110 -- sizes bounded by the reader's limits
			_ = out.Close()
			return err
		}
		if err := out.Sync(); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	}
	p, err := pkg.Read(f, lim, func(name string, _ int64, executable bool, r io.Reader) error {
		mode := os.FileMode(0o440)
		if executable {
			mode = progMode
		}
		return write(name, mode, r)
	})
	if err != nil {
		return err
	}
	if err := write(pkg.ManifestYAML, 0o440, strings.NewReader(string(p.Manifest))); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	ok = true
	return nil
}

// SetSDKPackageActive switches an installed plugin off (it stops, its data
// stays) or on again (it starts, and must run, as when installing).
func (a *App) SetSDKPackageActive(ctx context.Context, id int64, on bool) (*SDKPackage, error) {
	if a.Site != "main" || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.Forbidden("packages of SDK plugins are installed on the main site")
	}
	rec, err := a.SDKPackage(ctx, id)
	if err != nil {
		return nil, err
	}
	from, to := "active", "disabled"
	wrongState := func() error { return apperr.Conflict("the plugin is not active") }
	if on {
		from, to = "disabled", "active"
		wrongState = func() error { return apperr.Conflict("the plugin is not switched off") }
	}
	if rec.State != from {
		return nil, wrongState()
	}
	// no sync of this process between changing the manager and the record:
	// it would add the plugin just switched off again, or remove the one
	// just switched on
	a.Instance.sdkSyncMu.Lock()
	defer a.Instance.sdkSyncMu.Unlock()
	if !on {
		a.Instance.SDK.Remove(rec.PluginID)
	} else {
		// checked again before it runs again
		view, err := a.readSDKPackageFile(ctx, a.sdkPackagePath(rec.SHA256))
		if err != nil {
			return nil, err
		}
		prog := path.Join("bin", "linux-"+runtime.GOARCH, view.ID)
		sum := ""
		for _, f := range view.Files {
			if f.Path == prog {
				sum = f.SHA256
			}
		}
		if _, err := a.Instance.SDK.Add(installedOf(rec.ID, view.Signature.Level, rec.dir, prog, sum,
			SDKInstallInput{Grants: rec.Grants, Net: rec.Net, AllowInternal: rec.AllowInternal}, rec.TolerateMigrations)); err != nil {
			return nil, apperr.BadRequest("%s", err.Error())
		}
		wctx, cancel := context.WithTimeout(ctx, sdkInstallWait)
		defer cancel()
		if err := a.Instance.SDK.Ensure(wctx, rec.PluginID); err != nil {
			a.Instance.SDK.Remove(rec.PluginID)
			return nil, apperr.BadRequest("the plugin does not start: %s", err.Error())
		}
	}
	err = pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE sdk_packages SET state=$2 WHERE id=$1 AND state=$3`, id, to, from)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return wrongState()
		}
		_, err = tx.Exec(ctx, `SELECT pg_notify($1, $2)`, sdkPackagesChannel, rec.PluginID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return a.SDKPackage(ctx, id)
}

// installedSDKPlugins are the active installed plugins, as the manager
// loads them (q reaches the shared schema).
func installedSDKPlugins(ctx context.Context, q db.Querier) ([]sdkplugins.Installed, error) {
	// an update with migrations in a cluster: the version before runs
	// nowhere until the switch (stopSDKEverywhere)
	rows, err := q.Query(ctx, `SELECT `+sdkPackageCols+` FROM sdk_packages p WHERE state='active'
		AND NOT EXISTS (SELECT 1 FROM sdk_packages u WHERE u.plugin_id=p.plugin_id AND u.state='updating' AND u.stop_before)
		ORDER BY plugin_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sdkplugins.Installed
	for rows.Next() {
		p, err := scanSDKPackage(rows)
		if err != nil {
			return nil, err
		}
		prog := path.Join("bin", "linux-"+runtime.GOARCH, p.PluginID)
		sum := ""
		for _, f := range p.View.Files {
			if f.Path == prog {
				sum = f.SHA256
			}
		}
		out = append(out, installedOf(p.ID, p.Level, p.dir, prog, sum, SDKInstallInput{Grants: p.Grants, Net: p.Net, AllowInternal: p.AllowInternal}, p.TolerateMigrations))
	}
	return out, rows.Err()
}

// syncSDKPackages brings the loaded installed plugins in line with the
// records: active ones not loaded are added (and started by the server),
// loaded ones no longer active are stopped.
func (in *Instance) syncSDKPackages(ctx context.Context) error {
	if err := in.checkSDKInstalling(ctx); err != nil {
		return err
	}
	list, err := installedSDKPlugins(ctx, in.Shared)
	if err != nil {
		return err
	}
	active := map[int64]bool{}
	for _, it := range list {
		active[it.Package] = true
	}
	// first remove, then add: a new version of a plugin replaces the
	// loaded one in the same pass
	for _, p := range in.SDK.List() {
		if p.Package > 0 && !active[p.Package] {
			in.SDK.Remove(p.ID)
		}
	}
	for _, it := range list {
		if loaded, _ := in.SDK.Loaded(idOf(in.SDK, it.Package)); loaded {
			continue
		}
		if _, err := in.SDK.Add(it); err != nil && !strings.Contains(err.Error(), "configured twice") {
			in.Log.Error("installed SDK plugin not started", "package", it.Package, "err", err)
		}
	}
	return in.reportSDKStopped(ctx)
}

// reportSDKStopped reports, for each update that has every node stop the
// version before, that this node no longer runs the plugin.
func (in *Instance) reportSDKStopped(ctx context.Context) error {
	node := nodeNameOf(in.Config.Get())
	rows, err := in.Shared.Query(ctx, `SELECT id, plugin_id FROM sdk_packages p WHERE state='updating' AND stop_before
		AND NOT EXISTS (SELECT 1 FROM sdk_package_nodes r WHERE r.package_id=p.id AND r.node=$1 AND r.stopped)`, node)
	if err != nil {
		return err
	}
	type upd struct {
		id     int64
		plugin string
	}
	var list []upd
	for rows.Next() {
		var u upd
		if err := rows.Scan(&u.id, &u.plugin); err != nil {
			rows.Close()
			return err
		}
		list = append(list, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range list {
		if loaded, _ := in.SDK.Loaded(u.plugin); loaded {
			continue
		}
		if _, err := in.Shared.Exec(ctx, `INSERT INTO sdk_package_nodes(package_id, node, ok, stopped) VALUES ($1,$2,true,true)
			ON CONFLICT (package_id, node) DO UPDATE SET stopped=true`, u.id, node); err != nil {
			return err
		}
	}
	return nil
}

// syncSDKNow syncs at once (under the lock of the sync).
func (in *Instance) syncSDKNow(ctx context.Context) error {
	in.sdkSyncMu.Lock()
	defer in.sdkSyncMu.Unlock()
	return in.syncSDKPackages(ctx)
}

// idOf is the plugin id of a loaded package ("" when not loaded).
func idOf(m *sdkplugins.Manager, pkgID int64) string {
	for _, p := range m.List() {
		if p.Package == pkgID {
			return p.ID
		}
	}
	return ""
}

// followSDKPackages keeps the server's plugins in line with the records:
// at once after a notification, and every 30 seconds (a lost
// notification only delays). The waits for notifications are never cut
// short: cancelling one would close its connection.
func (in *Instance) followSDKPackages() {
	ctx := in.pluginsCtx
	sync := func() {
		// a panic ends this round only: the next comes with the next tick
		if err := safe.Do(in.Log, "SDK packages: syncing", func() error { return in.syncSDKNow(ctx) }); err != nil && ctx.Err() == nil {
			in.Log.Warn("SDK packages: syncing failed", "err", err)
		}
	}
	in.pluginsWG.Add(2)
	safe.Go(in.Log, "SDK packages: syncing", func() {
		defer in.pluginsWG.Done()
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			sync()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	})
	safe.Go(in.Log, "SDK packages: listening", func() {
		defer in.pluginsWG.Done()
		for ctx.Err() == nil {
			err := safe.Do(in.Log, "SDK packages: listening", func() error {
				c, err := in.Shared.Acquire(ctx)
				if err != nil {
					return err
				}
				defer c.Release()
				if _, err := c.Exec(ctx, `LISTEN `+sdkPackagesChannel); err != nil {
					return err
				}
				defer func() { _, _ = c.Exec(context.Background(), `UNLISTEN `+sdkPackagesChannel) }()
				for {
					if _, err := c.Conn().WaitForNotification(ctx); err != nil {
						return err
					}
					sync()
				}
			})
			if err != nil && ctx.Err() == nil {
				in.Log.Warn("SDK packages: listening failed, trying again", "err", err)
				select {
				case <-ctx.Done():
				case <-time.After(5 * time.Second):
				}
			}
		}
	})
}

// waitSDKNodes (cluster, plan P5c, part 4): the package lies unpacked in
// the shared storage; every node that runs (it reported to config_nodes in
// the last two minutes) checks it and reports to sdk_package_nodes. The
// installation goes on only when all of them report it ready, and fails
// with the reason when one does not, or does not answer within
// core.plugins.sdk_cluster_wait_seconds.
func (a *App) waitSDKNodes(ctx context.Context, id int64, dir string) error {
	if _, err := a.DB.Exec(ctx, `UPDATE sdk_packages SET dir=$2 WHERE id=$1 AND state IN ('installing', 'updating')`, id, dir); err != nil {
		return err
	}
	if _, err := a.DB.Exec(ctx, `SELECT pg_notify($1, $2)`, sdkPackagesChannel, "check"); err != nil {
		return err
	}
	return a.waitNodesReport(ctx, id, "ok", "did not check the package in time")
}

// waitNodesReport waits until every running node (it reported to
// config_nodes in the last two minutes) reported for the package id:
// what "ok" (its check passed) or "stopped" (it stopped the version
// before). A failed check, or a node that does not answer within
// core.plugins.sdk_cluster_wait_seconds, is an error naming the node.
func (a *App) waitNodesReport(ctx context.Context, id int64, what, late string) error {
	// the column comes from this package only, never from input
	col := map[string]string{"ok": "r.ok", "stopped": "CASE WHEN r.stopped THEN true END"}[what]
	if col == "" {
		return fmt.Errorf("unknown report %q", what)
	}
	wait := time.Duration(limits.Value(a.Config.Get(), limits.SDKClusterWait)) * time.Second
	deadline := time.Now().Add(wait)
	for {
		var missing []string
		var failed, why string
		rows, err := a.DB.Query(ctx, `SELECT n.node, `+col+`, COALESCE(r.error, '') FROM config_nodes n
			LEFT JOIN sdk_package_nodes r ON r.package_id=$1 AND r.node=n.node
			WHERE n.scope='instance' AND n.seen_at > now() - interval '2 minutes' ORDER BY n.node`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var node, msg string
			var ok *bool
			if err := rows.Scan(&node, &ok, &msg); err != nil {
				rows.Close()
				return err
			}
			switch {
			case ok == nil:
				missing = append(missing, node)
			case !*ok && failed == "":
				failed, why = node, msg
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		switch {
		case failed != "":
			return fmt.Errorf("the node %s cannot run the package: %s", failed, why)
		case len(missing) == 0:
			return nil
		case time.Now().After(deadline):
			return fmt.Errorf("the nodes %s %s", strings.Join(missing, ", "), late)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// checkSDKInstalling (every server process): reports for each package
// being installed whether this node can run it – the unpacked program
// matches its sum and the manifest names the plugin.
func (in *Instance) checkSDKInstalling(ctx context.Context) error {
	node := nodeNameOf(in.Config.Get())
	rows, err := in.Shared.Query(ctx, `SELECT `+sdkPackageCols+` FROM sdk_packages p WHERE state IN ('installing', 'updating') AND dir <> ''
		AND NOT EXISTS (SELECT 1 FROM sdk_package_nodes r WHERE r.package_id=p.id AND r.node=$1)`, node)
	if err != nil {
		return err
	}
	var list []*SDKPackage
	for rows.Next() {
		p, err := scanSDKPackage(rows)
		if err != nil {
			rows.Close()
			return err
		}
		list = append(list, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range list {
		msg := ""
		prog := path.Join("bin", "linux-"+runtime.GOARCH, p.PluginID)
		sum := ""
		for _, f := range p.View.Files {
			if f.Path == prog {
				sum = f.SHA256
			}
		}
		switch {
		case sum == "":
			msg = "the package has no program for this node (" + prog + ")"
		default:
			if err := sdkplugins.CheckInstalledProgram(filepath.Join(p.dir, filepath.FromSlash(prog)), sum); err != nil {
				msg = err.Error()
			} else if raw, err := os.ReadFile(filepath.Join(p.dir, pkg.ManifestYAML)); err != nil { // #nosec G304 -- the unpacked package below the wiki's storage
				msg = err.Error()
			} else if mf, err := manifest.Load(raw); err != nil || mf.GetId() != p.PluginID {
				msg = "the unpacked manifest does not name the plugin " + p.PluginID
			}
		}
		if _, err := in.Shared.Exec(ctx, `INSERT INTO sdk_package_nodes(package_id, node, ok, error) VALUES ($1,$2,$3,$4)
			ON CONFLICT (package_id, node) DO NOTHING`, p.ID, node, msg == "", msg); err != nil {
			return err
		}
	}
	return nil
}
