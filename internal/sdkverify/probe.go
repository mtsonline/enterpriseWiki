package sdkverify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkverify/contract"
	"github.com/mtsonline/enterprisewiki/internal/version"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// The probe before an update of the wiki (plan P5e, decided on 23.12.2026):
// the update scripts start the NEW program with ProbeArg before they switch
// over. It checks every installed SDK plugin with that program, each like
// the check before installing, and says whether all of them pass. The
// database of the running wiki is only read, in a read-only transaction,
// and only with columns every version since the packages has: the new
// program's migrations have not run, and must not run, at this point.

// ProbeArg is the first argument of the probe.
const ProbeArg = contract.ProbeArg

// Probe exit codes: all passed (or none installed), some did not pass, the
// probe itself could not run.
const (
	ProbePassed = 0
	ProbeFailed = 1
	ProbeError  = 2
)

// ProbeMain is the probe's process: --config PATH (default EWIKI_CONFIG).
// The result goes to the standard output as JSON and into ProbeFile below
// the storage path; a line per plugin goes to the standard error.
func ProbeMain(args []string) int {
	fs := flag.NewFlagSet(ProbeArg, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	cfgPath := fs.String("config", os.Getenv("EWIKI_CONFIG"), "the configuration of the wiki")
	if err := fs.Parse(args); err != nil {
		return ProbeError
	}
	if *cfgPath == "" {
		fmt.Fprintln(os.Stderr, "probe: --config is needed (or EWIKI_CONFIG)")
		return ProbeError
	}
	store, err := config.Open(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "probe:", err)
		return ProbeError
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	res, err := RunProbe(ctx, store.Get(), log, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "probe:", err)
		return ProbeError
	}
	if err := json.NewEncoder(os.Stdout).Encode(res); err != nil {
		return ProbeError
	}
	if !res.Passed {
		return ProbeFailed
	}
	return ProbePassed
}

// installedPackage is an installed package as the probe reads it.
type installedPackage struct {
	id                    int64
	pluginID, ver, sha256 string
	grants                []string
}

// RunProbe checks every installed SDK plugin of the wiki of c with this
// program and leaves the result in ProbeFile below the storage path. A
// line per plugin goes to out.
func RunProbe(ctx context.Context, c *config.Config, log *slog.Logger, out io.Writer) (*contract.Probe, error) {
	list, err := installedPackages(ctx, c.Database.URL)
	if err != nil {
		return nil, fmt.Errorf("the installed plugins: %w", err)
	}
	res := &contract.Probe{Version: version.Version, Commit: version.Commit, At: time.Now().UTC().Format(time.RFC3339), Passed: true,
		Plugins: []contract.Probed{}}
	for _, p := range list {
		r, err := probeOne(ctx, c, p, log)
		if err != nil {
			// the probe could not check it: that is a failure of the plugin's
			// probe, not a reason to stop checking the others
			r = &Result{Error: err.Error()}
		}
		res.Plugins = append(res.Plugins, contract.Probed{PackageID: p.id, PluginID: p.pluginID, Version: p.ver, SHA256: p.sha256, Grants: p.grants, Result: r})
		state := "passed"
		if !r.Passed {
			state, res.Passed = "NOT PASSED", false
		}
		fmt.Fprintf(out, "probe: %s %s (package %d): %s\n", p.pluginID, p.ver, p.id, state)
		if ctx.Err() != nil {
			return nil, errors.New("the probe was ended before it was done")
		}
	}
	if err := writeProbeFile(c.Storage.Path, res); err != nil {
		return nil, err
	}
	return res, nil
}

// installedPackages reads the installed packages, read-only.
func installedPackages(ctx context.Context, url string) ([]installedPackage, error) {
	pool, err := db.Open(ctx, url, 1)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	var out []installedPackage
	err = pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, plugin_id, version, sha256, grants FROM sdk_packages
			WHERE state IN ('active', 'disabled') ORDER BY plugin_id, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p installedPackage
			if err := rows.Scan(&p.id, &p.pluginID, &p.ver, &p.sha256, &p.grants); err != nil {
				return err
			}
			if p.grants == nil {
				p.grants = []string{}
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

// probeOne unpacks one package for the check, checks it and removes what
// it unpacked again.
func probeOne(ctx context.Context, c *config.Config, p installedPackage, log *slog.Logger) (*Result, error) {
	r := c.Plugins.Runner
	forRunner := r.Socket != "" && r.Programs != ""
	base := filepath.Join(c.Storage.Path, "sdk-packages")
	if forRunner {
		base = r.Programs
	}
	dir, err := os.MkdirTemp(base, ".probe-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if forRunner {
		if err := os.Chmod(dir, 0o751); err != nil { // #nosec G302 G703 -- a directory just made below the programs directory of config.yaml; x for the plugin's own user
			return nil, err
		}
	}
	unpacked := filepath.Join(dir, "package")
	if err := app.UnpackSDKPackage(app.SDKPackagePath(c.Storage.Path, p.sha256), unpacked, forRunner, app.SDKPackageLimits(c)); err != nil {
		return nil, fmt.Errorf("unpacking: %w", err)
	}
	in := Input{DatabaseURL: c.Database.URL, PluginID: p.pluginID,
		Program:  filepath.Join(unpacked, filepath.FromSlash(path.Join("bin", "linux-"+runtime.GOARCH, p.pluginID))),
		Manifest: filepath.Join(unpacked, pkg.ManifestYAML), Grants: p.grants, SandboxOff: c.Plugins.Sandbox == "off"}
	if r.Socket != "" {
		tok := make([]byte, 16)
		if _, err := rand.Read(tok); err != nil {
			return nil, err
		}
		in.Token = hex.EncodeToString(tok)
		in.Runner = contract.Runner{Socket: r.Socket, SecretFile: r.SecretFile, Data: r.Data, Programs: r.Programs}
		defer func() {
			if err := app.RemoveCheckDirectory(context.WithoutCancel(ctx), r, in.Token, p.pluginID); err != nil {
				log.Warn("the directory of a check of an SDK plugin is left", "err", err)
			}
		}()
	}
	wait := time.Duration(limits.Value(c, limits.SDKVerifySeconds)) * time.Second
	cctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	res, err := Run(cctx, in, log)
	if cctx.Err() != nil && ctx.Err() == nil {
		return nil, fmt.Errorf("the check did not finish within %s (core.plugins.sdk_verify_seconds)", wait)
	}
	return res, err
}

// writeProbeFile leaves the result for the new wiki (only the wiki's user
// reads it), replacing an older one.
func writeProbeFile(storage string, res *contract.Probe) error {
	b, err := json.Marshal(res)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(storage, ".sdk-probe-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(storage, contract.ProbeFile)) // #nosec G703 -- a fixed name below the storage path of config.yaml
}
