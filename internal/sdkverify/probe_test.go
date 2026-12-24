package sdkverify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkverify/contract"
)

// TestProbe: the probe before an update checks every installed plugin with
// this program and only reads the wiki's database; the new wiki keeps the
// result with the packages and removes the file. A package that cannot be
// checked fails the probe.
func TestProbe(t *testing.T) {
	url := os.Getenv("EWIKI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("EWIKI_TEST_DATABASE_URL not set")
	}
	if sdkhost.LandlockABI() < 1 {
		t.Skip("the kernel offers no Landlock")
	}
	ctx := context.Background()
	made := trackDatabases(t)
	t.Cleanup(func() { noDatabasesLeft(t, url, made()) }) // after the deferred drops

	// a wiki with the package of sdk/examples/package installed
	wikiURL, drop, err := throwawayDatabase(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer drop()
	dir := t.TempDir()
	c := config.Defaults()
	c.Database.URL = wikiURL
	c.Storage.Path = filepath.Join(dir, "data")
	cfgPath := filepath.Join(dir, "config.yaml")
	fileDoc, settings, err := config.SplitDocuments(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.WriteDocument(cfgPath, fileDoc); err != nil {
		t.Fatal(err)
	}
	a, err := app.New(ctx, app.Options{ConfigPath: cfgPath, Log: slog.New(slog.DiscardHandler), Migrate: true, Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ewp := filepath.Join(dir, "example.package.ewp")
	src := filepath.Join(dir, "src")
	bin := filepath.Join(src, "bin", "linux-"+runtime.GOARCH, "example.package")
	for _, args := range [][]string{{"build", "-o", bin, "./examples/package"}, {"run", "./cmd/ewiki-plugin", "pack", src, ewp}} {
		if args[0] == "run" {
			for _, f := range []string{"plugin.yaml", "sbom.cdx.json"} {
				b, err := os.ReadFile(filepath.Join("../../sdk/examples/package", f))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(src, f), b, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		cmd := exec.Command("go", args...)
		cmd.Dir = "../../sdk"
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	raw, err := os.ReadFile(ewp)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(raw)
	sum := hex.EncodeToString(h[:])
	file := app.SDKPackagePath(c.Storage.Path, sum)
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := a.Instance.Shared.QueryRow(ctx, `INSERT INTO sdk_packages (plugin_id, version, sha256, size, level, state, source, view)
		VALUES ('example.package', '1.0.0', $1, $2, 'unsigned', 'active', 'upload', '{}') RETURNING id`, sum, len(raw)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var before int64
	if err := a.Instance.Shared.QueryRow(ctx, `SELECT count(*) FROM sdk_packages`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	res, err := RunProbe(ctx, a.Config.Get(), slog.New(slog.DiscardHandler), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Passed || len(res.Plugins) != 1 || res.Plugins[0].PackageID != id || res.Plugins[0].Result == nil || !res.Plugins[0].Result.Passed {
		t.Fatalf("probe: %+v", res)
	}
	probeFile := filepath.Join(c.Storage.Path, contract.ProbeFile)
	if _, err := os.Stat(probeFile); err != nil {
		t.Fatalf("the result for the new wiki: %v", err)
	}
	// kept with the package by the wiki of this program, and the file goes
	a.Instance.TakeSDKProbe(ctx)
	var verify []byte
	if err := a.Instance.Shared.QueryRow(ctx, `SELECT verify FROM sdk_packages WHERE id=$1`, id).Scan(&verify); err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Probe *app.SDKProbeRecord `json:"probe"`
	}
	if err := json.Unmarshal(verify, &rec); err != nil || rec.Probe == nil || rec.Probe.Result == nil || !rec.Probe.Result.Passed {
		t.Fatalf("kept: %s %v", verify, err)
	}
	if _, err := os.Stat(probeFile); !os.IsNotExist(err) {
		t.Fatalf("the file of the probe stays: %v", err)
	}

	// a package that cannot be checked (its file is damaged) fails the probe
	if err := os.WriteFile(file, []byte(strings.Repeat("x", 512)), 0o600); err != nil {
		t.Fatal(err)
	}
	bad, err := RunProbe(ctx, a.Config.Get(), slog.New(slog.DiscardHandler), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if bad.Passed || bad.Plugins[0].Result.Passed || !strings.Contains(bad.Plugins[0].Result.Error, "unpacking") {
		t.Fatalf("a damaged package: %+v", bad.Plugins[0].Result)
	}
	// a result of another program is removed unused
	b, _ := json.Marshal(contract.Probe{Version: "0.0.0-other", Plugins: bad.Plugins})
	if err := os.WriteFile(probeFile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	a.Instance.TakeSDKProbe(ctx)
	if _, err := os.Stat(probeFile); !os.IsNotExist(err) {
		t.Fatalf("the file of another program stays: %v", err)
	}
	if err := a.Instance.Shared.QueryRow(ctx, `SELECT verify FROM sdk_packages WHERE id=$1`, id).Scan(&verify); err != nil || !strings.Contains(string(verify), `"passed": true`) {
		t.Fatalf("a result of another program was kept: %s %v", verify, err)
	}
	var after int64
	if err := a.Instance.Shared.QueryRow(ctx, `SELECT count(*) FROM sdk_packages`).Scan(&after); err != nil || after != before {
		t.Fatalf("the probe changed the packages: %d, before %d", after, before)
	}
}
