package app

// The data an SDK plugin leaves behind when it is removed (plan P5d, part
// 3b): its own database and roles, its files (its directory and its file
// area in the wiki), its settings and options,
// and its events and outbox records in the wiki. Removing keeps all of it,
// so installing the plugin again takes it up. Deleting it is a step of its
// own, for plugins that are not installed: the wiki first writes a backup
// (decision of the project owner, 09.12.2026), then deletes the files (the
// step most likely to fail, with the runner's files), then the rest. If a
// step fails, the steps after it do not run and the reason is returned.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/plugindb"
	"github.com/mtsonline/enterprisewiki/internal/sdkfiles"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/sdk/manifest"
)

// SDKPluginData is what a plugin that is not installed left behind.
type SDKPluginData struct {
	PluginID string `json:"plugin_id"`
	Database bool   `json:"database"`
	Files    bool   `json:"files"`
	Settings bool   `json:"settings"`
	Events   int64  `json:"events"`
	// Account: the plugin's own account (users.kind = 'plugin') is left
	Account bool `json:"account"`
}

// SDKDataDeletion tells what deleting the data of a plugin did.
type SDKDataDeletion struct {
	PluginID string `json:"plugin_id"`
	// Backup: the files of the backup (empty when the administrator
	// confirmed an own backup because pg_dump is missing)
	Backup []string `json:"backup"`
}

// sdkDataDirs are where an SDK plugin's files may lie: below the storage,
// and below the runner's data folder.
func sdkDataDirs(c *config.Config, pluginID string) []string {
	dirs := []string{filepath.Join(c.Storage.Path, "sdk-plugins", pluginID)}
	if d := c.Plugins.Runner.Data; d != "" {
		dirs = append(dirs, filepath.Join(d, pluginID))
	}
	return dirs
}

// sdkPluginInUse: the plugin is installed (or its previous version is
// kept), or it is loaded in this process (development mode).
func (a *App) sdkPluginInUse(ctx context.Context, pluginID string) (bool, error) {
	if loaded, _ := a.Instance.SDK.Loaded(pluginID); loaded {
		return true, nil
	}
	var n int
	err := a.Instance.Shared.QueryRow(ctx, `SELECT count(*) FROM sdk_packages WHERE plugin_id=$1
		AND state IN ('installing', 'updating', 'active', 'disabled', 'previous')`, pluginID).Scan(&n)
	return n > 0, err
}

// SDKPluginLeftovers lists the plugins that are not installed but left
// data behind.
func (a *App) SDKPluginLeftovers(ctx context.Context) ([]SDKPluginData, error) {
	if a.Site != "main" || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.Forbidden("the data of SDK plugins belongs to the main site")
	}
	c := a.Config.Get()
	found := map[string]*SDKPluginData{}
	at := func(id string) *SDKPluginData {
		if found[id] == nil {
			found[id] = &SDKPluginData{PluginID: id}
		}
		return found[id]
	}
	rows, err := a.Instance.Shared.Query(ctx, `SELECT plugin_id, 'db', 0::bigint FROM sdk_plugin_db
		UNION ALL SELECT plugin_id, 'events', count(*) FROM sdk_events GROUP BY plugin_id
		UNION ALL SELECT DISTINCT plugin_id, 'package', 0 FROM sdk_packages
		UNION ALL SELECT DISTINCT plugin_id, 'area', 0 FROM sdk_plugin_files
		UNION ALL SELECT subject, 'account', 0 FROM users WHERE kind = 'plugin'
		UNION ALL SELECT DISTINCT plugin_id, 'in-use', 0 FROM sdk_packages
			WHERE state IN ('installing', 'updating', 'active', 'disabled', 'previous')`)
	if err != nil {
		return nil, err
	}
	var known []string
	inUse := map[string]bool{}
	for rows.Next() {
		var id, kind string
		var n int64
		if err := rows.Scan(&id, &kind, &n); err != nil {
			rows.Close()
			return nil, err
		}
		switch kind {
		case "db":
			at(id).Database = true
		case "events":
			at(id).Events = n
		case "account":
			at(id).Account = true
		case "area":
			at(id).Files = true
		case "package":
			known = append(known, id)
		case "in-use":
			inUse[id] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, base := range []string{filepath.Join(c.Storage.Path, "sdk-plugins"), c.Plugins.Runner.Data} {
		if base == "" {
			continue
		}
		entries, err := os.ReadDir(base)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() && manifest.ValidID(e.Name()) {
				at(e.Name()).Files = true
			}
		}
	}
	// settings and options count for ids known as SDK plugins only (core
	// plugins have settings too)
	for id := range found {
		known = append(known, id)
	}
	for _, id := range known {
		_, s := c.Settings[id]
		_, o := c.Plugins.SDKOptions[id]
		if s || o {
			at(id).Settings = true
		}
	}
	out := []SDKPluginData{}
	for id, d := range found {
		if !d.Database && !d.Files && !d.Settings && d.Events == 0 && !d.Account {
			continue
		}
		if loaded, _ := a.Instance.SDK.Loaded(id); !loaded && !inUse[id] {
			out = append(out, *d)
		}
	}
	slices.SortFunc(out, func(x, y SDKPluginData) int { return strings.Compare(x.PluginID, y.PluginID) })
	return out, nil
}

// DeleteSDKPluginData deletes what the plugin pluginID left behind, after
// a backup. confirm must repeat the plugin id. ownBackup: the
// administrator confirms an own backup; only accepted where pg_dump is
// missing, so the wiki cannot write the backup of the database itself.
func (a *App) DeleteSDKPluginData(ctx context.Context, pluginID, confirm string, ownBackup bool) (*SDKDataDeletion, error) {
	if !manifest.ValidID(pluginID) {
		return nil, apperr.BadRequest("%q is not a plugin id", pluginID)
	}
	if confirm != pluginID {
		return nil, apperr.BadRequest("type the plugin id %s to confirm", pluginID)
	}
	if a.Site != "main" || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.Forbidden("the data of SDK plugins belongs to the main site")
	}
	inUse, err := a.sdkPluginInUse(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if inUse {
		return nil, apperr.Conflict("the plugin %s is installed or runs; remove it first", pluginID)
	}
	// one deletion of a plugin's data at a time across the cluster
	lock, err := a.Instance.Shared.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	key := "sdk-data:" + pluginID
	if _, err := lock.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, key); err != nil {
		return nil, err
	}
	defer func() { _, _ = lock.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, key) }()

	c := a.Config.Get()
	res := &SDKDataDeletion{PluginID: pluginID, Backup: []string{}}
	dir := filepath.Join(c.Storage.Path, "backups", "sdk-plugins", pluginID+"-"+time.Now().UTC().Format("20060102-150405"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// 1. the backup: database and outbox, then the files
	files, err := plugindb.Dump(ctx, a.Instance.Shared, c.Database.URL, pluginID, filepath.Join(dir, "database"))
	switch {
	case errors.Is(err, plugindb.ErrNoDatabase):
	case errors.Is(err, plugindb.ErrNoPgDump):
		if !ownBackup {
			_ = os.Remove(dir) // still empty: nothing was written
			return nil, apperr.Conflict("pg_dump is not installed on this server, so the wiki cannot back up the plugin's database itself; install pg_dump, or back it up yourself and confirm that (own_backup)")
		}
	case err != nil:
		return nil, fmt.Errorf("backup of the database: %w", err)
	default:
		res.Backup = append(res.Backup, files...)
	}
	// the runner's files belong to its user or the plugin's own: the
	// runner reads and deletes them as their owner
	var keeper sdkplugins.FileKeeper
	if d := c.Plugins.Runner.Data; d != "" && exists(filepath.Join(d, pluginID)) {
		if keeper, err = sdkplugins.RunnerFiles(c.Plugins.Runner); err != nil {
			return nil, fmt.Errorf("the plugin runner for its files: %w", err)
		}
	}
	for i, d := range sdkDataDirs(c, pluginID) {
		file := filepath.Join(dir, fmt.Sprintf("files-%d.tar", i+1))
		var written bool
		if keeper != nil && i == 1 {
			written, err = runnerTar(ctx, keeper, pluginID, file)
		} else {
			written, err = tarDir(d, file)
		}
		if err != nil {
			return nil, fmt.Errorf("backup of the files in %s: %w", d, err)
		}
		if written {
			res.Backup = append(res.Backup, file)
		}
	}
	// its file area in the wiki (files@1), with paths and contents
	areaFile := filepath.Join(dir, "file-area.tar")
	written, err := a.Instance.backupSDKFileArea(ctx, pluginID, areaFile)
	if err != nil {
		return nil, fmt.Errorf("backup of the file area: %w", err)
	}
	if written {
		res.Backup = append(res.Backup, areaFile)
	}
	// the settings and what the administrator allowed the plugin (as in
	// the database: secrets included, so readable only by the wiki's user)
	settings, opts := c.Settings[pluginID], c.Plugins.SDKOptions[pluginID]
	if _, has := c.Settings[pluginID]; has || !opts.IsZero() {
		b, err := json.MarshalIndent(map[string]any{"settings": settings, "sdk_options": opts}, "", "  ")
		if err != nil {
			return nil, err
		}
		file := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(file, b, 0o600); err != nil {
			return nil, fmt.Errorf("backup of the settings: %w", err)
		}
		res.Backup = append(res.Backup, file)
	}
	// 2. the files: with the runner they may belong to its user
	for i, d := range sdkDataDirs(c, pluginID) {
		if keeper != nil && i == 1 {
			if err := keeper.EmptyFiles(ctx, pluginID); err != nil {
				return nil, fmt.Errorf("deleting the files in %s (the backup is in %s): %w", d, dir, err)
			}
		}
		if err := os.RemoveAll(d); err != nil {
			return nil, fmt.Errorf("deleting the files in %s (the backup is in %s): %w", d, dir, err)
		}
	}
	// its file area: the contents go with the job sdk.files.gc
	if _, err := a.Instance.Shared.Exec(ctx, `DELETE FROM sdk_plugin_files WHERE plugin_id=$1`, pluginID); err != nil {
		return nil, fmt.Errorf("deleting the file area (the backup is in %s): %w", dir, err)
	}
	// 3. the database and roles, events, outbox records, settings
	if err := plugindb.Drop(ctx, a.Instance.Shared, pluginID); err != nil {
		return nil, fmt.Errorf("deleting the database (the backup is in %s): %w", dir, err)
	}
	if _, err := a.Instance.Shared.Exec(ctx, `DELETE FROM sdk_events WHERE plugin_id=$1;`, pluginID); err != nil {
		return nil, err
	}
	for _, q := range []string{`DELETE FROM sdk_event_resync WHERE plugin_id=$1`, `DELETE FROM sdk_outbox_done WHERE plugin_id=$1`} {
		if _, err := a.Instance.Shared.Exec(ctx, q, pluginID); err != nil {
			return nil, err
		}
	}
	// the plugin's account, in the shared accounts and in those of every
	// site with accounts of its own
	if err := auth.DeletePluginAccount(ctx, a.Instance.Shared, pluginID); err != nil {
		return nil, err
	}
	for _, s := range a.Instance.Sites() {
		if err := auth.DeletePluginAccount(ctx, s.DB, pluginID); err != nil {
			return nil, err
		}
		// the subscriptions that left belong to the plugin's database: a
		// new one starts its numbers again, and an old record would keep
		// a new subscriber from its list mail
		if _, err := s.DB.Exec(ctx, `DELETE FROM mail_unsubscribes WHERE plugin_id=$1`, pluginID); err != nil {
			return nil, err
		}
	}
	err = a.Config.Update(func(c *config.Config) error {
		delete(c.Settings, pluginID)
		delete(c.Plugins.SDKOptions, pluginID)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("deleting the settings (the backup is in %s): %w", dir, err)
	}
	return res, nil
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// runnerTar writes the backup of the runner's files of pluginID into
// file; an incomplete one is removed again.
func runnerTar(ctx context.Context, keeper sdkplugins.FileKeeper, pluginID, file string) (written bool, err error) {
	f, err := os.OpenFile(filepath.Clean(file), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	found, err := keeper.Files(ctx, pluginID, f)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil || !found {
		_ = os.Remove(file)
		return false, err
	}
	return true, nil
}

// tarDir writes the regular files and folders below dir into a tar file
// (readable only by the wiki's user; sdkfiles.Tar). No dir: no file,
// written false.
func tarDir(dir, file string) (written bool, err error) {
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	f, err := os.OpenFile(filepath.Clean(file), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	_, err = sdkfiles.Tar(dir, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(file)
		return false, err
	}
	return true, nil
}
