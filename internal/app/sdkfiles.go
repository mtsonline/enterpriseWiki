package app

// The own file area of an SDK plugin (capability files@1, plan
// plan-sdk-files-technik, decision of the project owner of 27.12.2026):
// one area per plugin for the whole instance, like its database. Every
// file passes the checks of an upload (size, pixels, type from the
// content, the scanners of the main site) before it is stored; the
// limits are expert settings of the main site. The content lies
// content-addressed below the storage of the instance, apart from the
// files of the sites (sdk-files/ab/cd/<sha256>); sdk_plugin_files names
// the paths, sdk_file_blobs the stored contents, which the job
// sdk.files.gc removes once no path points to them for a day.

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/storage"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// sdkFileLinkTTL is how long an address of Files.FileLink works.
const sdkFileLinkTTL = 5 * time.Minute

// sdkFiles answers the Files service of SDK plugins.
type sdkFiles struct{ in *Instance }

// dir is where the contents of the file areas lie.
func (b sdkFiles) dir() string { return filepath.Join(b.in.Config.Get().Storage.Path, "sdk-files") }

// blobPath is where the content hash lies (hash checked by the caller).
func (b sdkFiles) blobPath(hash string) string {
	return filepath.Join(b.dir(), hash[:2], hash[2:4], hash)
}

// scan runs the scanners of the main site (the area belongs to the whole
// instance); without a main site nothing is stored.
func (b sdkFiles) scan(ctx context.Context, path string, f *storage.File) error {
	main := b.in.Site("main")
	if main == nil {
		return apperr.Busy("the main site is not open")
	}
	return main.scanUpload(ctx, path, f)
}

func fileInfo(path, hash, contentType string, size int64, modified time.Time) *pluginv1.FileInfo {
	raw, _ := hex.DecodeString(hash)
	return &pluginv1.FileInfo{Path: path, Size: size, Sha256: raw, ContentType: contentType, ModifiedAt: timestamppb.New(modified)}
}

// Put stages and checks the content (the type the plugin names is not
// trusted: it comes from the content), then records it under the limits of
// the area in one transaction (the plugin's writes wait for each other,
// so writes at the same time cannot pass the limits together).
func (b sdkFiles) Put(ctx context.Context, pluginID, path, _ string, size int64, r io.Reader) (*pluginv1.FileInfo, error) {
	info, err := b.put(ctx, pluginID, path, size, r)
	return info, b.answer(err)
}

// answer turns the wiki's errors into gRPC codes for the plugin: a refused
// file (400) says why, a full area (409) is ResourceExhausted; anything
// unexpected is logged and reaches the plugin without details (paths of
// the server stay inside).
func (b sdkFiles) answer(err error) error {
	if err == nil || errors.Is(err, sdkhost.ErrFileNotFound) {
		return err
	}
	if _, ok := status.FromError(err); ok && status.Code(err) != codes.Unknown {
		return err
	}
	code, _, msg := apperr.Status(err)
	switch code {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return status.Error(codes.InvalidArgument, msg)
	case http.StatusConflict:
		return status.Error(codes.ResourceExhausted, msg)
	case http.StatusForbidden, http.StatusUnauthorized:
		return status.Error(codes.PermissionDenied, msg)
	case http.StatusNotFound:
		return status.Error(codes.NotFound, msg)
	case http.StatusServiceUnavailable:
		return status.Error(codes.Unavailable, msg)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	b.in.Log.Error("file area of an SDK plugin", "err", err)
	return status.Error(codes.Internal, "internal error")
}

func (b sdkFiles) put(ctx context.Context, pluginID, path string, size int64, r io.Reader) (*pluginv1.FileInfo, error) {
	cfg := b.in.Config.Get()
	maxFile := limits.Value(cfg, limits.SDKAreaFileMB) << 20
	if size > maxFile {
		return nil, apperr.BadRequest("the file is larger than %d MB, the limit of a file of an SDK plugin", maxFile>>20)
	}
	// a plugin that announces less than it sends is cut off at the limit
	f, tmp, err := storage.Stage(ctx, b.dir(), io.LimitReader(r, size+1), filepath.Base(path), size, b.scan)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tmp) }()
	if f.Size != size {
		return nil, apperr.BadRequest("the plugin announced %d bytes and sent %d", size, f.Size)
	}
	var modified time.Time
	published := false
	err = db.Tx(ctx, b.in.Shared, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sdk-files:' || $1, 0))`, pluginID); err != nil {
			return err
		}
		var used, count int64
		// the file it replaces does not count
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(size), 0), count(*) FROM sdk_plugin_files WHERE plugin_id = $1 AND path <> $2`, pluginID, path).Scan(&used, &count); err != nil {
			return err
		}
		if quota := limits.Value(cfg, limits.SDKAreaMB) << 20; used+f.Size > quota {
			return apperr.Conflict("the file area of the plugin is full (%d MB)", quota>>20)
		}
		if n := limits.Value(cfg, limits.SDKAreaFiles); count+1 > n {
			return apperr.Conflict("the file area of the plugin holds %d files, its limit", n)
		}
		// the blob's row first: it waits for a removal by sdk.files.gc that
		// runs, and its new time keeps the next one from removing it
		if _, err := tx.Exec(ctx, `INSERT INTO sdk_file_blobs(hash, size) VALUES ($1, $2) ON CONFLICT (hash) DO UPDATE SET created_at = now()`, f.Hash, f.Size); err != nil {
			return err
		}
		dst := b.blobPath(f.Hash)
		if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
				return err
			}
			if err := os.Rename(tmp, dst); err != nil {
				return err
			}
			_ = os.Chmod(dst, 0o400)
		} else if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO sdk_plugin_files(plugin_id, path, hash, size, content_type) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (plugin_id, path) DO UPDATE SET hash = EXCLUDED.hash, size = EXCLUDED.size, content_type = EXCLUDED.content_type, modified_at = now()
			RETURNING modified_at`, pluginID, path, f.Hash, f.Size, f.Mime).Scan(&modified); err != nil {
			return err
		}
		// a published path: its sites get the new content (job
		// sdk.files.publish); meanwhile the media library shows no old one
		tag, err := tx.Exec(ctx, `UPDATE sdk_file_publications SET pending = true, refused = '' WHERE plugin_id = $1 AND path = $2 AND hash IS DISTINCT FROM $3`,
			pluginID, path, f.Hash)
		published = tag.RowsAffected() > 0
		return err
	})
	if err == nil && published {
		if main := b.in.Site("main"); main != nil {
			main.Workers.Trigger(jobSDKFilesPublish)
		}
	}
	if err != nil {
		return nil, err
	}
	return fileInfo(path, f.Hash, f.Mime, f.Size, modified), nil
}

// row reads the file at path.
func (b sdkFiles) row(ctx context.Context, pluginID, path string) (hash, contentType string, size int64, modified time.Time, err error) {
	err = b.in.Shared.QueryRow(ctx, `SELECT hash, content_type, size, modified_at FROM sdk_plugin_files WHERE plugin_id = $1 AND path = $2`, pluginID, path).
		Scan(&hash, &contentType, &size, &modified)
	if errors.Is(err, pgx.ErrNoRows) {
		err = sdkhost.ErrFileNotFound
	}
	return
}

func (b sdkFiles) Stat(ctx context.Context, pluginID, path string) (*pluginv1.FileInfo, error) {
	hash, ct, size, mod, err := b.row(ctx, pluginID, path)
	if err != nil {
		return nil, b.answer(err)
	}
	return fileInfo(path, hash, ct, size, mod), nil
}

func (b sdkFiles) Open(ctx context.Context, pluginID, path string) (*pluginv1.FileInfo, io.ReadSeekCloser, error) {
	hash, ct, size, mod, err := b.row(ctx, pluginID, path)
	if err != nil {
		return nil, nil, b.answer(err)
	}
	f, err := os.Open(b.blobPath(hash)) // #nosec G304 -- the hash comes from the database, checked by its CHECK
	if err != nil {
		return nil, nil, b.answer(fmt.Errorf("content of %s: %w", path, err))
	}
	return fileInfo(path, hash, ct, size, mod), f, nil
}

// Delete removes the path; the content goes with the job sdk.files.gc.
func (b sdkFiles) Delete(ctx context.Context, pluginID, path string) error {
	tag, err := b.in.Shared.Exec(ctx, `DELETE FROM sdk_plugin_files WHERE plugin_id = $1 AND path = $2`, pluginID, path)
	if err == nil && tag.RowsAffected() == 0 {
		err = sdkhost.ErrFileNotFound
	}
	return b.answer(err)
}

// List lists by path, from after on. The prefix is compared as text, not
// as a pattern (no LIKE: "_" and "%" are allowed in paths).
func (b sdkFiles) List(ctx context.Context, pluginID, prefix, after string, limit int) ([]*pluginv1.FileInfo, error) {
	rows, err := b.in.Shared.Query(ctx, `SELECT path, hash, content_type, size, modified_at FROM sdk_plugin_files
		WHERE plugin_id = $1 AND starts_with(path, $2) AND path COLLATE "C" > $3 ORDER BY path COLLATE "C" LIMIT $4`, pluginID, prefix, after, limit)
	if err != nil {
		return nil, b.answer(err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*pluginv1.FileInfo, error) {
		var path, hash, ct string
		var size int64
		var mod time.Time
		if err := r.Scan(&path, &hash, &ct, &size, &mod); err != nil {
			return nil, err
		}
		return fileInfo(path, hash, ct, size, mod), nil
	})
	return list, b.answer(err)
}

// Link records a random token for the person of the call on its site;
// only its SHA-256 is kept.
func (b sdkFiles) Link(ctx context.Context, pluginID, path string, download bool, c *sdkhost.Caller) (string, time.Time, error) {
	url, exp, err := b.link(ctx, pluginID, path, download, c)
	return url, exp, b.answer(err)
}

func (b sdkFiles) link(ctx context.Context, pluginID, path string, download bool, c *sdkhost.Caller) (string, time.Time, error) {
	p, ok := c.Identity.(*identity.Principal)
	if !ok || p == nil || p.ID() == 0 || b.in.Site(c.Site) == nil {
		return "", time.Time{}, apperr.Forbidden("a link to a file needs a signed-in person")
	}
	hash, _, _, _, err := b.row(ctx, pluginID, path)
	if err != nil {
		return "", time.Time{}, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	exp := time.Now().Add(sdkFileLinkTTL)
	if _, err := b.in.Shared.Exec(ctx, `INSERT INTO sdk_file_links(token_hash, plugin_id, path, hash, site, user_id, download, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, hex.EncodeToString(sum[:]), pluginID, path, hash, c.Site, p.ID(), download, exp); err != nil {
		return "", time.Time{}, err
	}
	return "/api/v1/plugins/files/" + pluginID + "/" + token, exp, nil
}

// SDKFileLink is what a link of Files.FileLink serves.
type SDKFileLink struct {
	File     *storage.File
	Download bool
	content  string
}

// OpenSDKFileLink finds the link token of the plugin pluginID for the
// person uid on the site: unknown, expired, of another plugin, person or
// site, or for a content that has changed since, it is not found.
func (in *Instance) OpenSDKFileLink(ctx context.Context, pluginID, token, site string, uid int64) (*SDKFileLink, io.ReadSeekCloser, error) {
	if len(token) != 64 || strings.Trim(token, "0123456789abcdef") != "" || uid == 0 {
		return nil, nil, apperr.NotFound("file")
	}
	sum := sha256.Sum256([]byte(token))
	var l SDKFileLink
	var path, ct string
	var size int64
	var mod time.Time
	err := in.Shared.QueryRow(ctx, `SELECT l.path, f.hash, f.content_type, f.size, f.modified_at, l.download FROM sdk_file_links l
		JOIN sdk_plugin_files f ON f.plugin_id = l.plugin_id AND f.path = l.path AND f.hash = l.hash
		WHERE l.token_hash = $1 AND l.site = $2 AND l.user_id = $3 AND l.plugin_id = $4 AND l.expires_at > now()`, hex.EncodeToString(sum[:]), site, uid, pluginID).
		Scan(&path, &l.content, &ct, &size, &mod, &l.Download)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, apperr.NotFound("file")
	}
	if err != nil {
		return nil, nil, err
	}
	b := sdkFiles{in: in}
	fh, err := os.Open(b.blobPath(l.content)) // #nosec G304 -- the hash comes from the database
	if err != nil {
		return nil, nil, err
	}
	l.File = &storage.File{Hash: l.content, Size: size, Mime: ct, Name: storage.CleanName(filepath.Base(path)), CreatedAt: mod}
	return &l, fh, nil
}

// SDKFileArea is the use of the file area of a plugin.
type SDKFileArea struct {
	PluginID string `json:"plugin_id"`
	Files    int64  `json:"files"`
	Bytes    int64  `json:"bytes"`
	// LimitBytes and LimitFiles are the expert settings.
	LimitBytes int64              `json:"limit_bytes"`
	LimitFiles int64              `json:"limit_files"`
	List       []SDKFileAreaEntry `json:"list"`
}

// SDKFileAreaEntry is one file of the area as the administration sees it.
type SDKFileAreaEntry struct {
	Path        string    `json:"path"`
	Size        int64     `json:"size"`
	ContentType string    `json:"content_type"`
	ModifiedAt  time.Time `json:"modified_at"`
}

// SDKFileArea returns the use of the area of pluginID and its first
// files by path (at most limit), for the administration.
func (in *Instance) SDKFileArea(ctx context.Context, pluginID string, limit int) (*SDKFileArea, error) {
	cfg := in.Config.Get()
	a := &SDKFileArea{PluginID: pluginID, LimitBytes: limits.Value(cfg, limits.SDKAreaMB) << 20, LimitFiles: limits.Value(cfg, limits.SDKAreaFiles), List: []SDKFileAreaEntry{}}
	if err := in.Shared.QueryRow(ctx, `SELECT count(*), coalesce(sum(size), 0) FROM sdk_plugin_files WHERE plugin_id = $1`, pluginID).Scan(&a.Files, &a.Bytes); err != nil {
		return nil, err
	}
	rows, err := in.Shared.Query(ctx, `SELECT path, size, content_type, modified_at FROM sdk_plugin_files WHERE plugin_id = $1 ORDER BY path COLLATE "C" LIMIT $2`, pluginID, limit)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[SDKFileAreaEntry])
	if err != nil {
		return nil, err
	}
	a.List = append(a.List, list...)
	return a, nil
}

// GCSDKFiles removes contents no path has pointed to for a day (at most
// 1000 a run) and links that have expired. One statement deletes the rows
// and names the contents; their files go in the same transaction. A Put
// of the same content locks the blob's row first and renews its time, and
// the time is checked again on the locked row: a Put before this run
// keeps the content, a Put after it waits and writes file and row anew. A
// file removed before a failure leaves only a row without a path, which a
// later Put fills again.
func (in *Instance) GCSDKFiles(ctx context.Context) (int, error) {
	if _, err := in.Shared.Exec(ctx, `DELETE FROM sdk_file_links WHERE expires_at < now() - interval '1 hour'`); err != nil {
		return 0, err
	}
	b := sdkFiles{in: in}
	n := 0
	err := db.Tx(ctx, in.Shared, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM sdk_file_blobs bl WHERE bl.hash IN (SELECT hash FROM sdk_file_blobs
				WHERE created_at < now() - interval '1 day' ORDER BY created_at LIMIT 1000 FOR UPDATE SKIP LOCKED)
			AND bl.created_at < now() - interval '1 day' AND NOT EXISTS (SELECT 1 FROM sdk_plugin_files f WHERE f.hash = bl.hash)
			RETURNING bl.hash`)
		if err != nil {
			return err
		}
		hashes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, h := range hashes {
			if err := os.Remove(b.blobPath(h)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		n = len(hashes)
		return nil
	})
	return n, err
}

// backupSDKFileArea writes the file area of pluginID into a tar file
// (readable only by the wiki's user): each path with its content. No
// file: nothing is written.
func (in *Instance) backupSDKFileArea(ctx context.Context, pluginID, file string) (written bool, err error) {
	rows, err := in.Shared.Query(ctx, `SELECT path, hash, size, modified_at FROM sdk_plugin_files WHERE plugin_id = $1 ORDER BY path COLLATE "C"`, pluginID)
	if err != nil {
		return false, err
	}
	type entry struct {
		path, hash string
		size       int64
		mod        time.Time
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (entry, error) {
		var e entry
		return e, r.Scan(&e.path, &e.hash, &e.size, &e.mod)
	})
	if err != nil || len(list) == 0 {
		return false, err
	}
	out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- a new file in the backup folder of the wiki
	if err != nil {
		return false, err
	}
	b := sdkFiles{in: in}
	tw := tar.NewWriter(out)
	for _, e := range list {
		if err := copyIntoTar(tw, b.blobPath(e.hash), e.path, e.size, e.mod); err != nil {
			_ = out.Close()
			return false, fmt.Errorf("%s: %w", e.path, err)
		}
	}
	if err := tw.Close(); err != nil {
		_ = out.Close()
		return false, err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return false, err
	}
	return true, out.Close()
}

// copyIntoTar adds the content at src under name; it must have size bytes.
func copyIntoTar(tw *tar.Writer, src, name string, size int64, mod time.Time) error {
	f, err := os.Open(src) // #nosec G304 -- a content of the file area, its hash from the database
	if err != nil {
		return err
	}
	defer f.Close()
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: mod, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err = io.CopyN(tw, f, size)
	return err
}
