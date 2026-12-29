package app

// Packages of SDK plugins (plan P5c): reading one as installing will
// (format, limits, manifest, program names, signature and level,
// licences of the bill of materials), and keeping the packages handed in
// for installation until an instance administrator decides. A package
// handed in waits; it never becomes active by itself (decision of the
// project owner, 08.12.2026). The files lie in the wiki's file storage
// (<storage.path>/sdk-packages, shared by the nodes of a cluster), the
// records in the shared schema (sdk_packages).

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/internal/worker"
	"github.com/mtsonline/enterprisewiki/sdk/manifest"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// SDKPackageFile is one file of a package as an administrator sees it.
type SDKPackageFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// SDKPackageGrant is a grant a plugin asks for, with its reason per language.
type SDKPackageGrant struct {
	Key    string            `json:"key"`
	Reason map[string]string `json:"reason"`
}

// SDKPackageEmit is an event a package's plugin emits.
type SDKPackageEmit struct {
	Name    string            `json:"name"`
	Label   map[string]string `json:"label"`
	Payload string            `json:"payload"` // the JSON schema
}

// SDKPackageView is what an administrator sees of a package.
type SDKPackageView struct {
	ID          string            `json:"id"`
	Version     string            `json:"version"`
	Name        map[string]string `json:"name"`
	Description map[string]string `json:"description"`
	License     string            `json:"license"`
	Programs    map[string]string `json:"programs"`
	Database    bool              `json:"database"`
	Grants      []SDKPackageGrant `json:"grants"`
	Events      []string          `json:"events"`
	// Emits are the plugin's own events (manifest: emits), with the
	// schema of what each passes on.
	Emits       []SDKPackageEmit `json:"emits"`
	Permissions []string         `json:"permissions"`
	Files       []SDKPackageFile `json:"files"`
	// Signature is the level of trust and who signed (an unsigned package
	// runs only where config.yaml allows it, plugins.sdk_unsigned).
	Signature pkg.Verdict `json:"signature"`
	// Licenses are the licences of the components in the bill of
	// materials (all on the permitted list, or the package is refused);
	// NoSBOM: the package carries none.
	Licenses []string `json:"licenses"`
	NoSBOM   bool     `json:"no_sbom,omitempty"`
	// sbomModules are the Go modules the bill of materials lists (by
	// module path, from the name or the purl pkg:golang/…).
	sbomModules map[string]bool
}

// sdkPackageLimits are the limits of the expert settings for packages.
func (a *App) sdkPackageLimits() pkg.Limits {
	return SDKPackageLimits(a.Config.Get())
}

// SDKPackageLimits are the limits of reading a package (expert settings).
func SDKPackageLimits(c *config.Config) pkg.Limits {
	return pkg.Limits{Files: int(limits.Value(c, limits.SDKPackageFiles)), // #nosec G115 -- bounded limit
		FileBytes: limits.Bytes(c, limits.SDKPackageFileMB), Bytes: limits.Bytes(c, limits.SDKPackageMB)}
}

// ReadSDKPackage reads a package from r as installing will and returns
// what an administrator sees. Anything that does not hold is an error
// with the reason (400; 413 when the request body was over its limit).
func (a *App) ReadSDKPackage(ctx context.Context, r io.Reader) (*SDKPackageView, error) {
	var sbom []byte
	p, err := pkg.Read(r, a.sdkPackageLimits(), func(path string, size int64, _ bool, body io.Reader) error {
		if path != pkg.SBOM {
			return nil
		}
		if size > maxSBOM {
			return apperr.BadRequest("the bill of materials (%s) is larger than %d bytes", pkg.SBOM, maxSBOM)
		}
		var err error
		sbom, err = io.ReadAll(body)
		return err
	})
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, apperr.TooLarge("the package is larger than the limit core.plugins.sdk_package_mb")
		}
		var ae *apperr.Error
		if errors.As(err, &ae) {
			return nil, err
		}
		return nil, apperr.BadRequest("%s", err.Error())
	}
	mf, err := manifest.Load(p.Manifest)
	if err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	if err := p.CheckID(mf.GetId()); err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	if err := p.CheckMigrations(mf.GetDatabase()); err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	var localeFiles []string
	for _, l := range mf.GetLanguages() {
		localeFiles = append(localeFiles, l.GetFile())
	}
	if err := p.CheckLanguages(localeFiles); err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	if err := p.CheckUIScripts(sdkplugins.UIAssets(mf)); err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	if err := p.CheckUIImages(sdkplugins.UIImages(mf)); err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	// what this wiki cannot run is refused now, not after the consent
	if err := sdkplugins.CheckSupported(mf); err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	// a signature that does not hold refuses the package
	trust, err := sdkplugins.PackageTrust(ctx, a.DB, time.Now())
	if err != nil {
		return nil, err
	}
	verdict, err := p.Verify(mf.GetId(), mf.GetVersion(), trust)
	if err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	v := &SDKPackageView{ID: mf.GetId(), Version: mf.GetVersion(), Name: texts(mf.GetName().GetText()), Description: texts(mf.GetDescription().GetText()),
		License: mf.GetLicense(), Programs: p.Programs(), Database: mf.GetDatabase(), Grants: []SDKPackageGrant{}, Events: []string{}, Emits: []SDKPackageEmit{},
		Permissions: []string{}, Files: []SDKPackageFile{}, Signature: verdict, Licenses: []string{}}
	for _, g := range mf.GetGrants() {
		v.Grants = append(v.Grants, SDKPackageGrant{Key: g.GetKey(), Reason: texts(g.GetReason().GetText())})
	}
	for _, ev := range mf.GetEvents() {
		v.Events = append(v.Events, ev.GetType())
	}
	for _, d := range mf.GetEmits() {
		v.Emits = append(v.Emits, SDKPackageEmit{Name: d.GetName(), Label: texts(d.GetLabel().GetText()), Payload: d.GetOutput().GetJson()})
	}
	for _, d := range mf.GetPermissions() {
		v.Permissions = append(v.Permissions, d.GetKey())
	}
	v.Files = append(v.Files, SDKPackageFile{Path: pkg.ManifestSums, Size: int64(len(p.SumsFile))})
	if p.SigFile != nil {
		v.Files = append(v.Files, SDKPackageFile{Path: pkg.ManifestSig, Size: int64(len(p.SigFile))})
	}
	for _, path := range p.Paths() {
		v.Files = append(v.Files, SDKPackageFile{Path: path, Size: p.Sizes[path], SHA256: p.Sums[path]})
	}
	if sbom == nil {
		v.NoSBOM = true
	} else if v.Licenses, v.sbomModules, err = sbomLicenses(sbom); err != nil {
		return nil, err
	}
	return v, nil
}

// texts is a text per language, never null in an answer.
func texts(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// maxSBOM bounds the bill of materials the wiki reads.
const maxSBOM = 8 << 20

// permittedLicenses are the licences of components a package may contain:
// the permissive list of the project (CLAUDE.md, section 2). The plugin's
// own licence is its maker's affair (the manifest names it); its
// components must allow it to be shipped.
var permittedLicenses = map[string]bool{
	"MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true, "Apache-2.0": true, "ISC": true, "Zlib": true,
	"Unlicense": true, "CC0-1.0": true, "0BSD": true, "Unicode-3.0": true, "OFL-1.1": true,
}

// sbomLicenses reads the licences of a CycloneDX bill of materials (JSON)
// and refuses a component whose licence is not on the permitted list, or
// that names none. An expression ("MIT OR Apache-2.0") passes when one
// alternative of each OR is permitted and every part of an AND is.
func sbomLicenses(b []byte) ([]string, map[string]bool, error) {
	type lic struct {
		License *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"license"`
		Expression string `json:"expression"`
	}
	var doc struct {
		BOMFormat  string `json:"bomFormat"`
		Components []struct {
			Name     string `json:"name"`
			Version  string `json:"version"`
			PURL     string `json:"purl"`
			Licenses []lic  `json:"licenses"`
		} `json:"components"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || doc.BOMFormat != "CycloneDX" {
		return nil, nil, apperr.BadRequest("%s is not a CycloneDX bill of materials in JSON", pkg.SBOM)
	}
	seen := map[string]bool{}
	out := []string{}
	modules := map[string]bool{}
	for _, c := range doc.Components {
		modules[c.Name] = true
		if path, ok := strings.CutPrefix(c.PURL, "pkg:golang/"); ok {
			if i := strings.IndexAny(path, "@?#"); i >= 0 {
				path = path[:i]
			}
			if p, err := url.PathUnescape(path); err == nil {
				modules[p] = true
			}
		}
		if len(c.Licenses) == 0 {
			return nil, nil, apperr.BadRequest("the component %s %s names no licence", c.Name, c.Version)
		}
		for _, l := range c.Licenses {
			expr := l.Expression
			if l.License != nil {
				expr = l.License.ID
			}
			if expr == "" || !licenseExprPermitted(expr) {
				return nil, nil, apperr.BadRequest("the component %s %s has the licence %q, which is not on the permitted list", c.Name, c.Version, expr)
			}
			if !seen[expr] {
				seen[expr] = true
				out = append(out, expr)
			}
		}
	}
	return out, modules, nil
}

// licenseExprPermitted checks a simple SPDX expression without brackets:
// alternatives joined by OR, each a list of ids joined by AND.
func licenseExprPermitted(expr string) bool {
	if len(expr) > 200 || strings.ContainsAny(expr, "()") {
		return false
	}
	for _, alt := range strings.Split(expr, " OR ") {
		ok := true
		for _, id := range strings.Split(alt, " AND ") {
			if !permittedLicenses[strings.TrimSpace(id)] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// SDKPackage is a package handed in for installation.
type SDKPackage struct {
	ID          int64           `json:"id"`
	PluginID    string          `json:"plugin_id"`
	Version     string          `json:"version"`
	SHA256      string          `json:"sha256"`
	Size        int64           `json:"size"`
	Level       string          `json:"level"`
	State       string          `json:"state"` // pending, refused, installing, updating, active, disabled, previous, retired, removed, failed
	Reason      string          `json:"reason,omitempty"`
	Source      string          `json:"source"` // upload, inbox
	View        *SDKPackageView `json:"view"`
	SubmittedAt time.Time       `json:"submitted_at"`
	SubmittedBy *int64          `json:"submitted_by,omitempty"`
	DecidedAt   *time.Time      `json:"decided_at,omitempty"`
	DecidedBy   *int64          `json:"decided_by,omitempty"`
	// what the administrator confirmed when installing
	Grants        []string `json:"grants"`
	Net           []string `json:"net"`
	AllowInternal bool     `json:"allow_internal"`
	// Error: why the installation failed
	Error string `json:"error,omitempty"`
	// Update: what installing a waiting package of an installed plugin
	// changes; Rollback: the previous version an installed one can go back
	// to (plan P5d)
	Update   *SDKUpdateInfo   `json:"update,omitempty"`
	Rollback *SDKRollbackInfo `json:"rollback,omitempty"`
	// Verify is the latest check with its examples (plan P5e); nil: never
	// checked
	Verify *SDKVerifyRecord `json:"verify,omitempty"`
	// TolerateMigrations: migrations of the plugin's own database this
	// version lacks but runs with, set when it became active again by
	// going back after a check proved it (plan P5e)
	TolerateMigrations []config.ToleratedMigration `json:"tolerate_migrations"`
	dir                string
}

// sdkPackageDir is where the package files lie: below the file storage,
// so the nodes of a cluster share them.
func (a *App) sdkPackageDir() string {
	return filepath.Join(a.Config.Get().Storage.Path, "sdk-packages")
}

// sdkInstallDir is where an installed package is unpacked.
// The record's id makes it unique: the same package can be installed
// again (after going back) while an older record of it still names its
// directory.
func (a *App) sdkInstallDir(pluginID, version, sum string, id int64) string {
	return filepath.Join(a.sdkInstalledBase(), pluginID, fmt.Sprintf("%s-%s-%d", version, sum[:12], id))
}

// sdkInstalledBase is where installed packages are unpacked: with the
// runner below its programs directory (it starts only programs from
// there), else in the wiki's storage.
func (a *App) sdkInstalledBase() string {
	if r := a.Config.Get().Plugins.Runner; r.Socket != "" && r.Programs != "" {
		return filepath.Join(r.Programs, "installed")
	}
	return filepath.Join(a.sdkPackageDir(), "installed")
}

// sdkRunnerUnpack: packages go to the runner's programs directory, where
// plugins of users of their own pass through and run the programs (x for
// others; their content is a signed package, nothing secret).
func (a *App) sdkRunnerUnpack() bool {
	r := a.Config.Get().Plugins.Runner
	return r.Socket != "" && r.Programs != ""
}

// checkSDKInstallPlace refuses an installation the runner could not start:
// with a runner, plugins.runner.programs must be set.
func (a *App) checkSDKInstallPlace() error {
	if r := a.Config.Get().Plugins.Runner; r.Socket != "" && r.Programs == "" {
		return apperr.Conflict("plugins.runner.programs is not set in config.yaml: the runner starts only programs from its programs directory, so the wiki cannot install packages for it")
	}
	return nil
}

// sdkPackagePath is the file of a package, named by its SHA-256.
func (a *App) sdkPackagePath(sum string) string {
	return SDKPackagePath(a.Config.Get().Storage.Path, sum)
}

// SDKPackagePath is where the package file of sum is kept below the
// storage path.
func SDKPackagePath(storage, sum string) string {
	return filepath.Join(storage, "sdk-packages", "files", sum[:2], sum+".ewp")
}

// SubmitSDKPackage reads a package from r, checks it as installing will
// and keeps it as waiting for an administrator's decision. by is the
// account that handed it in (nil: the folder inbox). The same package
// waiting already is returned as it is.
func (a *App) SubmitSDKPackage(ctx context.Context, r io.Reader, source string, by *int64) (*SDKPackage, error) {
	if a.Site != "main" {
		return nil, apperr.Forbidden("packages of SDK plugins are handed in on the main site")
	}
	dir := a.sdkPackageDir()
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o750); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, a.sdkPackageLimits().Bytes+(16<<20)+1))
	if err != nil {
		_ = tmp.Close()
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, apperr.TooLarge("the package is larger than the limit core.plugins.sdk_package_mb")
		}
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	// the kept bytes are the ones checked: read back from the file
	view, err := a.ReadSDKPackage(ctx, tmp)
	_ = tmp.Close()
	if err != nil {
		return nil, err
	}
	if view.Signature.Level == pkg.LevelUnsigned && !a.Config.Get().Plugins.SDKUnsigned {
		return nil, apperr.BadRequest("the package is not signed; unsigned packages are allowed only with plugins.sdk_unsigned in config.yaml")
	}
	// decision of the project owner, 08.12.2026: without a bill of
	// materials the licences could not be checked
	if view.NoSBOM {
		return nil, apperr.BadRequest("the package has no bill of materials (sbom.cdx.json, CycloneDX); it is needed for installing")
	}
	// decision of the project owner, 08.12.2026: every Go module compiled
	// into a program must be in the bill of materials
	if err := checkProgramModules(tmp.Name(), view.sbomModules); err != nil {
		return nil, err
	}
	if a.Instance != nil && a.Instance.SDK != nil {
		for _, p := range a.Instance.SDK.List() {
			if p.Dev && p.ID == view.ID {
				return nil, apperr.Conflict("the plugin %s runs in the development mode (plugins.sdk_dev); remove it there first", view.ID)
			}
		}
	}
	sum := hex.EncodeToString(h.Sum(nil))
	// an update must be newer than the installed version (plan P5d)
	if cur, err := a.installedSDKRecord(ctx, a.DB, view.ID); err != nil {
		return nil, err
	} else if cur != nil {
		if err := checkNewer(view, sum, cur); err != nil {
			return nil, err
		}
		if err := checkSigner(view, cur); err != nil {
			return nil, err
		}
	}
	dst := a.sdkPackagePath(sum)
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return nil, err
		}
		if err := os.Chmod(tmp.Name(), 0o400); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp.Name(), dst); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(view)
	if err != nil {
		return nil, err
	}
	var id int64
	err = a.DB.QueryRow(ctx, `INSERT INTO sdk_packages(plugin_id, version, sha256, size, level, source, view, submitted_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (sha256) WHERE state = 'pending' DO NOTHING RETURNING id`,
		view.ID, view.Version, sum, size, view.Signature.Level, source, raw, by).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := a.DB.QueryRow(ctx, `SELECT id FROM sdk_packages WHERE sha256=$1 AND state='pending'`, sum).Scan(&id); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return a.SDKPackage(ctx, id)
}

const sdkPackageCols = `id, plugin_id, version, sha256, size, level, state, reason, source, view, submitted_at, submitted_by, decided_at, decided_by,
	grants, net, allow_internal, dir, error, verify, tolerate_migrations`

func scanSDKPackage(row pgx.Row) (*SDKPackage, error) {
	var p SDKPackage
	var raw, verify, tolerate []byte
	if err := row.Scan(&p.ID, &p.PluginID, &p.Version, &p.SHA256, &p.Size, &p.Level, &p.State, &p.Reason, &p.Source, &raw,
		&p.SubmittedAt, &p.SubmittedBy, &p.DecidedAt, &p.DecidedBy, &p.Grants, &p.Net, &p.AllowInternal, &p.dir, &p.Error, &verify, &tolerate); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &p.View); err != nil {
		return nil, err
	}
	if verify != nil {
		if err := json.Unmarshal(verify, &p.Verify); err != nil {
			return nil, err
		}
	}
	if err := json.Unmarshal(tolerate, &p.TolerateMigrations); err != nil {
		return nil, err
	}
	if p.TolerateMigrations == nil {
		p.TolerateMigrations = []config.ToleratedMigration{}
	}
	return &p, nil
}

// SDKPackage returns one package handed in.
func (a *App) SDKPackage(ctx context.Context, id int64) (*SDKPackage, error) {
	p, err := scanSDKPackage(a.DB.QueryRow(ctx, `SELECT `+sdkPackageCols+` FROM sdk_packages WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("package")
	}
	if err != nil {
		return nil, err
	}
	if err := a.withVersions(ctx, []*SDKPackage{p}); err != nil {
		return nil, err
	}
	return p, nil
}

// SDKPackages lists the packages handed in, newest first.
func (a *App) SDKPackages(ctx context.Context) ([]*SDKPackage, error) {
	rows, err := a.DB.Query(ctx, `SELECT `+sdkPackageCols+` FROM sdk_packages ORDER BY submitted_at DESC, id DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*SDKPackage{}
	for rows.Next() {
		p, err := scanSDKPackage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, a.withVersions(ctx, out)
}

// RefuseSDKPackage refuses a waiting package with a reason; it stays
// visible until core.plugins.sdk_package_keep_days have passed.
func (a *App) RefuseSDKPackage(ctx context.Context, id int64, reason string, by *int64) (*SDKPackage, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || len([]rune(reason)) > 500 || strings.ContainsFunc(reason, unicode.IsControl) {
		return nil, apperr.BadRequest("give a reason of 1 to 500 characters on one line")
	}
	tag, err := a.DB.Exec(ctx, `UPDATE sdk_packages SET state='refused', reason=$2, decided_at=now(), decided_by=$3
		WHERE id=$1 AND state='pending'`, id, reason, by)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		if _, err := a.SDKPackage(ctx, id); err != nil {
			return nil, err
		}
		return nil, apperr.Conflict("only a waiting package can be refused")
	}
	return a.SDKPackage(ctx, id)
}

// pruneSDKPackages deletes refused, failed, retired and removed packages after the
// days of the expert setting, and their files when no other record names
// them. An installation or update that was cut off (the process ended
// while it ran; it takes at most sdkInstallWait) is marked failed and its
// directory removed; the version before an update stays as it was
// recorded.
func (a *App) pruneSDKPackages(ctx context.Context) (int, error) {
	rows, err := a.DB.Query(ctx, `UPDATE sdk_packages SET state='failed', error='the installation was interrupted'
		WHERE state IN ('installing', 'updating') AND decided_at < now() - interval '10 minutes' RETURNING plugin_id, version, sha256, id`)
	if err != nil {
		return 0, err
	}
	cut, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) {
		var id, version, sum string
		var n int64
		err := row.Scan(&id, &version, &sum, &n)
		return a.sdkInstallDir(id, version, sum, n), err
	})
	if err != nil {
		return 0, err
	}
	for _, d := range cut {
		a.removeInstallDir(d)
	}
	days := limits.Value(a.Config.Get(), limits.SDKPackageKeepDays)
	rows, err = a.DB.Query(ctx, `DELETE FROM sdk_packages WHERE state IN ('refused', 'failed', 'retired', 'removed')
		AND decided_at < now() - make_interval(days => $1) RETURNING sha256, dir`, days)
	if err != nil {
		return 0, err
	}
	gone, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([2]string, error) {
		var x [2]string
		err := row.Scan(&x[0], &x[1])
		return x, err
	})
	if err != nil || len(gone) == 0 {
		return 0, err
	}
	// a file goes once no record names it any more (asked after the
	// delete: two deleted records of the same package see each other in
	// their own statement)
	sums := make([]string, 0, len(gone))
	for _, x := range gone {
		sums = append(sums, x[0])
		// directories are unique per record (sdkInstallDir)
		a.removeInstallDir(x[1])
	}
	rows, err = a.DB.Query(ctx, `SELECT DISTINCT sha256 FROM sdk_packages WHERE sha256 = ANY($1)`, sums)
	if err != nil {
		return len(gone), err
	}
	kept, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return len(gone), err
	}
	for _, sum := range sums {
		if slices.Contains(kept, sum) {
			continue
		}
		if err := os.Remove(a.sdkPackagePath(sum)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return len(gone), fmt.Errorf("sdk package file: %w", err)
		}
	}
	return len(gone), nil
}

// registerSDKPackageJobs deletes refused packages after their days, takes
// in the packages of the folder inbox every minute and cleans the file
// areas of the plugins every hour (main site only: packages and file areas
// belong to the whole instance).
func (a *App) registerSDKPackageJobs() {
	if a.Site != "main" {
		return
	}
	a.Workers.Register(worker.Job{Name: "sdk.packages.prune", Interval: time.Hour, Run: func(ctx context.Context) error {
		n, err := a.pruneSDKPackages(ctx)
		if n > 0 {
			a.Log.Info("refused packages of SDK plugins deleted", "packages", n)
		}
		return err
	}})
	a.Workers.Register(worker.Job{Name: "sdk.packages.inbox", Interval: time.Minute, Run: func(ctx context.Context) error {
		_, _, err := a.takeSDKInbox(ctx)
		return err
	}})
	// files the plugins published to sites follow their paths
	a.Workers.Register(worker.Job{Name: jobSDKFilesPublish, Interval: time.Minute, Run: func(ctx context.Context) error {
		if a.Instance == nil {
			return nil
		}
		n, err := a.Instance.PublishSDKFiles(ctx)
		if n > 0 {
			a.Log.Info("published files of SDK plugins copied to their sites", "files", n)
		}
		return err
	}})
	// the file areas of the plugins belong to the whole instance as well
	a.Workers.Register(worker.Job{Name: "sdk.files.gc", Interval: time.Hour, Run: func(ctx context.Context) error {
		if a.Instance == nil {
			return nil
		}
		n, err := a.Instance.GCSDKFiles(ctx)
		if n > 0 {
			a.Log.Info("contents of file areas of SDK plugins removed", "files", n)
		}
		return err
	}})
}

// checkProgramModules reads the Go modules compiled into every program of
// the package (debug/buildinfo; a program that is not a Go program has
// none to read) and refuses one that the bill of materials does not list.
// The package is an uncompressed tar, so each program lies at a known
// place in the file and is read there without copying it.
func checkProgramModules(file string, listed map[string]bool) error {
	f, err := os.Open(file) // #nosec G304 -- the package just handed in, below the wiki's storage
	if err != nil {
		return err
	}
	defer f.Close()
	cr := &countingReader{r: f}
	tr := tar.NewReader(cr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, _, ok := pkg.Program(h.Name); !ok || h.Typeflag != tar.TypeReg {
			continue
		}
		bi, err := buildinfo.Read(io.NewSectionReader(f, cr.n, h.Size))
		if err != nil {
			continue // not a Go program
		}
		for _, d := range bi.Deps {
			m := d
			if d.Replace != nil {
				m = d.Replace
			}
			if !listed[m.Path] && !listed[d.Path] {
				return apperr.BadRequest("the program %s contains the Go module %s %s, which the bill of materials does not list", h.Name, m.Path, m.Version)
			}
		}
	}
}

// countingReader counts the bytes read: after tar.Reader.Next the count is
// where the entry's content starts (tar reads whole blocks, no further).
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}
