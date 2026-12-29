package app

// The full import (plan-import-technik.md, konzept-import-datei.md): an
// import file (.ewikiimport) with content from another system is uploaded
// in parts (an interrupted upload goes on after the last part received) or,
// by administrators of the instance, named by its path below import.dir of
// config.yaml. The job core.import.check then reads it once completely
// without writing anything (internal/importer) and keeps the report. The
// person needs core.import.run; writing the content follows in the next
// steps of the plan.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/importer"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

// PermImport is the permission of the full import.
const PermImport = "core.import.run"

// JobImportCheck is the job that runs the dry runs.
const JobImportCheck = "core.import.check"

// importSum is a SHA-256 in lower case hex.
var importSum = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ImportRun is a run of the full import.
type ImportRun struct {
	ID            int64           `json:"id"`
	CreatedBy     *int64          `json:"created_by"`
	CreatedByName string          `json:"created_by_name"`
	FileName      string          `json:"file_name"`
	SHA256        string          `json:"sha256"`
	Bytes         int64           `json:"bytes"`
	Received      int64           `json:"received"`
	ServerPath    string          `json:"server_path,omitempty"`
	State         string          `json:"state"`
	Progress      int             `json:"progress"`
	Manifest      json.RawMessage `json:"manifest,omitempty"`
	Report        json.RawMessage `json:"report,omitempty"`
	// Answers to the questions of the file (ImportAnswers) and the report
	// of the test run or the writing (ImportResult).
	Answers   json.RawMessage `json:"answers"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	// ChunkBytes is the largest part of an upload.
	ChunkBytes int64 `json:"chunk_bytes"`
	// Delivery: an import file an SDK plugin delivers (plugin, importer,
	// warnings); empty for an uploaded file.
	Delivery json.RawMessage `json:"delivery,omitempty"`
}

// importDir is the folder of the uploaded import files.
func (a *App) importDir() string { return filepath.Join(a.Config.Get().Storage.Path, "imports") }

// importPath is the uploaded file of a run.
func (a *App) importPath(id int64) string {
	return filepath.Join(a.importDir(), strconv.FormatInt(id, 10)+".ewikiimport")
}

const importColumns = `r.id, r.created_by, COALESCE(u.display_name, ''), r.file_name, COALESCE(r.file_sha256, ''), COALESCE(r.file_bytes, 0), r.received,
	COALESCE(r.server_path, ''), r.state, r.progress, r.manifest, r.answers, r.error, r.created_at, r.updated_at, r.delivery`

func scanImportRun(row pgx.Row, withReport bool) (*ImportRun, error) {
	var r ImportRun
	dest := []any{&r.ID, &r.CreatedBy, &r.CreatedByName, &r.FileName, &r.SHA256, &r.Bytes, &r.Received, &r.ServerPath,
		&r.State, &r.Progress, &r.Manifest, &r.Answers, &r.Error, &r.CreatedAt, &r.UpdatedAt, &r.Delivery}
	if withReport {
		dest = append(dest, &r.Report, &r.Result)
	}
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.NotFound("import run")
		}
		return nil, err
	}
	return &r, nil
}

// requireImport checks the permission of the full import.
func requireImport(ctx context.Context) error { return perm.Require(ctx, PermImport) }

// ImportRuns lists the runs, the newest first (without their reports).
func (a *App) ImportRuns(ctx context.Context) ([]ImportRun, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	rows, err := a.DB.Query(ctx, `SELECT `+importColumns+` FROM import_runs r LEFT JOIN users u ON u.id = r.created_by
		ORDER BY r.id DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ImportRun{}
	chunk := limits.Bytes(a.Config.Get(), limits.ImportChunkMB)
	for rows.Next() {
		r, err := scanImportRun(rows, false)
		if err != nil {
			return nil, err
		}
		r.ChunkBytes = chunk
		out = append(out, *r)
	}
	return out, rows.Err()
}

// ImportRun returns a run with its report.
func (a *App) ImportRun(ctx context.Context, id int64) (*ImportRun, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	return a.importRun(ctx, id)
}

func (a *App) importRun(ctx context.Context, id int64) (*ImportRun, error) {
	r, err := scanImportRun(a.DB.QueryRow(ctx, `SELECT `+importColumns+`, r.report, r.result FROM import_runs r
		LEFT JOIN users u ON u.id = r.created_by WHERE r.id = $1`, id), true)
	if err != nil {
		return nil, err
	}
	r.ChunkBytes = limits.Bytes(a.Config.Get(), limits.ImportChunkMB)
	return r, nil
}

// StartImportUpload begins the upload of an import file of the given size
// and SHA-256 (as the import helper printed it); the parts follow with
// PutImportPart.
func (a *App) StartImportUpload(ctx context.Context, name string, size int64, sum string) (*ImportRun, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	sum = strings.ToLower(strings.TrimSpace(sum))
	if !importSum.MatchString(sum) {
		return nil, apperr.BadRequest("give the SHA-256 of the import file (64 hex digits)")
	}
	if max := limits.Bytes(a.Config.Get(), limits.ImportFileMB); size <= 0 || size > max {
		return nil, apperr.TooLarge("the import file must have between 1 byte and %d MB (limit %s)", max>>20, limits.ImportFileMB)
	}
	if err := os.MkdirAll(a.importDir(), 0o700); err != nil {
		return nil, err
	}
	var id int64
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		// uploads of the wiki wait for each other here, so the bound holds
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('import-uploads', 0))`); err != nil {
			return err
		}
		var open int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM import_runs WHERE state = 'uploading'`).Scan(&open); err != nil {
			return err
		}
		// the bound of unfinished uploads (expert setting)
		if open >= int(limits.Value(a.Config.Get(), limits.ImportOpenUploads)) {
			return apperr.Conflict("%d uploads of import files are not complete; finish or delete one first", open)
		}
		if err := tx.QueryRow(ctx, `INSERT INTO import_runs (created_by, file_name, file_sha256, file_bytes, state)
			VALUES ($1, $2, $3, $4, 'uploading') RETURNING id`, uidOf(ctx), storage.CleanName(name), sum, size).Scan(&id); err != nil {
			return err
		}
		// the file exists before the run is visible: a part never finds
		// none (0600: the file holds content and personal data)
		f, err := os.OpenFile(a.importPath(id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "import.upload", "import", id, nil, map[string]any{"file": storage.CleanName(name), "sha256": sum, "bytes": size})
	})
	if err != nil {
		if id != 0 {
			_ = os.Remove(a.importPath(id))
		}
		return nil, err
	}
	return a.importRun(ctx, id)
}

// uidOf is the account of the caller (nil for the system).
func uidOf(ctx context.Context) *int64 {
	if id := identity.From(ctx).ID(); id != 0 {
		return &id
	}
	return nil
}

// PutImportPart writes the part of an upload that begins at offset. Parts
// come in order: a part that does not begin where the upload stands is
// refused with the current position (409), so a client goes on after an
// interruption from there. The last part checks the SHA-256 of the whole
// file; then the dry run is queued.
func (a *App) PutImportPart(ctx context.Context, id, offset int64, r io.Reader) (*ImportRun, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	run, err := a.importRun(ctx, id)
	if err != nil {
		return nil, err
	}
	switch {
	case run.State != "uploading":
		return nil, apperr.Conflict("the upload of this import file is complete")
	case offset != run.Received:
		return nil, apperr.Conflict("the upload goes on at byte %d", run.Received)
	}
	want := min(run.ChunkBytes, run.Bytes-run.Received)
	f, err := os.OpenFile(a.importPath(id), os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	n, err := io.Copy(io.NewOffsetWriter(f, offset), io.LimitReader(r, want+1))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return nil, err
	case n == 0:
		return nil, apperr.BadRequest("the part is empty")
	case n > want:
		return nil, apperr.BadRequest("the part is larger than %d bytes or goes beyond the end of the file", want)
	}
	// optimistic: only the part that began where the upload stood counts;
	// the checksum of the whole file guards against a part written twice
	// with other bytes
	tag, err := a.DB.Exec(ctx, `UPDATE import_runs SET received = received + $3, updated_at = now()
		WHERE id = $1 AND state = 'uploading' AND received = $2`, id, offset, n)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, apperr.Conflict("another part was received at the same time; ask for the position and go on there")
	}
	if offset+n == run.Bytes {
		if err := a.finishImportUpload(ctx, run); err != nil {
			return nil, err
		}
	}
	return a.importRun(ctx, id)
}

// finishImportUpload compares the SHA-256 of the complete file with the
// one given at the start and queues the dry run, or refuses the file and
// removes it (it changed on the way).
func (a *App) finishImportUpload(ctx context.Context, run *ImportRun) error {
	got, err := fileSum(a.importPath(run.ID))
	if err != nil {
		return err
	}
	if got != run.SHA256 {
		if _, err := a.DB.Exec(ctx, `UPDATE import_runs SET state = 'refused', updated_at = now(),
			error = 'the checksum of the uploaded file does not match: upload it again' WHERE id = $1 AND state = 'uploading'`, run.ID); err != nil {
			return err
		}
		_ = os.Remove(a.importPath(run.ID))
		return nil
	}
	if _, err := a.DB.Exec(ctx, `UPDATE import_runs SET state = 'queued', updated_at = now() WHERE id = $1 AND state = 'uploading'`, run.ID); err != nil {
		return err
	}
	a.Workers.Trigger(JobImportCheck)
	return nil
}

// fileSum is the SHA-256 of a file in hex.
func fileSum(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- the file of an import run in the storage
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ImportFromPath starts a run for a file below import.dir of config.yaml,
// for administrators of the instance (the folder is on the server of the
// instance). The wiki reads the file there and never changes or removes
// it; its SHA-256 is checked again by each dry run.
func (a *App) ImportFromPath(ctx context.Context, rel, sum string) (*ImportRun, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	if !identity.From(ctx).Instance() {
		return nil, apperr.Forbidden("only administrators of the instance name import files on the server")
	}
	sum = strings.ToLower(strings.TrimSpace(sum))
	if !importSum.MatchString(sum) {
		return nil, apperr.BadRequest("give the SHA-256 of the import file (64 hex digits)")
	}
	f, err := a.openServerImport(rel)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	if max := limits.Bytes(a.Config.Get(), limits.ImportFileMB); st.Size() <= 0 || st.Size() > max {
		return nil, apperr.TooLarge("the import file must have between 1 byte and %d MB (limit %s)", max>>20, limits.ImportFileMB)
	}
	var id int64
	err = db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO import_runs (created_by, file_name, file_sha256, file_bytes, received, server_path, state)
			VALUES ($1, $2, $3, $4, $4, $5, 'queued') RETURNING id`, uidOf(ctx), storage.CleanName(rel), sum, st.Size(), rel).Scan(&id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "import.path", "import", id, nil, map[string]any{"path": rel, "sha256": sum, "bytes": st.Size()})
	})
	if err != nil {
		return nil, err
	}
	a.Workers.Trigger(JobImportCheck)
	return a.importRun(ctx, id)
}

// openServerImport opens a regular file below import.dir. The path is
// relative to that folder and cannot leave it, not even through a
// symbolic link (os.Root).
func (a *App) openServerImport(rel string) (*os.File, error) {
	dir := a.Config.Get().Import.Dir
	if dir == "" {
		return nil, apperr.Forbidden("import files on the server are switched off (import.dir in config.yaml)")
	}
	if rel == "" || filepath.IsAbs(rel) || !filepath.IsLocal(rel) {
		return nil, apperr.BadRequest("give the path relative to the import folder of the server")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("the import folder of config.yaml: %w", err)
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, apperr.NotFound("import file")
		}
		return nil, apperr.BadRequest("the import file cannot be opened: %v", err)
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, apperr.BadRequest("the import file is not a plain file")
	}
	return f, nil
}

// DeleteImportRun removes a run and its uploaded file (a file below
// import.dir stays). A dry run in progress is not interrupted.
func (a *App) DeleteImportRun(ctx context.Context, id int64) error {
	if err := requireImport(ctx); err != nil {
		return err
	}
	var path string
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		var state string
		var server *string
		if err := tx.QueryRow(ctx, `SELECT state, server_path FROM import_runs WHERE id = $1 FOR UPDATE`, id).Scan(&state, &server); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("import run")
			}
			return err
		}
		if state == "delivering" || state == "checking" || state == "testing" || state == "writing" || state == "test_queued" || state == "write_queued" || state == "undoing" {
			return apperr.Conflict("the import file is being checked or written; delete it when that is done")
		}
		if server == nil {
			path = a.importPath(id)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM import_runs WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "import.delete", "import", id, map[string]any{"state": state}, nil)
	})
	if err != nil {
		return err
	}
	if path != "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			a.Log.Warn("import file not removed; the job removes it later", "run", id, "err", err)
		}
	}
	return nil
}

// RecheckImportRun queues the dry run of a run again (after the wiki
// changed: a plugin switched on, a language added).
func (a *App) RecheckImportRun(ctx context.Context, id int64) (*ImportRun, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	tag, err := a.DB.Exec(ctx, `UPDATE import_runs SET state = 'queued', progress = 0, error = '', updated_at = now()
		WHERE id = $1 AND state IN ('checked', 'refused', 'failed') AND received = file_bytes`, id)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		if _, err := a.importRun(ctx, id); err != nil {
			return nil, err
		}
		return nil, apperr.Conflict("this import file cannot be checked again now")
	}
	_ = audit.Log(ctx, a.DB, "import.recheck", "import", id, nil, nil)
	a.Workers.Trigger(JobImportCheck)
	return a.importRun(ctx, id)
}

// CheckImports runs the queued dry runs one after the other (job
// core.import.check; one run in the cluster at a time).
func (a *App) CheckImports(ctx context.Context) error {
	// deliveries of plugins that stopped with a restart (their answers
	// were only in memory)
	if err := a.failStaleDeliveries(ctx); err != nil {
		return err
	}
	// the job holds its lock: a run still "checking" was left by a node
	// that stopped
	if _, err := a.DB.Exec(ctx, `UPDATE import_runs SET state = 'queued', progress = 0, updated_at = now() WHERE state = 'checking'`); err != nil {
		return err
	}
	for ctx.Err() == nil {
		var id int64
		err := a.DB.QueryRow(ctx, `UPDATE import_runs SET state = 'checking', progress = 0, updated_at = now()
			WHERE id = (SELECT id FROM import_runs WHERE state = 'queued' ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING id`).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		if err := a.checkImport(ctx, id); err != nil {
			return err
		}
	}
	a.removeLeftImports(ctx)
	return nil
}

// checkImport runs the dry run of one run and keeps the result.
func (a *App) checkImport(ctx context.Context, id int64) error {
	run, err := a.importRun(ctx, id)
	if err != nil {
		return err
	}
	var f *os.File
	if run.ServerPath != "" {
		f, err = a.openServerImport(run.ServerPath)
	} else {
		f, err = os.Open(a.importPath(id)) // #nosec G304 -- the file of the run in the storage
	}
	if err != nil {
		return a.endImportCheck(ctx, id, "failed", nil, nil, err.Error())
	}
	defer f.Close()
	cfg := a.Config.Get()
	p, err := importer.Open(f, run.SHA256, importer.Limits{FileBytes: a.Files.MaxBytes(),
		LineBytes: int(limits.Bytes(cfg, limits.ImportLineKB)), Entries: int(limits.Value(cfg, limits.ImportEntries))})
	switch {
	case errors.Is(err, importer.ErrStructure):
		// a broken or changed file: a problem of the file, not of the run
		return a.endImportCheck(ctx, id, "refused", nil, importer.StructureReport(err), "")
	case err != nil:
		return a.endImportCheck(ctx, id, "failed", nil, nil, err.Error())
	}
	last := time.Now()
	progress := func(done, total int64) {
		if time.Since(last) < 2*time.Second || total <= 0 {
			return
		}
		last = time.Now()
		_, _ = a.DB.Exec(ctx, `UPDATE import_runs SET progress = $2, updated_at = now() WHERE id = $1 AND state = 'checking'`, id, done*1000/total)
	}
	rep, err := importer.Check(ctx, p, &importEnv{a: a}, progress)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err() // stopped: the next run of the job starts it again
		}
		return a.endImportCheck(ctx, id, "failed", p.Manifest, nil, err.Error())
	}
	state := "checked"
	if !rep.OK() {
		state = "refused"
	}
	return a.endImportCheck(ctx, id, state, p.Manifest, rep, "")
}

// endImportCheck keeps the result of a dry run.
func (a *App) endImportCheck(ctx context.Context, id int64, state string, m *importfile.Manifest, rep *importer.Report, msg string) error {
	return db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE import_runs SET state = $2, progress = 1000, manifest = $3, report = $4, error = $5, updated_at = now()
			WHERE id = $1`, id, state, m, rep, msg); err != nil {
			return err
		}
		after := map[string]any{"state": state}
		if rep != nil {
			after["problems"] = len(rep.Problems) + rep.More
			after["counts"] = rep.Counts
		}
		return audit.Log(ctx, tx, "import.check", "import", id, nil, after)
	})
}

// removeLeftDeliveries removes the temporary folders of deliveries by
// plugins that no longer run (left by a stop of the server; they hold
// content and personal data).
func (a *App) removeLeftDeliveries(ctx context.Context, entries []os.DirEntry) {
	dirs := map[int64]string{}
	for _, e := range entries {
		id, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".delivery"), 10, 64)
		if err == nil && strings.HasSuffix(e.Name(), ".delivery") && e.IsDir() {
			dirs[id] = e.Name()
		}
	}
	if len(dirs) == 0 {
		return
	}
	ids := make([]int64, 0, len(dirs))
	for id := range dirs {
		ids = append(ids, id)
	}
	rows, err := a.DB.Query(ctx, `SELECT id FROM import_runs WHERE id = ANY($1) AND state = 'delivering'`, ids)
	if err != nil {
		return
	}
	running, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return
	}
	for _, id := range running {
		delete(dirs, id)
	}
	for _, name := range dirs {
		_ = os.RemoveAll(filepath.Join(a.importDir(), name))
	}
}

// removeLeftImports removes uploaded files without a run (left when a run
// was deleted while its file could not be removed, or by a stop between
// writing the file and the run); only files older than a day.
func (a *App) removeLeftImports(ctx context.Context) {
	entries, err := os.ReadDir(a.importDir())
	if err != nil {
		return
	}
	a.removeLeftDeliveries(ctx, entries)
	ids := map[int64]string{}
	for _, e := range entries {
		id, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".ewikiimport"), 10, 64)
		if err != nil || !strings.HasSuffix(e.Name(), ".ewikiimport") || !e.Type().IsRegular() {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			ids[id] = e.Name()
		}
	}
	if len(ids) == 0 {
		return
	}
	list := make([]int64, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	rows, err := a.DB.Query(ctx, `SELECT id FROM import_runs WHERE id = ANY($1)`, list)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			delete(ids, id)
		}
	}
	if rows.Err() != nil {
		return
	}
	for _, name := range ids {
		_ = os.Remove(filepath.Join(a.importDir(), name))
	}
}

// importEnv is the state of the wiki for the dry run.
type importEnv struct{ a *App }

func (e *importEnv) Need(_ context.Context, need string) error {
	kind, name, _ := strings.Cut(need, ":")
	switch {
	case name == "":
	case kind == "type" && e.a.Content.Type(name) != nil:
		return nil
	case (kind == "macro" || kind == "block") && e.a.Content.HasMacro(name):
		return nil
	case kind == "right" && slices.Contains(slices.Collect(maps.Values(acl.Names)), name):
		return nil
	case kind == "right" && perm.Validate(perm.Category, []string{name}) == nil:
		// a named permission of a category (core.comments.write …)
		return nil
	case kind == "type" || kind == "macro" || kind == "block" || kind == "right":
		return errors.New("not available in this wiki")
	case kind == "kind" && name == "calendar" && e.a.Content.EventsAvailable():
		return nil
	case kind == "kind":
		// lines of this kind (calendar, shortcut) are not imported yet
		return errors.New("this wiki does not import these lines yet")
	}
	return errors.New("unknown need")
}

func (e *importEnv) CheckBody(_ context.Context, typ string, body json.RawMessage) error {
	t := e.a.Content.Type(typ)
	if t == nil {
		return fmt.Errorf("the element type %q is not available", typ)
	}
	stored, err := t.Normalize(body)
	if err != nil {
		return err
	}
	if k, ok := t.(content.KeepChecker); ok {
		if err := k.CheckKept(body); err != nil {
			return fmt.Errorf("%w: %v", importer.ErrChanged, err)
		}
		return nil
	}
	var a, b any
	if json.Unmarshal(body, &a) != nil || json.Unmarshal(stored, &b) != nil || !reflect.DeepEqual(a, b) {
		return fmt.Errorf("%w: the cleaning of the wiki changes the content", importer.ErrChanged)
	}
	return nil
}

func (e *importEnv) CheckComment(_ context.Context, src string) error {
	err := e.a.Content.CheckComment(src)
	if errors.Is(err, content.ErrCommentChanged) {
		return fmt.Errorf("%w: %v", importer.ErrChanged, err)
	}
	return err
}

func (e *importEnv) ValidLang(lang string) bool { return e.a.Content.ValidLang(lang) }

func (e *importEnv) CheckFile(ctx context.Context, name, _ string, _ int64, r io.Reader) error {
	_, err := e.a.Files.Check(ctx, r, name)
	return err
}
