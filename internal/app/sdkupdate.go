package app

// Updates of installed SDK plugins (plan P5d, part 1). A newer version of
// an installed plugin is handed in like any package and waits; installing
// it switches the plugin over. Grants the installed version had and the
// new one still asks for are kept as confirmed; new ones need their own
// confirmation. A version that brings migrations not applied yet changes
// stored data: the administrator confirms that afterwards going back is
// possible only through the backup. The version before is kept as the
// previous one (for going back, part 2); the one before it is retired.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// SDKUpdateInfo tells, for a waiting package of an installed plugin, what
// installing it changes.
type SDKUpdateInfo struct {
	FromID        int64    `json:"from_id"`
	FromVersion   string   `json:"from_version"`
	FromState     string   `json:"from_state"`
	Grants        []string `json:"grants"` // confirmed for the installed version
	Net           []string `json:"net"`
	AllowInternal bool     `json:"allow_internal"`
	// Migrations: the package's migrations the installed version does not
	// have; installing changes stored data.
	Migrations []string `json:"migrations"`
	// Newer: the package's version is newer than the installed one (only
	// then can it be installed).
	Newer bool `json:"newer"`
	// SignerChanged: another key signed the new version than the
	// installed one, and it is not the project's: it cannot be installed
	// as an update (checkSigner).
	SignerChanged bool   `json:"signer_changed"`
	FromLevel     string `json:"from_level"`
}

// compareSemver compares two versions by the precedence of Semantic
// Versioning 2.0.0 (-1, 0, 1): major, minor and patch as numbers; a
// pre-release ranks below its release, its identifiers compare one by
// one (numbers below words); build metadata does not count. The versions
// are checked by the manifest's pattern before.
func compareSemver(a, b string) int {
	split := func(v string) (core []int, pre []string) {
		v, _, _ = strings.Cut(v, "+")
		v, p, hasPre := strings.Cut(v, "-")
		for _, s := range strings.SplitN(v, ".", 3) {
			n, _ := strconv.Atoi(s)
			core = append(core, n)
		}
		for len(core) < 3 {
			core = append(core, 0)
		}
		if hasPre {
			pre = strings.Split(p, ".")
		}
		return core, pre
	}
	ca, pa := split(a)
	cb, pb := split(b)
	for i := range 3 {
		if ca[i] != cb[i] {
			return cmpInt(ca[i], cb[i])
		}
	}
	switch {
	case len(pa) == 0 && len(pb) == 0:
		return 0
	case len(pa) == 0:
		return 1
	case len(pb) == 0:
		return -1
	}
	for i := 0; i < len(pa) && i < len(pb); i++ {
		na, ea := strconv.Atoi(pa[i])
		nb, eb := strconv.Atoi(pb[i])
		switch {
		case ea == nil && eb == nil:
			if na != nb {
				return cmpInt(na, nb)
			}
		case ea == nil:
			return -1
		case eb == nil:
			return 1
		default:
			if c := strings.Compare(pa[i], pb[i]); c != 0 {
				return c
			}
		}
	}
	return cmpInt(len(pa), len(pb))
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// newMigrations are the migration files of to that from does not have:
// installing to applies them (forward only), so it changes stored data.
func newMigrations(from, to *SDKPackageView) []string {
	have := map[string]bool{}
	if from != nil {
		for _, f := range from.Files {
			have[f.Path] = true
		}
	}
	var out []string
	if to != nil {
		for _, f := range to.Files {
			if strings.HasPrefix(f.Path, "migrations/") && strings.HasSuffix(f.Path, ".sql") && !have[f.Path] {
				out = append(out, f.Path)
			}
		}
	}
	slices.Sort(out)
	return out
}

// installedSDKRecord is the installed package of a plugin (installing,
// active or switched off), nil if there is none.
func (a *App) installedSDKRecord(ctx context.Context, q db.Querier, pluginID string) (*SDKPackage, error) {
	p, err := scanSDKPackage(q.QueryRow(ctx, `SELECT `+sdkPackageCols+` FROM sdk_packages
		WHERE plugin_id=$1 AND state IN ('installing', 'active', 'disabled')`, pluginID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// checkNewer refuses a package that is not newer than the installed
// version of its plugin (no downgrade: going back is a step of its own,
// only to the previous version).
func checkNewer(view *SDKPackageView, sum string, cur *SDKPackage) error {
	switch c := compareSemver(view.Version, cur.Version); {
	case c == 0 && sum == cur.SHA256:
		return apperr.Conflict("this package of %s is installed already", view.ID)
	case c == 0:
		return apperr.BadRequest("the package has the installed version %s of %s, but another content; a changed plugin needs a new version", view.Version, view.ID)
	case c < 0:
		return apperr.BadRequest("the package has version %s of %s, older than the installed version %s; going back is possible only to the previous version", view.Version, view.ID, cur.Version)
	}
	return nil
}

// checkSigner refuses an update signed by another key than the installed
// version (decision of the project owner, 09.12.2026: security first),
// unless the project signed it (level official) or the package carries the
// publisher's key change from the installed key, signed by both keys
// (pkg.KeyChange, checked by Verify). Another key may be a new key of the
// publisher, or someone else's trusted key trying to replace the plugin;
// without a key change the deliberate way is removing the plugin (its data
// stays) and installing the new package, with consent to every grant
// again.
func checkSigner(view *SDKPackageView, cur *SDKPackage) error {
	if cur.View == nil || view.Signature.Key == cur.View.Signature.Key || view.Signature.Level == pkg.LevelOfficial {
		return nil
	}
	if from := view.Signature.KeyChangedFrom; from != "" && from == cur.View.Signature.Key {
		return nil
	}
	return apperr.Conflict("version %s of %s is signed by another key than the installed version %s. An update needs the same key, a key of the project or a key change signed by the installed key. Otherwise remove the plugin (its data stays) and install the new package",
		view.Version, view.ID, cur.Version)
}

// withVersions fills in Update for the waiting packages of installed
// plugins and Rollback for installed packages with a previous version
// (one query for the whole list).
func (a *App) withVersions(ctx context.Context, list []*SDKPackage) error {
	var ids []string
	for _, p := range list {
		if p.State == "pending" || p.State == "active" || p.State == "disabled" {
			ids = append(ids, p.PluginID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := a.DB.Query(ctx, `SELECT `+sdkPackageCols+` FROM sdk_packages
		WHERE plugin_id = ANY($1) AND state IN ('installing', 'active', 'disabled', 'previous')`, ids)
	if err != nil {
		return err
	}
	cur, prev := map[string]*SDKPackage{}, map[string]*SDKPackage{}
	for rows.Next() {
		p, err := scanSDKPackage(rows)
		if err != nil {
			rows.Close()
			return err
		}
		if p.State == "previous" {
			prev[p.PluginID] = p
		} else {
			cur[p.PluginID] = p
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range list {
		switch c, b := cur[p.PluginID], prev[p.PluginID]; {
		case p.State == "pending" && c != nil:
			p.Update = &SDKUpdateInfo{FromID: c.ID, FromVersion: c.Version, FromState: c.State,
				Grants: c.Grants, Net: c.Net, AllowInternal: c.AllowInternal,
				Migrations: newMigrations(c.View, p.View), Newer: compareSemver(p.Version, c.Version) > 0,
				FromLevel: c.Level}
			if p.Update.Migrations == nil {
				p.Update.Migrations = []string{}
			}
			if c.View != nil && p.View != nil {
				p.Update.SignerChanged = checkSigner(p.View, c) != nil
			}
		case (p.State == "active" || p.State == "disabled") && b != nil:
			p.Rollback = &SDKRollbackInfo{ToID: b.ID, ToVersion: b.Version, Migrations: newMigrations(b.View, p.View)}
			if p.Rollback.Migrations == nil {
				p.Rollback.Migrations = []string{}
			}
			p.Rollback.Proven = len(p.Rollback.Migrations) > 0 && rollbackProof(p, b) != nil
		}
	}
	return nil
}

// updateSDKPackage installs rec over the installed package cur of the
// same plugin. On success the new version is active and cur the previous
// one. When it fails, the version before runs again – unless the update
// brought migrations: they may have changed stored data, so the version
// before stays switched off with the reason (switching it on checks it).
func (a *App) updateSDKPackage(ctx context.Context, rec, cur *SDKPackage, view *SDKPackageView, in SDKInstallInput, by *int64, prog, progSum string) (*SDKPackage, error) {
	if cur.State == "installing" {
		return nil, apperr.Conflict("the plugin %s is being installed; try again when that is done", view.ID)
	}
	if err := checkNewer(view, rec.SHA256, cur); err != nil {
		return nil, err
	}
	if err := checkSigner(view, cur); err != nil {
		return nil, err
	}
	added := newMigrations(cur.View, view)
	if len(added) > 0 {
		if !in.DataChange {
			return nil, apperr.BadRequest("this version changes stored data (%s). Going back to version %s is then possible only if the check shows that it runs with the changed data. Otherwise only the backup helps. Confirm this (data_change)", strings.Join(added, ", "), cur.Version)
		}
	}
	// the check with its examples, before anything changes (plan P5e)
	if err := a.requireSDKCheck(ctx, rec, in.Grants); err != nil {
		return nil, err
	}
	tag, err := a.DB.Exec(ctx, `UPDATE sdk_packages SET state='updating', decided_at=now(), decided_by=$2,
		grants=$3, net=$4, allow_internal=$5 WHERE id=$1 AND state='pending'`, rec.ID, by, in.Grants, in.Net, in.AllowInternal)
	if err != nil {
		if db.IsUniqueViolation(err) {
			return nil, apperr.Conflict("another version of the plugin %s is being installed", view.ID)
		}
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, apperr.Conflict("only a waiting package can be installed")
	}
	dir := a.sdkInstallDir(view.ID, view.Version, rec.SHA256, rec.ID)
	retired, err := a.switchSDK(ctx, rec, cur, view, in, dir, prog, progSum, len(added) > 0)
	if err != nil {
		// migrations run only when the new version starts: a failure
		// before that changed no stored data
		var early beforeStart
		a.failUpdate(ctx, rec, cur, view, dir, len(added) > 0 && !errors.As(err, &early), err)
		return a.SDKPackage(ctx, rec.ID)
	}
	for _, d := range retired {
		a.removeInstallDir(d)
	}
	return a.SDKPackage(ctx, rec.ID)
}

// switchSDK unpacks the new version, lets the nodes check it (cluster),
// stops the version before, starts the new one and records the switch.
// In a cluster, an update with migrations (changesData) first has every
// node stop the version before (decision of the project owner,
// 09.12.2026): no node may run it on data the new version migrates. It
// returns the directories of retired versions, to be removed.
func (a *App) switchSDK(ctx context.Context, rec, cur *SDKPackage, view *SDKPackageView, in SDKInstallInput, dir, prog, progSum string, changesData bool) ([]string, error) {
	if err := a.unpackSDKPackage(a.sdkPackagePath(rec.SHA256), dir); err != nil {
		return nil, beforeStart{fmt.Errorf("unpacking: %w", err)}
	}
	if a.Config.Get().Mode == "cluster" {
		if err := a.waitSDKNodes(ctx, rec.ID, dir); err != nil {
			return nil, beforeStart{err}
		}
		if changesData {
			if err := a.stopSDKEverywhere(ctx, rec.ID); err != nil {
				return nil, beforeStart{err}
			}
		}
	}
	// no sync of this process between changing the manager and the records
	a.Instance.sdkSyncMu.Lock()
	defer a.Instance.sdkSyncMu.Unlock()
	a.Instance.SDK.Remove(view.ID)
	if _, err := a.Instance.SDK.Add(installedOf(rec.ID, view.Signature.Level, dir, prog, progSum, in, nil)); err != nil {
		return nil, err
	}
	wctx, cancel := context.WithTimeout(ctx, sdkInstallWait)
	defer cancel()
	if err := a.Instance.SDK.Ensure(wctx, view.ID); err != nil {
		return nil, err
	}
	var retired []string
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		retired = nil
		// only the version right before is kept for going back
		rows, err := tx.Query(ctx, `UPDATE sdk_packages SET state='retired', decided_at=now()
			WHERE plugin_id=$1 AND state='previous' RETURNING dir`, view.ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err != nil {
				rows.Close()
				return err
			}
			retired = append(retired, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE sdk_packages SET state='previous' WHERE id=$1 AND state IN ('active', 'disabled')`, cur.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("the installed version %s changed meanwhile", cur.Version)
		}
		if _, err := tx.Exec(ctx, `UPDATE sdk_packages SET state='active', dir=$2, error='' WHERE id=$1 AND state='updating'`, rec.ID, dir); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `SELECT pg_notify($1, $2)`, sdkPackagesChannel, view.ID)
		return err
	})
	return retired, err
}

// failUpdate records a failed update and brings back the version before
// where that is safe.
func (a *App) failUpdate(ctx context.Context, rec, cur *SDKPackage, view *SDKPackageView, dir string, changesData bool, cause error) {
	ctx = context.WithoutCancel(ctx)
	msg := cause.Error()
	a.Instance.sdkSyncMu.Lock()
	if idOf(a.Instance.SDK, rec.ID) != "" {
		a.Instance.SDK.Remove(view.ID)
	}
	_ = os.RemoveAll(dir)
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE sdk_packages SET state='failed', error=$2 WHERE id=$1`, rec.ID, msg); err != nil {
			return err
		}
		if changesData && cur.State == "active" {
			why := fmt.Sprintf("the update to version %s failed and may have changed stored data; version %s may not run with them. Switching it on checks this; otherwise restore the backup or install a fixed version", view.Version, cur.Version)
			if _, err := tx.Exec(ctx, `UPDATE sdk_packages SET state='disabled', error=$2 WHERE id=$1 AND state='active'`, cur.ID, why); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, sdkPackagesChannel, view.ID)
		return err
	})
	a.Instance.sdkSyncMu.Unlock()
	if err != nil {
		a.Log.Error("recording a failed update of an SDK plugin", "plugin", view.ID, "err", err)
	}
	// the version before runs again (the sync adds an active record that
	// is not loaded)
	if err := a.Instance.syncSDKNow(ctx); err != nil {
		a.Log.Warn("SDK packages: syncing after a failed update", "err", err)
	}
	a.Log.Warn("updating an SDK plugin failed", "plugin", view.ID, "from", cur.Version, "to", view.Version, "err", msg)
}

// removeInstallDir removes the unpacked files of a retired version (only
// below the directory of installed packages).
func (a *App) removeInstallDir(dir string) {
	// below one of the places of installed packages (the place may have
	// changed since, with the runner's programs directory)
	clean := filepath.Clean(dir)
	inside := false
	for _, b := range []string{filepath.Join(a.sdkPackageDir(), "installed"), a.sdkInstalledBase()} {
		inside = inside || strings.HasPrefix(clean, b+string(filepath.Separator))
	}
	if dir == "" || !inside {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		a.Log.Warn("removing a retired SDK package", "dir", dir, "err", err)
	}
}

// stopSDKEverywhere (cluster, an update with migrations): marks the
// update so that every node's sync leaves out the version before
// (installedSDKPlugins) and stops it, and waits until every running node
// reports it stopped. Until the switch is recorded the plugin runs
// nowhere; if a node does not answer in time, the update fails before any
// migration ran, and the version before starts again everywhere.
func (a *App) stopSDKEverywhere(ctx context.Context, id int64) error {
	if _, err := a.DB.Exec(ctx, `UPDATE sdk_packages SET stop_before=true WHERE id=$1 AND state='updating'`, id); err != nil {
		return err
	}
	if _, err := a.DB.Exec(ctx, `SELECT pg_notify($1, $2)`, sdkPackagesChannel, "stop"); err != nil {
		return err
	}
	return a.waitNodesReport(ctx, id, "stopped", "did not stop the version before in time")
}

// beforeStart marks a failed update before the new version was started:
// its migrations did not run, stored data is unchanged.
type beforeStart struct{ err error }

func (e beforeStart) Error() string { return e.err.Error() }
func (e beforeStart) Unwrap() error { return e.err }
