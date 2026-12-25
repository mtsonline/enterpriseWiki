package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/internal/sdkverify/contract"
	"github.com/mtsonline/enterprisewiki/internal/version"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// The check of an SDK plugin before it is installed (plan P5e, decided on
// 23.12.2026): its examples run in a process of its own against a wiki of
// their own (internal/sdkverify). This file starts that process and reads
// its result; the server never runs the plugin's examples itself.

// verifyMu: one check at a time in this process (a check builds a whole
// wiki and starts the plugin).
var verifyMu sync.Mutex

// maxVerifyOutput bounds what the server reads of a check.
const maxVerifyOutput = 4 << 20

// SDKVerifyRecord is the latest check of a package, kept with it: the
// result, the grants it ran with, the version of the wiki and when.
type SDKVerifyRecord struct {
	Result *contract.Result `json:"result"`
	// Previous: the version going back was checked to (an update with
	// migrations, plan P5e); nil: none was.
	Previous *SDKVerifyPrevious `json:"previous,omitempty"`
	// Probe: the probe of the package by the program of this wiki before
	// the update to it (sdkprobe.go); nil: none.
	Probe   *SDKProbeRecord `json:"probe,omitempty"`
	Grants  []string        `json:"grants"`
	Version string          `json:"version"`
	Commit  string          `json:"commit"`
	At      time.Time       `json:"at"`
}

// SDKVerifyPrevious names the version a check ran going back to: its
// record and package.
type SDKVerifyPrevious struct {
	ID     int64  `json:"id"`
	SHA256 string `json:"sha256"`
}

// sdkVerifyReuse is how long a passed check counts for installing the same
// package with the same grants on the same version of the wiki (the
// administrator usually checks in the dialog and then installs).
const sdkVerifyReuse = time.Hour

// fresh: the record is a passed check of exactly these grants on this
// program of the wiki, recent enough to install without running it again,
// and, when going back to prev is to be checked, one that checked it.
func (v *SDKVerifyRecord) fresh(grants []string, prev *SDKPackage) bool {
	if v == nil || v.Result == nil || !v.Result.Passed || v.Version != version.Version || v.Commit != version.Commit ||
		time.Since(v.At) > sdkVerifyReuse {
		return false
	}
	if prev != nil && (v.Previous == nil || v.Previous.ID != prev.ID || v.Previous.SHA256 != prev.SHA256) {
		return false
	}
	a, b := slices.Clone(v.Grants), slices.Clone(grants)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// requireSDKCheck is the check before a package is installed or updated
// (decided on 23.12.2026): a passed check of the same grants within the
// hour counts, otherwise it runs now. A package that does not pass is not
// installed; the result stays with it.
func (a *App) requireSDKCheck(ctx context.Context, rec *SDKPackage, grants []string) error {
	prev, err := a.checkPrevious(ctx, rec)
	if err != nil {
		return err
	}
	if rec.Verify.fresh(grants, prev) {
		return nil
	}
	res, err := a.VerifySDKPackage(ctx, rec.ID, grants)
	if err != nil {
		return err
	}
	if !res.Passed {
		return apperr.Conflict("the plugin did not pass the check with its examples; the results are shown at the package")
	}
	return nil
}

// checkPrevious is the version going back to is checked with the package
// rec (plan P5e): for a waiting package the installed version, for an
// installed one its previous version, and only when rec brings migrations
// of the plugin's own database that version lacks. nil: none.
func (a *App) checkPrevious(ctx context.Context, rec *SDKPackage) (*SDKPackage, error) {
	var states []string
	switch rec.State {
	case "pending":
		states = []string{"active", "disabled"}
	case "active", "disabled":
		states = []string{"previous"}
	default:
		return nil, nil
	}
	prev, err := scanSDKPackage(a.DB.QueryRow(ctx, `SELECT `+sdkPackageCols+` FROM sdk_packages
		WHERE plugin_id=$1 AND state = ANY($2) AND id <> $3 ORDER BY id DESC LIMIT 1`, rec.PluginID, states, rec.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(newMigrations(prev.View, rec.View)) == 0 {
		return nil, nil
	}
	return prev, nil
}

// VerifySDKPackage checks the plugin of a package (waiting or installed)
// with the grants the administrator would confirm: grants the manifest
// does not ask for are refused, as when installing. The result is kept
// with the package.
func (a *App) VerifySDKPackage(ctx context.Context, id int64, grants []string) (*contract.Result, error) {
	if a.Site != "main" || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.Forbidden("packages of SDK plugins are checked on the main site")
	}
	rec, err := a.SDKPackage(ctx, id)
	if err != nil {
		return nil, err
	}
	switch rec.State {
	case "pending", "active", "disabled", "previous":
	default:
		return nil, apperr.Conflict("a package in the state %s is not checked", rec.State)
	}
	view, err := a.readSDKPackageFile(ctx, a.sdkPackagePath(rec.SHA256))
	if err != nil {
		return nil, err
	}
	if view.ID != rec.PluginID || view.Version != rec.Version {
		return nil, apperr.BadRequest("the package file no longer matches its record")
	}
	if view.Signature.Level == pkg.LevelUnsigned && !a.Config.Get().Plugins.SDKUnsigned {
		return nil, apperr.BadRequest("the package is not signed; unsigned packages are allowed only with plugins.sdk_unsigned in config.yaml")
	}
	if grants == nil {
		grants = []string{}
	}
	if err := checkConfirmed(view, SDKInstallInput{Grants: grants}); err != nil {
		return nil, err
	}
	// unpacked for the check only, like an installation, and removed after
	// with the runner below its programs directory, where it starts
	// programs (and the plugin's user passes through, never lists)
	base := a.sdkPackageDir()
	if a.sdkRunnerUnpack() {
		base = a.Config.Get().Plugins.Runner.Programs
	}
	dir, err := os.MkdirTemp(base, ".verify-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if a.sdkRunnerUnpack() {
		if err := os.Chmod(dir, 0o751); err != nil { // #nosec G302 -- the runner's programs: x for the plugin's own user
			return nil, err
		}
	}
	unpacked := filepath.Join(dir, "package")
	if err := a.unpackSDKPackage(a.sdkPackagePath(rec.SHA256), unpacked); err != nil {
		return nil, err
	}
	prog := filepath.Join(unpacked, filepath.FromSlash(path.Join("bin", "linux-"+runtime.GOARCH, view.ID)))
	in := contract.Input{PluginID: view.ID, Program: prog, Manifest: filepath.Join(unpacked, pkg.ManifestYAML), Grants: grants}
	// going back after its migrations: the version before, unpacked too
	prev, err := a.checkPrevious(ctx, rec)
	if err != nil {
		return nil, err
	}
	var checked *SDKVerifyPrevious
	if prev != nil {
		pv, err := a.readSDKPackageFile(ctx, a.sdkPackagePath(prev.SHA256))
		if err != nil {
			return nil, err
		}
		if pv.ID != prev.PluginID || pv.Version != prev.Version {
			return nil, apperr.BadRequest("the package file of version %s no longer matches its record", prev.Version)
		}
		before := filepath.Join(dir, "previous")
		if err := a.unpackSDKPackage(a.sdkPackagePath(prev.SHA256), before); err != nil {
			return nil, err
		}
		in.Previous = &contract.Previous{Program: filepath.Join(before, filepath.FromSlash(path.Join("bin", "linux-"+runtime.GOARCH, pv.ID))),
			Manifest: filepath.Join(before, pkg.ManifestYAML), Grants: slices.Clone(prev.Grants)}
		checked = &SDKVerifyPrevious{ID: prev.ID, SHA256: prev.SHA256}
	}
	res, err := a.runSDKCheck(ctx, in)
	if err != nil {
		return nil, err
	}
	rec2, err := json.Marshal(SDKVerifyRecord{Result: res, Previous: checked, Grants: grants, Version: version.Version, Commit: version.Commit, At: time.Now()})
	if err != nil {
		return nil, err
	}
	if _, err := a.DB.Exec(ctx, `UPDATE sdk_packages SET verify=$2 WHERE id=$1`, id, rec2); err != nil {
		return nil, err
	}
	return res, nil
}

// VerifySDKDev checks a plugin of the development mode (plugins.sdk_dev)
// with its confirmed grants. Not required there, but at hand.
func (a *App) VerifySDKDev(ctx context.Context, pluginID string) (*contract.Result, error) {
	if a.Site != "main" || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.Forbidden("SDK plugins are checked on the main site")
	}
	if _, dev := a.Instance.SDK.Loaded(pluginID); dev {
		for _, d := range a.Config.Get().Plugins.SDKDev {
			raw, err := os.ReadFile(d.Manifest) // #nosec G304 -- a path from config.yaml
			if err != nil {
				continue
			}
			var m struct {
				ID string `yaml:"id"`
			}
			if yaml.Unmarshal(raw, &m) == nil && m.ID == pluginID {
				return a.runSDKCheck(ctx, contract.Input{PluginID: pluginID, Program: d.Program, Manifest: d.Manifest, Grants: d.Grants})
			}
		}
	}
	return nil, apperr.NotFound("SDK plugin of the development mode")
}

// runSDKCheck starts the check's process, waits at most
// core.plugins.sdk_verify_seconds and reads its result.
func (a *App) runSDKCheck(ctx context.Context, in contract.Input) (*contract.Result, error) {
	if !verifyMu.TryLock() {
		return nil, apperr.Conflict("another check of an SDK plugin runs; try again when it is done")
	}
	defer verifyMu.Unlock()
	c := a.Config.Get()
	in.DatabaseURL = c.Database.URL
	in.SandboxOff = c.Plugins.Sandbox == "off"
	if r := c.Plugins.Runner; r.Socket != "" {
		// the runner starts the plugin in a directory of this check
		tok := make([]byte, 16)
		if _, err := rand.Read(tok); err != nil {
			return nil, err
		}
		in.Token = hex.EncodeToString(tok)
		in.Runner = contract.Runner{Socket: r.Socket, SecretFile: r.SecretFile, Data: r.Data, Programs: r.Programs}
		defer a.removeCheckDirectory(context.WithoutCancel(ctx), r, in.Token, in.PluginID)
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	wait := time.Duration(limits.Value(c, limits.SDKVerifySeconds)) * time.Second
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait)
	defer cancel()
	cmd := exec.CommandContext(cctx, self, contract.Arg) // #nosec G204 -- the wiki's own program
	cmd.Stdin = bytes.NewReader(raw)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &capped{b: &stdout, n: maxVerifyOutput}
	cmd.Stderr = &capped{b: &stderr, n: 64 << 10}
	// its own process group, signalled as a whole; the plugin the check
	// starts ends with it (its standard input closes)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// at the end of the time: SIGTERM first, so the check drops its
	// databases; whatever still runs half a minute later is killed
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 30 * time.Second
	err = cmd.Run()
	a.dropCheckDatabases(context.WithoutCancel(ctx))
	if cctx.Err() != nil {
		return nil, apperr.Conflict("the check did not finish within %s (core.plugins.sdk_verify_seconds)", wait)
	}
	var res contract.Result
	if jerr := json.Unmarshal(stdout.Bytes(), &res); jerr != nil {
		return nil, fmt.Errorf("the check ended without a result (%v): %s", errors.Join(err, jerr), lastLines(stderr.String(), 10))
	}
	if res.Error != "" {
		return nil, fmt.Errorf("the check: %s", res.Error)
	}
	a.Log.Info("SDK plugin checked", "plugin", in.PluginID, "passed", res.Passed, "checks", len(res.Checks))
	return &res, nil
}

// removeCheckDirectory removes the directory of a check in the runner's
// data: what the plugin wrote (the runner, as the plugin's user), then the
// directories the check made.
func (a *App) removeCheckDirectory(ctx context.Context, r config.PluginRunner, token, pluginID string) {
	if err := RemoveCheckDirectory(ctx, r, token, pluginID); err != nil {
		a.Log.Warn("the directory of a check of an SDK plugin is left", "err", err)
	}
}

// RemoveCheckDirectory removes the directory of a check in the runner's
// data: what the plugin wrote (the runner, as the plugin's user), then the
// directories the check made.
func RemoveCheckDirectory(ctx context.Context, r config.PluginRunner, token, pluginID string) error {
	dir := filepath.Join(r.Data, ".verify", token)
	keeper, err := sdkplugins.RunnerFiles(r)
	if err == nil {
		err = keeper.EmptyVerify(ctx, token, pluginID)
	}
	if err == nil {
		err = os.RemoveAll(dir)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	return nil
}

// dropCheckDatabases drops databases of checks that were left behind (a
// check that was killed). Never with FORCE: a database still in use is a
// check running on another node, and dropping it fails.
func (a *App) dropCheckDatabases(ctx context.Context) {
	rows, err := a.Instance.Shared.Query(ctx, `SELECT datname FROM pg_database WHERE datname LIKE 'ewiki\_verify\_%'`)
	if err != nil {
		return
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return
	}
	for _, n := range names {
		if _, err := a.Instance.Shared.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{n}.Sanitize()); err == nil {
			a.Log.Warn("dropped a database a check of an SDK plugin left behind", "database", n)
		}
	}
}

// capped keeps the first n bytes written to it.
type capped struct {
	b *bytes.Buffer
	n int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.n - c.b.Len(); room > 0 {
		if len(p) > room {
			c.b.Write(p[:room])
		} else {
			c.b.Write(p)
		}
	}
	return len(p), nil
}

var _ io.Writer = (*capped)(nil)

// lastLines are the last n lines of s.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
