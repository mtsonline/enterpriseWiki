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
	"fmt"
	"path"
	"runtime"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// SDKRollbackInfo tells, for the installed package of a plugin, to which
// version it can go back.
type SDKRollbackInfo struct {
	ToID      int64  `json:"to_id"`
	ToVersion string `json:"to_version"`
	// Migrations: the installed version brought these; going back is then
	// possible only through the backup.
	Migrations []string `json:"migrations"`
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
	if len(cur.Rollback.Migrations) > 0 {
		return nil, apperr.Conflict("version %s changed stored data (%s); going back to version %s is possible only through the backup",
			cur.Version, strings.Join(cur.Rollback.Migrations, ", "), cur.Rollback.ToVersion)
	}
	prev, err := a.SDKPackage(ctx, cur.Rollback.ToID)
	if err != nil {
		return nil, err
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
	if err := a.switchBack(ctx, cur, prev, view, prog, sum, back); err != nil {
		return nil, err
	}
	return a.SDKPackage(ctx, prev.ID)
}

// switchBack stops the installed version, starts the previous one and
// records the switch; if the previous one does not start, the installed
// version runs again as it did.
func (a *App) switchBack(ctx context.Context, cur, prev *SDKPackage, view *SDKPackageView, prog, sum string, back SDKInstallInput) error {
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
			SDKInstallInput{Grants: cur.Grants, Net: cur.Net, AllowInternal: cur.AllowInternal})); err != nil {
			a.Log.Error("SDK plugin: bringing back the installed version after a failed going back", "plugin", cur.PluginID, "err", err)
		}
	}
	a.Instance.SDK.Remove(view.ID)
	if _, err := a.Instance.SDK.Add(installedOf(prev.ID, view.Signature.Level, prev.dir, prog, sum, back)); err != nil {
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
		if tag, err = tx.Exec(ctx, `UPDATE sdk_packages SET state='active', error='' WHERE id=$1 AND state='previous'`, prev.ID); err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("the previous version %s changed meanwhile", prev.Version)
		}
		_, err = tx.Exec(ctx, `SELECT pg_notify($1, $2)`, sdkPackagesChannel, view.ID)
		return err
	})
}
