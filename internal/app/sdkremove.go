package app

// Removing an installed SDK plugin (plan P5d, part 3). The plugin stops
// and its unpacked files go, also those of its previous version; its data
// stays: its own database and role, its files in sdk-plugins/<id>, its
// settings, outbox and inbox. Installing it again takes them up. Deleting
// the data is a step of its own (not yet built: it waits for the decision
// on a backup before deleting). The record stays as removed and is pruned
// like refused ones after core.plugins.sdk_package_keep_days.

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// RemoveSDKPackage removes the installed package id; it returns the record
// afterwards.
func (a *App) RemoveSDKPackage(ctx context.Context, id int64) (*SDKPackage, error) {
	if a.Site != "main" || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.Forbidden("packages of SDK plugins are installed on the main site")
	}
	cur, err := a.SDKPackage(ctx, id)
	if err != nil {
		return nil, err
	}
	if cur.State != "active" && cur.State != "disabled" {
		return nil, apperr.Conflict("only an installed plugin can be removed")
	}
	var dirs []string
	// no sync of this process between stopping the plugin and the records
	a.Instance.sdkSyncMu.Lock()
	err = pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		dirs = nil
		tag, err := tx.Exec(ctx, `UPDATE sdk_packages SET state='removed', decided_at=now() WHERE id=$1 AND state=$2`, cur.ID, cur.State)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("the installed version %s changed meanwhile", cur.Version)
		}
		dirs = append(dirs, cur.dir)
		rows, err := tx.Query(ctx, `UPDATE sdk_packages SET state='retired', decided_at=now()
			WHERE plugin_id=$1 AND state='previous' RETURNING dir`, cur.PluginID)
		if err != nil {
			return err
		}
		prev, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		dirs = append(dirs, prev...)
		// the lists of its sources kept for readers (other sites: their
		// next cleanup, plugin.sources.cleanup)
		if _, err := tx.Exec(ctx, `DELETE FROM sdk_source_kept WHERE plugin_id = $1`, cur.PluginID); err != nil {
			return err
		}
		// its preview pictures and texts (other sites: their job files.previews)
		if _, err := tx.Exec(ctx, `DELETE FROM file_previews WHERE plugin_id = $1`, cur.PluginID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `SELECT pg_notify($1, $2)`, sdkPackagesChannel, cur.PluginID)
		return err
	})
	if err == nil {
		a.Instance.SDK.Remove(cur.PluginID)
	}
	a.Instance.sdkSyncMu.Unlock()
	if err != nil {
		return nil, err
	}
	// the other processes stop it on the notification; a program that
	// still runs keeps running from its deleted file until then
	for _, d := range dirs {
		a.removeInstallDir(d)
	}
	return a.SDKPackage(ctx, id)
}
