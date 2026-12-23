package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKInstallPlace: with the runner, packages are unpacked into its
// programs directory (it starts no other programs); without
// plugins.runner.programs, installing is refused instead of making a
// plugin that can never start.
func TestSDKInstallPlace(t *testing.T) {
	base := t.TempDir()
	app := func(runner string) *App {
		t.Helper()
		file := filepath.Join(t.TempDir(), "config.yaml")
		doc := "storage:\n  path: " + filepath.Join(base, "storage") + "\n" + runner
		if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		st, err := config.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		return &App{Config: st}
	}
	sum := strings.Repeat("a", 64)

	alone := app("")
	if d := alone.sdkInstallDir("acme.board", "1.0.0", sum, 7); !strings.HasPrefix(d, filepath.Join(base, "storage", "sdk-packages", "installed")+"/") {
		t.Fatalf("without the runner: %s", d)
	}
	if err := alone.checkSDKInstallPlace(); err != nil || alone.sdkRunnerUnpack() {
		t.Fatalf("without the runner: %v", err)
	}

	runner := "plugins:\n  runner:\n    socket: /run/r.sock\n    secret_file: /etc/r.secret\n    data: /var/lib/p/data\n"
	missing := app(runner)
	if err := missing.checkSDKInstallPlace(); err == nil || !strings.Contains(err.Error(), "plugins.runner.programs") {
		t.Fatalf("a runner without programs: %v", err)
	}

	programs := filepath.Join(base, "programs")
	with := app(runner + "    programs: " + programs + "\n")
	d := with.sdkInstallDir("acme.board", "1.0.0", sum, 7)
	if !strings.HasPrefix(d, filepath.Join(programs, "installed")+"/") || with.checkSDKInstallPlace() != nil || !with.sdkRunnerUnpack() {
		t.Fatalf("with the runner: %s", d)
	}
	// a retired version is removed in either place, nothing outside them
	for _, dir := range []string{d, alone.sdkInstallDir("acme.board", "0.9.0", sum, 6), filepath.Join(base, "elsewhere")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		with.removeInstallDir(dir)
	}
	if _, err := os.Stat(d); err == nil {
		t.Error("the runner's installed version stayed")
	}
	if _, err := os.Stat(filepath.Join(base, "elsewhere")); err != nil {
		t.Error("a folder outside the places of packages was removed")
	}
}
