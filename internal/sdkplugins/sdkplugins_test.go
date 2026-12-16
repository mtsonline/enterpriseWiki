//go:build linux

package sdkplugins

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

func TestMain(m *testing.M) {
	// the test program is also the sandbox launcher, like the wiki's
	if len(os.Args) > 1 && os.Args[1] == sdkhost.SandboxArg {
		os.Exit(sdkhost.SandboxMain(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// hello builds the SDK's example plugin.
func hello(t *testing.T) (program, manifest string) {
	t.Helper()
	dir := t.TempDir()
	program = filepath.Join(dir, "hello")
	cmd := exec.Command("go", "build", "-o", program, "./examples/hello")
	cmd.Dir = "../../sdk"
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	abs, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return program, abs
}

// TestDevMode: the configured example plugin runs confined and is listed
// as a plugin of the development mode; configurations that must not run
// are listed with the reason and never started.
func TestDevMode(t *testing.T) {
	program, mf := hello(t)
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("manifest_version: \"1\"\nid: core.evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// another plugin whose program is missing
	raw, err := os.ReadFile(mf)
	if err != nil {
		t.Fatal(err)
	}
	otherDir := t.TempDir()
	other := filepath.Join(otherDir, "other.yaml")
	if err := os.WriteFile(other, []byte(strings.ReplaceAll(string(raw), "example.hello", "example.other")), 0o600); err != nil {
		t.Fatal(err)
	}
	// its texts lie next to the manifest, with the keys of its id
	if err := os.MkdirAll(filepath.Join(otherDir, "locales"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"en", "de"} {
		texts, err := os.ReadFile(filepath.Join(filepath.Dir(mf), "locales", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(otherDir, "locales", lang+".json"), []byte(strings.ReplaceAll(string(texts), "example.hello", "example.other")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// and the scripts of its views that draw themselves (manifest: ui)
	if err := os.MkdirAll(filepath.Join(otherDir, "ui"), 0o700); err != nil {
		t.Fatal(err)
	}
	scripts, err := os.ReadDir(filepath.Join(filepath.Dir(mf), "ui"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range scripts {
		script, err := os.ReadFile(filepath.Join(filepath.Dir(mf), "ui", f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(otherDir, "ui", f.Name()), script, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := New(nil)
	m.Load([]config.SDKDevPlugin{
		{Program: program, Manifest: mf},
		{Program: program, Manifest: mf},                 // twice
		{Program: program, Manifest: bad},                // invalid manifest
		{Program: "/nonexistent/hello", Manifest: other}, // no program
	}, Options{Dir: filepath.Join(t.TempDir(), "sdk-plugins"), Launcher: self, HostVersion: "test"})
	listed := m.List()
	if len(listed) != 4 || listed[0].Status != nil {
		t.Fatalf("before Start: %+v", listed)
	}
	m.Start()
	defer m.Stop()

	deadline := time.Now().Add(15 * time.Second)
	for {
		var running *Info
		for _, p := range m.List() {
			if p.Status != nil && p.Status.State == sdkhost.StateRunning {
				running = &p
			}
		}
		if running != nil {
			if running.ID != "example.hello" || !running.Dev || !strings.HasPrefix(running.Status.Sandbox, "landlock-") {
				t.Fatalf("running: %+v", running)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the example plugin did not run: %+v", m.List())
		}
		time.Sleep(50 * time.Millisecond)
	}
	var errs []string
	started := 0
	for _, p := range m.List() {
		if p.Error != "" {
			errs = append(errs, p.Error)
		}
		if p.Status != nil {
			started++
		}
	}
	if started != 1 || len(errs) != 3 {
		t.Fatalf("started %d, errors %q", started, errs)
	}
	for _, want := range []string{"configured twice", "core. is reserved", "not an executable file"} {
		if !strings.Contains(strings.Join(errs, "\n"), want) {
			t.Errorf("no error %q in %q", want, errs)
		}
	}
}

// TestDevModeNet: a confirmed target the manifest does not ask for keeps
// the plugin from starting.
func TestDevModeNet(t *testing.T) {
	program, mf := hello(t)
	m := New(nil)
	m.Load([]config.SDKDevPlugin{{Program: program, Manifest: mf, Net: []string{"api.example.com"}}}, Options{})
	if l := m.List(); len(l) != 1 || !strings.Contains(l[0].Error, "not a target the manifest asks for") {
		t.Fatalf("%+v", l)
	}
}

// TestSandboxOff: with plugins.sandbox: off the plugin runs unconfined and
// says so; without it the sandbox is on (see TestDevMode).
func TestSandboxOff(t *testing.T) {
	program, mf := hello(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := New(nil)
	m.Load([]config.SDKDevPlugin{{Program: program, Manifest: mf}},
		Options{Dir: filepath.Join(t.TempDir(), "sdk-plugins"), Launcher: self, SandboxOff: true})
	m.Start()
	defer m.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := m.WaitRunning(ctx, "example.hello"); err != nil {
		t.Fatal(err)
	}
	if st := m.List()[0].Status; st == nil || st.Sandbox != "off" {
		t.Fatalf("status: %+v", st)
	}
}
