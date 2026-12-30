// Package storage stores uploaded files content-addressed on the file system:
// the SHA-256 of the content is the file name (data/files/ab/cd/<hash>).
// Identical files are stored once; files are immutable, so versions of
// attachments simply reference different hashes.
package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // dimensions of uploads
	_ "image/jpeg" // dimensions of uploads
	_ "image/png"  // dimensions of uploads
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "golang.org/x/image/webp" // dimensions of uploads (images of templates)

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// File is the metadata of a stored file.
type File struct {
	Hash      string    `json:"hash"`
	Size      int64     `json:"size"`
	Mime      string    `json:"mime"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Store is the file store.
type Store struct {
	pool *pgxpool.Pool
	cfg  *config.Store
	// scan checks a file before it is stored (scanners of SDK plugins);
	// nil: none
	scan atomic.Pointer[ScanFunc]
	// stored runs in the transaction that stores a file (SetOnStored).
	stored atomic.Pointer[StoredFunc]
	// textOf finds text of formats the wiki cannot read itself (SetTextOf).
	textOf atomic.Pointer[TextOfFunc]
}

// ScanFunc checks the content of a file (at path, not yet stored) before
// the store keeps it; an error refuses the file and nothing is stored.
type ScanFunc func(ctx context.Context, path string, f *File) error

// SetScanner sets the check every file passes before it is stored.
func (s *Store) SetScanner(f ScanFunc) { s.scan.Store(&f) }

// StoredFunc runs in the transaction that stores a file (also when the
// same content is stored again), so work that follows from the file is
// kept with it or not at all.
type StoredFunc func(ctx context.Context, tx pgx.Tx, f *File) error

// SetOnStored sets the function that runs when a file is stored.
func (s *Store) SetOnStored(f StoredFunc) { s.stored.Store(&f) }

// New creates the store.
func New(pool *pgxpool.Pool, cfg *config.Store) *Store { return &Store{pool: pool, cfg: cfg} }

var hashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidHash reports whether h looks like a SHA-256 hex digest.
func ValidHash(h string) bool { return hashRe.MatchString(h) }

func (s *Store) root() string {
	p := s.cfg.Get().Storage.Path
	if p == "" {
		p = "./data"
	}
	return filepath.Join(p, "files")
}

// Path returns the file system path of a hash.
func (s *Store) Path(hash string) string {
	return filepath.Join(s.root(), hash[:2], hash[2:4], hash)
}

// MaxBytes returns the configured upload limit.
func (s *Store) MaxBytes() int64 {
	mb := s.cfg.Get().Storage.MaxUploadMB
	if mb <= 0 {
		mb = 100
	}
	return int64(mb) << 20
}

// CleanName makes an uploaded file name safe for display and downloads.
func CleanName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		name = "file"
	}
	if len(name) > 200 {
		ext := filepath.Ext(name)
		name = name[:200-len(ext)] + ext
	}
	return name
}

// DetectMime determines the content type from the content (not from the
// client) and refines generic results with the file extension.
func DetectMime(head []byte, name string) string {
	m := http.DetectContentType(head)
	if strings.HasPrefix(m, "text/plain") || m == "application/octet-stream" || m == "application/zip" {
		if ext := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); ext != "" {
			// never trust the extension for active content
			if !strings.Contains(ext, "html") && !strings.Contains(ext, "javascript") && !strings.Contains(ext, "svg") {
				m = ext
			}
		}
	}
	if i := strings.Index(m, ";"); i > 0 && !strings.HasPrefix(m, "text/") {
		m = m[:i]
	}
	return m
}

// Put stores the content of r (at most MaxBytes) and records it.
func (s *Store) Put(ctx context.Context, r io.Reader, name string) (*File, error) {
	return s.PutLimited(ctx, r, name, s.MaxBytes())
}

// PutLimited is Put with a limit of its own, for files the wiki fetches
// itself and checks (a database of IP ranges is larger than the upload
// limit); uploads always go through Put.
func (s *Store) PutLimited(ctx context.Context, r io.Reader, name string, limit int64) (*File, error) {
	f, tmp, err := s.stage(ctx, r, name, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tmp) }()
	var uid *int64
	if owner, ok := ctx.Value(ownerKey{}).(int64); ok {
		// the full import: the file counts for the person it belongs to in
		// the source (0: nobody), not for who imports
		if owner > 0 {
			uid = &owner
		}
	} else if id := identity.From(ctx).ID(); id != 0 {
		uid = &id
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if uid != nil {
			if err := s.checkQuota(ctx, tx, *uid, f); err != nil {
				return err
			}
		}
		dst := s.Path(f.Hash)
		if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
				return err
			}
			if err := os.Rename(tmp, dst); err != nil {
				return err
			}
			_ = os.Chmod(dst, 0o400)
		}
		if err := tx.QueryRow(ctx, `INSERT INTO files(hash, size, mime, name, created_by) VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (hash) DO UPDATE SET hash=EXCLUDED.hash RETURNING created_at, name`, f.Hash, f.Size, f.Mime, f.Name, uid).Scan(&f.CreatedAt, new(string)); err != nil {
			return err
		}
		// what follows from the file (a preview to make) is stored with it
		if after := s.stored.Load(); after != nil && *after != nil {
			return (*after)(ctx, tx, f)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Check runs the checks of an upload on the content of r (size, pixels,
// type, scanners) and stores nothing: the dry run of an import checks its
// files as uploads before anything is written.
func (s *Store) Check(ctx context.Context, r io.Reader, name string) (*File, error) {
	f, tmp, err := s.stage(ctx, r, name, s.MaxBytes())
	if err != nil {
		return nil, err
	}
	_ = os.Remove(tmp)
	return f, nil
}

// stage writes the content of r (at most limit bytes) to a temporary file
// of the store and checks it as every upload is checked; the caller
// removes the file at the returned path.
func (s *Store) stage(ctx context.Context, r io.Reader, name string, limit int64) (*File, string, error) {
	var scan ScanFunc
	if f := s.scan.Load(); f != nil {
		scan = *f
	}
	return Stage(ctx, s.root(), r, name, limit, scan)
}

// Stage writes the content of r (at most limit bytes) to a temporary file
// in dir and checks it as every upload is checked: size, pixels of
// images, the type from the content, then scan (nil: no scanner). The
// caller moves or removes the file at the returned path. Other stores of
// files (the file areas of SDK plugins) use it, so that no file reaches
// the wiki without these checks.
func Stage(ctx context.Context, dir string, r io.Reader, name string, limit int64, scan ScanFunc) (*File, string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, "", err
	}
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return nil, "", err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	head := make([]byte, 0, headSize) // type detection and image dimensions
	buf := make([]byte, 64<<10)
	var size int64
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			size += int64(n)
			if size > limit {
				_ = tmp.Close()
				return nil, "", apperr.BadRequest("file too large (max %d MB)", limit>>20)
			}
			if len(head) < headSize {
				head = append(head, buf[:min(n, headSize-len(head))]...)
			}
			h.Write(buf[:n])
			if _, err := tmp.Write(buf[:n]); err != nil {
				_ = tmp.Close()
				return nil, "", err
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = tmp.Close()
			return nil, "", rerr
		}
	}
	if err := CheckPixels(head); err != nil {
		_ = tmp.Close()
		return nil, "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, "", err
	}
	if err := tmp.Close(); err != nil {
		return nil, "", err
	}
	if size == 0 {
		return nil, "", apperr.BadRequest("the file is empty")
	}
	f := &File{Hash: hex.EncodeToString(h.Sum(nil)), Size: size, Name: CleanName(name)}
	f.Mime = DetectMime(head, f.Name)
	// scanners (viruses, rules of the organisation) see every file before
	// it is stored; a refusal stores nothing
	if scan != nil {
		if err := scan(ctx, tmp.Name(), f); err != nil {
			return nil, "", err
		}
	}
	keep = true
	return f, tmp.Name(), nil
}

// checkQuota refuses a new file that would take the account uid beyond
// its upload quota. A file stored already costs nothing. The account's
// uploads wait for each other (an advisory lock until the end of tx), so
// uploads at the same time cannot pass the quota together.
func (s *Store) checkQuota(ctx context.Context, tx pgx.Tx, uid int64, f *File) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('upload-quota:' || $1::bigint, 0))`, uid); err != nil {
		return err
	}
	var stored bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM files WHERE hash = $1)`, f.Hash).Scan(&stored); err != nil || stored {
		return err
	}
	q, err := s.QuotaOf(ctx, tx, uid)
	if err != nil {
		return err
	}
	if q.LimitBytes > 0 && q.UsedBytes+f.Size > q.LimitBytes {
		return apperr.TooLarge("the upload quota of your account is used up (%d of %d MB); delete files you no longer need or ask an administrator",
			(q.UsedBytes+(1<<20)-1)>>20, q.LimitBytes>>20)
	}
	return nil
}

// Get returns the metadata of a file.
func (s *Store) Get(ctx context.Context, hash string) (*File, error) {
	if !ValidHash(hash) {
		return nil, apperr.NotFound("file")
	}
	f := &File{Hash: hash}
	err := s.pool.QueryRow(ctx, `SELECT size, mime, name, created_at FROM files WHERE hash=$1`, hash).Scan(&f.Size, &f.Mime, &f.Name, &f.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("file")
	}
	return f, err
}

// Open opens the content of a file.
func (s *Store) Open(hash string) (*os.File, error) {
	if !ValidHash(hash) {
		return nil, apperr.NotFound("file")
	}
	return os.Open(s.Path(hash))
}

// ImageInfo reads the format of an uploaded image and its size in pixels
// from the header of the file (at most 1 MiB is read). A file that is no
// image this package can read (an SVG, a document …) has the format "" and
// no error; only a file that does not exist is an error. The images of
// templates use it: only PNG, WebP and JPEG are allowed there.
func (s *Store) ImageInfo(ctx context.Context, hash string) (format string, width, height int, err error) {
	if _, err := s.Get(ctx, hash); err != nil {
		return "", 0, 0, err
	}
	f, err := s.Open(hash)
	if err != nil {
		return "", 0, 0, err
	}
	defer func() { _ = f.Close() }()
	cfg, format, err := image.DecodeConfig(io.LimitReader(f, 1<<20))
	if err != nil {
		return "", 0, 0, nil
	}
	return format, cfg.Width, cfg.Height, nil
}

// Inline reports whether a type may be shown inline in the browser. Active
// content (HTML, SVG, scripts) is always downloaded.
func Inline(mimeType string) bool {
	switch {
	case mimeType == "application/pdf":
		return true
	case strings.HasPrefix(mimeType, "image/") && !strings.Contains(mimeType, "svg"):
		return true
	case strings.HasPrefix(mimeType, "video/"), strings.HasPrefix(mimeType, "audio/"):
		return true
	}
	return false
}

// Serve writes a file with safe headers. inline is honoured only for types
// that are safe to display.
func (s *Store) Serve(w http.ResponseWriter, r *http.Request, f *File, downloadName string, inline bool) {
	fh, err := s.Open(f.Hash)
	if err != nil {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}
	defer func() { _ = fh.Close() }()
	ServeContent(w, r, fh, f, downloadName, inline, "private, max-age=31536000, immutable")
}

// ServeContent writes the content of a file with the safe headers of Serve
// (inline only for types safe to display, nosniff, a strict policy) and
// the given Cache-Control.
func ServeContent(w http.ResponseWriter, r *http.Request, content io.ReadSeeker, f *File, downloadName string, inline bool, cache string) {
	if downloadName == "" {
		downloadName = f.Name
	}
	disp := "attachment"
	if inline && Inline(f.Mime) {
		disp = "inline"
	}
	h := w.Header()
	h.Set("Content-Type", f.Mime)
	h.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": downloadName}))
	h.Set("X-Content-Type-Options", "nosniff")
	if disp == "inline" && f.Mime == "application/pdf" {
		// The browser's PDF viewer is embedded as a plugin object; a
		// default-src 'none' policy would block it.
		h.Set("Content-Security-Policy", "object-src 'self'; frame-ancestors 'self'")
	} else {
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'; sandbox")
	}
	h.Set("Cache-Control", cache)
	h.Set("ETag", `"`+f.Hash+`"`)
	http.ServeContent(w, r, "", f.CreatedAt, content)
}

// coreRefs are the columns of the core that may contain file hashes: the
// versions of elements, their drafts and the element templates. A file a
// draft or a template refers to is kept although no version shows it yet
// (an attachment saved as a draft must not be lost).
var coreRefs = [][2]string{{"element_revisions", "body"}, {"element_drafts", "body"}, {"element_templates", "body"}}

// unreferenced is the condition that nothing refers to the file f: the
// columns of the core and those declared with AddReference.
func unreferenced() string {
	refMu.Lock()
	defer refMu.Unlock()
	var q strings.Builder
	for _, r := range append(slices.Clone(coreRefs), extraRefs...) {
		fmt.Fprintf(&q, ` AND NOT EXISTS (SELECT 1 FROM %s x WHERE strpos(x.%s::text, f.hash) > 0)`, r[0], r[1])
	}
	return q.String()
}

// GC deletes files that are older than a day and that nothing refers to
// any more: no version, draft or template of an element (attachments or
// images in rich text) and no column declared with AddReference.
func (s *Store) GC(ctx context.Context) (int, error) {
	q := `SELECT hash FROM files f WHERE created_at < now() - interval '1 day'` + unreferenced()
	rows, err := s.pool.Query(ctx, q)
	if err != nil {
		return 0, err
	}
	hashes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	keep := s.configHashes()
	n := 0
	for _, h := range hashes {
		if keep[h] {
			continue // e.g. logo or hero image of a template (plugin settings)
		}
		if _, err := s.pool.Exec(ctx, `DELETE FROM files WHERE hash=$1`, h); err != nil {
			return n, err
		}
		if err := os.Remove(s.Path(h)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return n, fmt.Errorf("remove %s: %w", h, err)
		}
		n++
	}
	return n, nil
}

// configHashes returns file hashes used in plugin settings (config.yaml).
func (s *Store) configHashes() map[string]bool {
	out := map[string]bool{}
	if s.cfg == nil {
		return out
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			if hashRe.MatchString(x) {
				out[x] = true
			}
		case map[string]any:
			for _, y := range x {
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	c := s.cfg.Get()
	// plugin settings and the settings of templates (logos …) keep their files
	for _, all := range []map[string]map[string]any{c.Settings, c.TemplateSettings} {
		for _, m := range all {
			for _, v := range m {
				walk(v)
			}
		}
	}
	return out
}

var (
	refMu     sync.Mutex
	extraRefs [][2]string
	identRe   = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
)

// AddReference declares that column of table (text or jsonb) may contain
// file hashes, so the garbage collector keeps those files (used by plugins
// that store uploads outside of element bodies).
func (s *Store) AddReference(table, column string) {
	if !identRe.MatchString(table) || !identRe.MatchString(column) {
		panic("storage.AddReference: invalid identifier")
	}
	refMu.Lock()
	defer refMu.Unlock()
	for _, r := range extraRefs {
		if r == [2]string{table, column} {
			return
		}
	}
	extraRefs = append(extraRefs, [2]string{table, column})
}

// CacheGet returns a derived file (e.g. an image with a watermark) from the
// cache; key is any string (hashed). ok is false if it is missing.
func (s *Store) CacheGet(key string) ([]byte, bool) {
	b, err := os.ReadFile(s.cachePath(key)) // #nosec G304 -- path from a SHA-256 of the key
	return b, err == nil
}

// CachePut stores a derived file; failures only cost a recomputation.
func (s *Store) CachePut(key string, data []byte) {
	p := s.cachePath(key)
	if os.MkdirAll(filepath.Dir(p), 0o750) != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

func (s *Store) cachePath(key string) string {
	sum := sha256.Sum256([]byte(key))
	h := hex.EncodeToString(sum[:])
	return filepath.Join(s.root(), ".cache", h[:2], h)
}

// PruneCache removes derived files older than maxAge. Works inside an
// os.Root, so symbolic links cannot lead outside the cache directory.
func (s *Store) PruneCache(maxAge time.Duration) int {
	root, err := os.OpenRoot(filepath.Join(s.root(), ".cache"))
	if err != nil {
		return 0
	}
	defer func() { _ = root.Close() }()
	n := 0
	_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // best effort
		}
		if info, err := d.Info(); err == nil && time.Since(info.ModTime()) > maxAge {
			if root.Remove(p) == nil {
				n++
			}
		}
		return nil
	})
	return n
}

// IsConfigAsset reports whether hash is used in the settings (logos,
// background images of plugins and themes): such files are public.
func (s *Store) IsConfigAsset(hash string) bool { return s.configHashes()[hash] }

// ServeBytes sends derived content (e.g. an image with a watermark) with
// the same safety headers as Serve; cacheable=false forbids any caching.
func ServeBytes(w http.ResponseWriter, r *http.Request, data []byte, mimeType, name string, inline, cacheable bool) {
	disp := "attachment"
	if inline && Inline(mimeType) {
		disp = "inline"
	}
	h := w.Header()
	h.Set("Content-Type", mimeType)
	h.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": name}))
	h.Set("X-Content-Type-Options", "nosniff")
	if disp == "inline" && mimeType == "application/pdf" {
		h.Set("Content-Security-Policy", "object-src 'self'; frame-ancestors 'self'")
	} else {
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'; sandbox")
	}
	if cacheable {
		h.Set("Cache-Control", "private, max-age=300")
	} else {
		h.Set("Cache-Control", "private, no-store")
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// RemoveUnreferenced deletes the given files at once (no grace period) if
// nothing references them any more (demo content). It returns the number
// of removed files.
func (s *Store) RemoveUnreferenced(ctx context.Context, hashes []string) (int, error) {
	if len(hashes) == 0 {
		return 0, nil
	}
	q := `SELECT hash FROM files f WHERE hash = ANY($1)` + unreferenced()
	rows, err := s.pool.Query(ctx, q, hashes)
	if err != nil {
		return 0, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	keep := s.configHashes()
	n := 0
	for _, h := range list {
		if keep[h] || !hashRe.MatchString(h) {
			continue
		}
		if _, err := s.pool.Exec(ctx, `DELETE FROM files WHERE hash=$1`, h); err != nil {
			return n, err
		}
		if err := os.Remove(s.Path(h)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return n, fmt.Errorf("remove %s: %w", h, err)
		}
		n++
	}
	if n > 0 {
		s.PruneCache(0) // derived files (watermarks, previews) of removed files
	}
	return n, nil
}

// Wipe removes all stored files and derived files of this site (site
// reset). The database rows must already be gone.
func (s *Store) Wipe() error {
	root := s.root()
	if filepath.Base(root) != "files" {
		return fmt.Errorf("refusing to wipe %s", root)
	}
	if err := os.RemoveAll(root); err != nil {
		return err
	}
	return os.MkdirAll(root, 0o750)
}

// headSize is the start of an upload kept for checks (JPEG dimensions
// can follow a long EXIF block).
const headSize = 256 << 10

// MaxPixels limits decoded images (decompression bombs).
const MaxPixels = 80_000_000

// CheckPixels refuses images with more pixels than can be processed
// (S-09: refused when uploaded, not when shown); other files pass. b may be
// the start of the file only.
func CheckPixels(b []byte) error {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil // not an image the wiki decodes (or dimensions not in b)
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxPixels {
		return apperr.New(http.StatusUnprocessableEntity, "image_too_large",
			fmt.Sprintf("image too large: %d × %d pixels (at most %d million)", cfg.Width, cfg.Height, MaxPixels/1_000_000))
	}
	return nil
}

type ownerKey struct{}

// ForOwner stores files under ctx for the account uid (0: no account): they
// count against that account's upload quota instead of the caller's
// (decision of the project owner of 21.12.2026, for the full import, where
// the files belong to the people of the source).
func ForOwner(ctx context.Context, uid int64) context.Context {
	return context.WithValue(ctx, ownerKey{}, uid)
}
