package media

import (
	"context"
	"io"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

// ImportedVersion is one version of a file of the full import; Open gives
// its content (read once, as a stream: versions can be large).
type ImportedVersion struct {
	Open   func() (io.ReadCloser, error)
	Author *int64 // nil: nobody of the wiki
	At     time.Time
	Note   string
}

// ImportedMedium is a file of the full import with all its versions, the
// oldest first (decisions of the project owner of 21.12.2026).
type ImportedMedium struct {
	CategoryID int64
	// ElementID attaches it to its page (in the same category).
	ElementID *int64
	Name      string
	Versions  []ImportedVersion
	// Owner: the account the file belongs to in the source (0: none); the
	// files count against its upload quota, not against who imports.
	Owner int64
	// Test: the checks of an upload and the rights only, nothing stored.
	Test bool
	// InTx runs in the transaction that creates the file (import_refs).
	InTx func(ctx context.Context, tx pgx.Tx, id int64) error
}

// ImportMedium creates a file of the full import with the checks of an
// upload: the right to add files in the category, the size, the pixels and
// the scanners for every version. Author and time come from the source.
func (s *Service) ImportMedium(ctx context.Context, in ImportedMedium) (int64, error) {
	if len(in.Versions) == 0 {
		return 0, apperr.BadRequest("an imported file needs a version")
	}
	p := identity.From(ctx)
	if !s.mayAdd(ctx, p, in.CategoryID) {
		return 0, apperr.Forbidden("adding files needs the permission %q", perm.FilesAdd)
	}
	if in.ElementID != nil && !in.Test {
		if err := s.checkAttach(ctx, in.CategoryID, *in.ElementID); err != nil {
			return 0, err
		}
	}
	name := cleanName(in.Name)
	// every version passes the checks of an upload (size, pixels, type,
	// scanners); the test run stores nothing
	each := func(v ImportedVersion, fn func(io.Reader) error) error {
		rc, err := v.Open()
		if err != nil {
			return err
		}
		defer func() { _ = rc.Close() }()
		return fn(rc)
	}
	if in.Test {
		for _, v := range in.Versions {
			if err := each(v, func(r io.Reader) error { _, err := s.files.Check(ctx, r, name); return err }); err != nil {
				return 0, err
			}
		}
		return 0, nil
	}
	type stored struct {
		hash, mime    string
		size          int64
		width, height int
	}
	put := make([]stored, len(in.Versions))
	octx := storage.ForOwner(ctx, in.Owner)
	for i, v := range in.Versions {
		var f *storage.File
		if err := each(v, func(r io.Reader) error { var err error; f, err = s.files.Put(octx, r, name); return err }); err != nil {
			return 0, err
		}
		w, h := s.storedDims(f)
		put[i] = stored{f.Hash, f.Mime, f.Size, w, h}
	}
	first, last := in.Versions[0], in.Versions[len(in.Versions)-1]
	var id int64
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO media(category_id, name, current, created_by, created_at, updated_at, element_id)
			VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, in.CategoryID, name, len(in.Versions), first.Author, first.At, last.At, in.ElementID).Scan(&id); err != nil {
			return err
		}
		for i, v := range in.Versions {
			if _, err := tx.Exec(ctx, `INSERT INTO media_versions(media_id, version, hash, mime, size, width, height, note, created_by, created_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, id, i+1, put[i].hash, put[i].mime, put[i].size, put[i].width, put[i].height, v.Note, v.Author, v.At); err != nil {
				return err
			}
		}
		if err := audit.Log(ctx, tx, "media.import", "media", id, nil, map[string]any{"name": name, "category": in.CategoryID, "element": in.ElementID, "versions": len(in.Versions)}); err != nil {
			return err
		}
		if in.InTx != nil {
			return in.InTx(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// storedDims reads the size of a stored picture from the start of its file.
func (s *Service) storedDims(f *storage.File) (int, int) {
	if !editable(f.Mime) {
		return 0, 0
	}
	rc, err := s.files.Open(f.Hash)
	if err != nil {
		return 0, 0
	}
	defer func() { _ = rc.Close() }()
	head, err := io.ReadAll(io.LimitReader(rc, 4<<20))
	if err != nil {
		return 0, 0
	}
	return dims(head, f.Mime)
}
