package app

// Going back to the previous version of an installed SDK plugin (plan
// P5d, part 2). Only the version right before is kept, and only when the
// installed version brought no migrations: its migrations may have changed
// stored data the previous version does not know, so going back after them
// is possible only through the backup (until the parity check, P5e, can
// show that the previous version runs on the migrated data). The installed
// version is retired; its files go with the record after
// core.plugins.sdk_package_keep_days (other nodes may still run it for a
// moment).

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// SDKRollbackInfo tells, for the installed package of a plugin, to which
// version it can go back.
type SDKRollbackInfo struct {
	ToID      int64  `json:"to_id"`
	ToVersion string `json:"to_version"`
	// Migrations: the installed version brought these; going back is then
	// possible only through the backup, unless Proven: the check of the
	// installed version showed that the previous one runs with exactly
	// these migrations (plan P5e).
	Migrations []string `json:"migrations"`
	Proven     bool     `json:"proven"`
}

// rollbackProof is what going back from the installed package cur to the
// previous one prev tolerates: the migrations cur brought (file name,
// version and sum, from cur's package), when cur's latest check proved
// that exactly prev (same record, same package) runs with exactly these.
// nil: not proven (or nothing to tolerate).
func rollbackProof(cur, prev *SDKPackage) []config.ToleratedMigration {
	v := cur.Verify
	if v == nil || v.Result == nil || !v.Result.Passed || v.Result.Rollback == nil || !v.Result.Rollback.Passed ||
		v.Previous == nil || v.Previous.ID != prev.ID || v.Previous.SHA256 != prev.SHA256 || cur.View == nil {
		return nil
	}
	sums := map[string]string{}
	for _, f := range cur.View.Files {
		sums[f.Path] = f.SHA256
	}
	var want []config.ToleratedMigration
	for _, p := range newMigrations(prev.View, cur.View) {
		name := path.Base(p)
		ver, err := strconv.Atoi(strings.SplitN(name, "_", 2)[0])
		if err != nil {
			return nil
		}
		want = append(want, config.ToleratedMigration{Version: ver, Name: name, Sum: sums[p]})
	}
	got := make([]config.ToleratedMigration, 0, len(v.Result.Rollback.Migrations))
	for _, m := range v.Result.Rollback.Migrations {
		got = append(got, config.ToleratedMigration{Version: m.Version, Name: m.Name, Sum: m.Sum})
	}
	order := func(a, b config.ToleratedMigration) int { return a.Version - b.Version }
	slices.SortFunc(want, order)
	slices.SortFunc(got, order)
	if len(want) == 0 || !slices.Equal(want, got) || config.ValidateTolerated(want) != nil {
		return nil
	}
	return want
}

// RollbackSDKPackage makes the previous version of the installed package
// id active again, with the grants confirmed for it back then. It returns
// the record of the previous version afterwards.
func (a *App) RollbackSDKPackage(ctx context.Context, id int64) (*SDKPackage, error) {
	if a.Site != "main" || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.Forbidden("packages of SDK plugins are installed on the main site")
	}
	cur, err := a.SDKPackage(ctx, id)
	if err != nil {
		return nil, err
	}
	if cur.State != "active" && cur.State != "disabled" {
		return nil, apperr.Conflict("only an installed plugin can go back to its previous version")
	}
	if cur.Rollback == nil {
		return nil, apperr.Conflict("there is no previous version of %s to go back to", cur.PluginID)
	}
	prev, err := a.SDKPackage(ctx, cur.Rollback.ToID)
	if err != nil {
		return nil, err
	}
	// after migrations only when the check proved it, tolerating exactly
	// those migrations
	var tolerate []config.ToleratedMigration
	if len(cur.Rollback.Migrations) > 0 {
		if tolerate = rollbackProof(cur, prev); tolerate == nil {
			return nil, apperr.Conflict("version %s changed stored data (%s); going back to version %s is possible only through the backup",
				cur.Version, strings.Join(cur.Rollback.Migrations, ", "), cur.Rollback.ToVersion)
		}
	}
	// checked again: keys may have been removed or revoked since
	view, err := a.readSDKPackageFile(ctx, a.sdkPackagePath(prev.SHA256))
	if err != nil {
		return nil, err
	}
	if view.ID != prev.PluginID || view.Version != prev.Version {
		return nil, apperr.BadRequest("the package file no longer matches its record")
	}
	if view.Signature.Level == pkg.LevelUnsigned && !a.Config.Get().Plugins.SDKUnsigned {
		return nil, apperr.BadRequest("the package is not signed; unsigned packages are allowed only with plugins.sdk_unsigned in config.yaml")
	}
	prog := path.Join("bin", "linux-"+runtime.GOARCH, view.ID)
	sum := ""
	for _, f := range view.Files {
		if f.Path == prog {
			sum = f.SHA256
		}
	}
	if sum == "" {
		return nil, apperr.BadRequest("the package has no program for this server (%s)", prog)
	}
	back := SDKInstallInput{Grants: prev.Grants, Net: prev.Net, AllowInternal: prev.AllowInternal}
	if err := a.switchBack(ctx, cur, prev, view, prog, sum, back, tolerate); err != nil {
		return nil, err
	}
	return a.SDKPackage(ctx, prev.ID)
}

// switchBack stops the installed version, starts the previous one and
// records the switch; if the previous one does not start, the installed
// version runs again as it did.
func (a *App) switchBack(ctx context.Context, cur, prev *SDKPackage, view *SDKPackageView, prog, sum string, back SDKInstallInput, tolerate []config.ToleratedMigration) error {
	a.Instance.sdkSyncMu.Lock()
	defer a.Instance.sdkSyncMu.Unlock()
	restore := func() {
		a.Instance.SDK.Remove(view.ID)
		if cur.State != "active" {
			return
		}
		curProg := path.Join("bin", "linux-"+runtime.GOARCH, cur.PluginID)
		curSum := ""
		for _, f := range cur.View.Files {
			if f.Path == curProg {
				curSum = f.SHA256
			}
		}
		if _, err := a.Instance.SDK.Add(installedOf(cur.ID, cur.Level, cur.dir, curProg, curSum,
			SDKInstallInput{Grants: cur.Grants, Net: cur.Net, AllowInternal: cur.AllowInternal}, cur.TolerateMigrations)); err != nil {
			a.Log.Error("SDK plugin: bringing back the installed version after a failed going back", "plugin", cur.PluginID, "err", err)
		}
	}
	a.Instance.SDK.Remove(view.ID)
	if _, err := a.Instance.SDK.Add(installedOf(prev.ID, view.Signature.Level, prev.dir, prog, sum, back, tolerate)); err != nil {
		restore()
		return apperr.BadRequest("version %s cannot be loaded: %s; version %s runs as before", prev.Version, err.Error(), cur.Version)
	}
	wctx, cancel := context.WithTimeout(ctx, sdkInstallWait)
	defer cancel()
	if err := a.Instance.SDK.Ensure(wctx, view.ID); err != nil {
		restore()
		return apperr.BadRequest("version %s does not start: %s; version %s runs as before", prev.Version, err.Error(), cur.Version)
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE sdk_packages SET state='retired', decided_at=now() WHERE id=$1 AND state=$2`, cur.ID, cur.State)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("the installed version %s changed meanwhile", cur.Version)
		}
		tol, err := json.Marshal(tolerate)
		if err != nil {
			return err
		}
		if tolerate == nil {
			tol = []byte("[]")
		}
		if tag, err = tx.Exec(ctx, `UPDATE sdk_packages SET state='active', error='', tolerate_migrations=$2 WHERE id=$1 AND state='previous'`, prev.ID, tol); err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("the previous version %s changed meanwhile", prev.Version)
		}
		_, err = tx.Exec(ctx, `SELECT pg_notify($1, $2)`, sdkPackagesChannel, view.ID)
		return err
	})
}
