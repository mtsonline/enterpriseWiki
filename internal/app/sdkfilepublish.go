package app

// Files of SDK plugins in the media library of a site (Files.PublishFile,
// manifest media_source; plan-sdk-files-medienquelle-technik.md, decision
// of the project owner of 29.12.2026):
//
//   - The plugin publishes a file of its area to a site. The wiki copies the
//     content into the files of that site, checked there as an upload (the
//     scanners of that site), and lists it in the media library of the
//     site as the place "sdk:<id>" of the plugin (file_refs). Preview,
//     search, download and the cleaning of files then work as for every
//     file of the site, and a site sees only what was published to it.
//   - A new content of the path marks its publications in the same
//     transaction (sdk_file_publications.pending); the job
//     sdk.files.publish copies it. Deleting the path deletes its
//     publications with it.
//   - The list shows a place only while its content is the current one of
//     the path, and only to people the plugin names (FileSources.Visible
//     with their call token, within core.plugins.sdk_source_seconds). A
//     plugin that does not answer shows nothing: rather too little than
//     too much.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/library"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

const (
	// jobSDKFilesPublish copies published files to their sites.
	jobSDKFilesPublish = "sdk.files.publish"
	// publishRefPrefix starts the place of a published file in file_refs.
	publishRefPrefix = "sdk:"
	// maxVisiblePaths is the most paths asked of a plugin at once.
	maxVisiblePaths = 1000
	// publishBatch is how many publications the job copies in one run.
	publishBatch = 100
)

// publishRef is the place of the publication id in file_refs.
func publishRef(id int64) string { return publishRefPrefix + strconv.FormatInt(id, 10) }

// Publish implements sdkhost.FilesBackend: the file at path is copied to
// the site now and listed there.
func (b sdkFiles) Publish(ctx context.Context, pluginID, filePath, site string) error {
	if !b.publishes(pluginID) {
		return status.Error(codes.FailedPrecondition, "the manifest names no media_source: the plugin publishes no files")
	}
	if b.in.Site(site) == nil {
		return status.Error(codes.NotFound, "no such site")
	}
	var id int64
	var first bool
	err := db.Tx(ctx, b.in.Shared, func(tx pgx.Tx) error {
		// the path must exist (the foreign key says the same, as an error)
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM sdk_plugin_files WHERE plugin_id = $1 AND path = $2`, pluginID, filePath).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return sdkhost.ErrFileNotFound
		}
		return tx.QueryRow(ctx, `INSERT INTO sdk_file_publications(plugin_id, path, site) VALUES ($1, $2, $3)
			ON CONFLICT (plugin_id, path, site) DO UPDATE SET pending = true, refused = ''
			RETURNING id, hash IS NULL`, pluginID, filePath, site).Scan(&id, &first)
	})
	if err != nil {
		return b.answer(err)
	}
	if err := b.in.copyPublication(ctx, id); err != nil {
		if first {
			// a first publication the site refused leaves nothing behind
			_, _ = b.in.Shared.Exec(ctx, `DELETE FROM sdk_file_publications WHERE id = $1 AND hash IS NULL`, id)
		}
		return b.answer(err)
	}
	return nil
}

// Unpublish implements sdkhost.FilesBackend: the place goes from the media
// library of the site in the same transaction as the publication.
func (b sdkFiles) Unpublish(ctx context.Context, pluginID, filePath, site string) (bool, error) {
	a := b.in.Site(site)
	if a == nil {
		return false, status.Error(codes.NotFound, "no such site")
	}
	done := false
	// the site's pool reaches the shared tables as well (search_path)
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		var id int64
		err := tx.QueryRow(ctx, `DELETE FROM sdk_file_publications WHERE plugin_id = $1 AND path = $2 AND site = $3 RETURNING id`,
			pluginID, filePath, site).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		done = true
		_, err = tx.Exec(ctx, `DELETE FROM file_refs WHERE plugin = $1 AND plugin_ref = $2`, pluginID, publishRef(id))
		return err
	})
	return done, b.answer(err)
}

// publishes says whether the plugin declares media_source.
func (b sdkFiles) publishes(pluginID string) bool {
	for _, s := range b.in.SDK.MediaSources() {
		if s.Plugin == pluginID {
			return true
		}
	}
	return false
}

// copyPublication brings the current content of the path of publication
// id to its site: stored among the files of the site with the checks of an
// upload there, then the place in file_refs points to it. A content the
// site refuses is noted (refused) and not tried again until the path
// changes; a path that changed meanwhile stays pending for the next run.
func (in *Instance) copyPublication(ctx context.Context, id int64) error {
	var pluginID, filePath, site, current string
	var have *string
	err := in.Shared.QueryRow(ctx, `SELECT p.plugin_id, p.path, p.site, p.hash, f.hash FROM sdk_file_publications p
		JOIN sdk_plugin_files f ON f.plugin_id = p.plugin_id AND f.path = p.path WHERE p.id = $1`, id).
		Scan(&pluginID, &filePath, &site, &have, &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // taken back or deleted meanwhile
	}
	if err != nil {
		return err
	}
	a := in.Site(site)
	if a == nil {
		return nil // the site is not open here; the next run tries again
	}
	if have == nil || *have != current {
		blob, err := os.Open(sdkFiles{in}.blobPath(current)) // #nosec G304 -- the hash comes from the database, checked by its CHECK
		if err != nil {
			return fmt.Errorf("content of %s: %w", filePath, err)
		}
		// no person: the copy counts for nobody's quota; the checks of an
		// upload of this site apply
		f, err := a.Files.Put(identity.WithSite(identity.With(ctx, nil), site), blob, path.Base(filePath))
		_ = blob.Close()
		if err != nil {
			code, _, msg := apperr.Status(err)
			if code >= 400 && code < 500 {
				_, uerr := in.Shared.Exec(ctx, `UPDATE sdk_file_publications SET pending = false, refused = $2 WHERE id = $1`, id, truncate(msg, 1000))
				return errors.Join(err, uerr)
			}
			return err
		}
		if f.Hash != current {
			return fmt.Errorf("the copy of %s has another content", filePath)
		}
	}
	return db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		// the path may have changed while the content was copied: only the
		// content that is still the current one is listed
		var now string
		err := tx.QueryRow(ctx, `SELECT f.hash FROM sdk_file_publications p JOIN sdk_plugin_files f ON f.plugin_id = p.plugin_id AND f.path = p.path
			WHERE p.id = $1 FOR UPDATE OF p`, id).Scan(&now)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || now != current {
			return err
		}
		ref := publishRef(id)
		if _, err := tx.Exec(ctx, `DELETE FROM file_refs WHERE plugin = $1 AND plugin_ref = $2 AND hash <> $3`, pluginID, ref, current); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO file_refs(hash, plugin, plugin_ref) VALUES ($1, $2, $3)
			ON CONFLICT (plugin, plugin_ref, hash) WHERE plugin IS NOT NULL DO NOTHING`, current, pluginID, ref); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE sdk_file_publications SET hash = $2, pending = false, refused = '' WHERE id = $1`, id, current)
		return err
	})
}

// truncate cuts s to at most n bytes at a rune boundary.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// PublishSDKFiles copies the pending publications to their sites (job
// sdk.files.publish) and removes places of publications that are gone.
func (in *Instance) PublishSDKFiles(ctx context.Context) (int, error) {
	rows, err := in.Shared.Query(ctx, `SELECT id FROM sdk_file_publications WHERE pending ORDER BY id LIMIT $1`, publishBatch)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, id := range ids {
		if err := in.copyPublication(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("publication %d: %w", id, err))
			continue
		}
		n++
	}
	for _, a := range in.Sites() {
		if err := a.dropGonePublications(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return n, errors.Join(errs...)
}

// dropGonePublications removes the places of publications of this site
// that no longer exist (their path was deleted, or the plugin's data).
func (a *App) dropGonePublications(ctx context.Context) error {
	_, err := a.DB.Exec(ctx, `DELETE FROM file_refs r WHERE r.plugin IS NOT NULL AND starts_with(r.plugin_ref, $1)
		AND NOT EXISTS (SELECT 1 FROM sdk_file_publications p WHERE p.site = $2 AND p.plugin_id = r.plugin AND $1 || p.id = r.plugin_ref)`,
		publishRefPrefix, a.Site)
	return err
}

// sdkMediaSources are the sources of the media library of the plugins
// that publish files (library.Service.SetDynamicSources).
func (a *App) sdkMediaSources() []library.Source {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	list := a.Instance.SDK.MediaSources()
	out := make([]library.Source, 0, len(list))
	for _, s := range list {
		plugin := s.Plugin
		out = append(out, library.Source{ID: plugin, Names: s.Label, Visible: func(ctx context.Context, refs []library.Ref) (map[library.Ref]library.Place, error) {
			return a.visiblePublished(ctx, plugin, refs), nil
		}})
	}
	return out
}

// visiblePublished returns the places of published files of the plugin the
// caller may see: only places whose content is the current one of the
// path, and only those the plugin names for the caller. Anything that
// goes wrong shows nothing (and is logged).
func (a *App) visiblePublished(ctx context.Context, plugin string, refs []library.Ref) map[library.Ref]library.Place {
	out := map[library.Ref]library.Place{}
	p := identity.From(ctx)
	if p.ID() <= 0 || len(refs) == 0 {
		return out
	}
	ids := make([]int64, 0, len(refs))
	for _, r := range refs {
		if s, ok := strings.CutPrefix(r.Ref, publishRefPrefix); ok {
			if id, err := strconv.ParseInt(s, 10, 64); err == nil && id > 0 {
				ids = append(ids, id)
			}
		}
	}
	rows, err := a.DB.Query(ctx, `SELECT p.id, p.path, f.hash FROM sdk_file_publications p
		JOIN sdk_plugin_files f ON f.plugin_id = p.plugin_id AND f.path = p.path
		WHERE p.id = ANY($1) AND p.site = $2 AND p.plugin_id = $3 AND p.hash = f.hash`, ids, a.Site, plugin)
	if err != nil {
		a.Log.Error("published files of an SDK plugin", "plugin", plugin, "err", err)
		return out
	}
	type pub struct{ path, hash string }
	pubs := map[string]pub{}
	byPath := map[string][]string{}
	for rows.Next() {
		var id int64
		var x pub
		if err := rows.Scan(&id, &x.path, &x.hash); err != nil {
			rows.Close()
			a.Log.Error("published files of an SDK plugin", "plugin", plugin, "err", err)
			return out
		}
		ref := publishRef(id)
		pubs[ref] = x
		byPath[x.path] = append(byPath[x.path], ref)
	}
	rows.Close()
	if len(byPath) == 0 {
		return out
	}
	paths := make([]string, 0, len(byPath))
	for path := range byPath {
		paths = append(paths, path)
	}
	lang := p.Language
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: lang, Identity: p}
	timeout := time.Duration(limits.Value(a.Config.Get(), limits.SDKSourceSeconds)) * time.Second
	for start := 0; start < len(paths); start += maxVisiblePaths {
		chunk := paths[start:min(start+maxVisiblePaths, len(paths))]
		tctx, cancel := context.WithTimeout(ctx, timeout)
		res, err := a.Instance.SDK.VisibleFiles(tctx, plugin, chunk, call)
		cancel()
		if err != nil {
			a.Log.Warn("an SDK plugin did not say which published files may be seen", "plugin", plugin, "err", err)
			return out
		}
		asked := map[string]bool{}
		for _, c := range chunk {
			asked[c] = true
		}
		for _, pl := range res.GetPlaces() {
			if !asked[pl.GetPath()] {
				continue // a path that was not asked
			}
			for _, ref := range byPath[pl.GetPath()] {
				x := pubs[ref]
				out[library.Ref{Ref: ref, Hash: x.hash}] = library.Place{
					Title: truncate(strings.TrimSpace(pl.GetTitle()), 500),
					URL:   localURL(pl.GetUrl()),
					File:  "/api/v1/published-files/" + strings.TrimPrefix(ref, publishRefPrefix),
				}
			}
		}
	}
	// only refs the list asked for, with the content it knows
	for _, r := range refs {
		if _, ok := out[r]; !ok {
			continue
		}
		if pubs[r.Ref].hash != r.Hash {
			delete(out, r)
		}
	}
	return out
}

// localURL keeps an address of the plugin only when it is a path of the
// wiki ("/…", not "//…" and no scheme), else none.
func localURL(u string) string {
	if !strings.HasPrefix(u, "/") || strings.HasPrefix(u, "//") || strings.HasPrefix(u, "/\\") || strings.ContainsAny(u, "\r\n") || len(u) > 2000 {
		return ""
	}
	return u
}

// PublishedFile returns the stored file of a publication of this site, for
// the caller, when the plugin names it for the caller.
func (a *App) PublishedFile(ctx context.Context, id int64) (hash string, err error) {
	if identity.From(ctx).ID() <= 0 {
		return "", apperr.NotFound("file")
	}
	var plugin string
	err = a.DB.QueryRow(ctx, `SELECT p.plugin_id, p.hash FROM sdk_file_publications p
		JOIN sdk_plugin_files f ON f.plugin_id = p.plugin_id AND f.path = p.path
		WHERE p.id = $1 AND p.site = $2 AND p.hash = f.hash`, id, a.Site).Scan(&plugin, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", apperr.NotFound("file")
	}
	if err != nil {
		return "", err
	}
	ref := library.Ref{Ref: publishRef(id), Hash: hash}
	if _, ok := a.visiblePublished(ctx, plugin, []library.Ref{ref})[ref]; !ok {
		return "", apperr.NotFound("file")
	}
	return hash, nil
}
