//go:build linux

package pluginrunner

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

func TestMain(m *testing.M) {
	// the test program is also the sandbox launcher, like the runner's
	if len(os.Args) > 1 && os.Args[1] == sdkhost.SandboxArg {
		os.Exit(sdkhost.SandboxMain(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == FilesArg {
		os.Exit(FilesMain(os.Args[2:]))
	}
	// wiki and runner are one user in the tests; the check that they
	// differ is tested on its own (TestNewRefuses)
	sameUserForTests = true
	os.Exit(m.Run())
}

// runner starts a runner with programs and data directories of its own.
func runner(t *testing.T) (*Client, Config) {
	t.Helper()
	base := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Socket: filepath.Join(base, "runner.sock"), Secret: []byte(strings.Repeat("s", 32)),
		Programs: filepath.Join(base, "programs"), Data: filepath.Join(base, "data"), WikiUID: os.Getuid(), Launcher: self}
	for _, d := range []string{cfg.Programs, cfg.Data} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := New(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	c, err := NewClient(cfg.Socket, cfg.Secret)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, err := c.Status(context.Background()); err == nil {
			break
		} else if i > 100 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return c, cfg
}

// hello builds the SDK's example plugin into the runner's programs.
func hello(t *testing.T, programs string) (string, []byte) {
	t.Helper()
	program := filepath.Join(programs, "hello")
	cmd := exec.Command("go", "build", "-o", program, "./examples/hello")
	cmd.Dir = "../../sdk"
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	m, err := os.ReadFile("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(m)
	return program, sum[:]
}

// TestRunnerStartsPlugin: the host starts the example plugin through the
// runner; handshake, Start and signs of life work across it, the plugin
// is confined and ends when the host stops it.
func TestRunnerStartsPlugin(t *testing.T) {
	if sdkhost.LandlockABI() < 1 {
		t.Skip("the kernel offers no Landlock")
	}
	c, cfg := runner(t)
	program, sum := hello(t, cfg.Programs)
	lim := sdkhost.DefaultLimits()
	lim.PingInterval, lim.PingTimeout = 100*time.Millisecond, time.Second
	p, err := sdkhost.Start(sdkhost.Spec{ID: "example.hello", Version: "1.0.0", Binary: program, ManifestSHA256: sum,
		Dir: filepath.Join(cfg.Data, "example.hello"), Limits: lim, Spawner: c, Group: true,
		Sandbox: sdkhost.Sandbox{Launcher: cfg.Launcher}}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for p.Status().State != sdkhost.StateRunning {
		if time.Now().After(deadline) {
			t.Fatalf("not running: %+v", p.Status())
		}
		time.Sleep(50 * time.Millisecond)
	}
	// signs of life pass through the runner
	time.Sleep(300 * time.Millisecond)
	if st := p.Status(); st.State != sdkhost.StateRunning {
		t.Fatalf("state %+v", st)
	}
	// no backup of its files while it runs: they would change
	if _, err := c.Files(context.Background(), "example.hello", io.Discard); err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("files of a running plugin: %v", err)
	}
	p.Stop()
	if st := p.Status(); st.State != sdkhost.StateStopped {
		t.Fatalf("after Stop: %+v", st)
	}
}

// TestRunnerRefuses: what the runner never starts, whatever the wiki asks.
func TestRunnerRefuses(t *testing.T) {
	c, cfg := runner(t)
	program, _ := hello(t, cfg.Programs)
	outside := filepath.Join(t.TempDir(), "evil")
	if err := os.WriteFile(outside, []byte("#!/bin/sh\n"), 0o700); err != nil { // #nosec G306 -- a test program
		t.Fatal(err)
	}
	link := filepath.Join(cfg.Programs, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	ok := SpawnRequest{ID: "example.hello", Program: program, Dir: filepath.Join(cfg.Data, "example.hello"),
		OpenFiles: 64, MemoryBytes: 1 << 28, FileBytes: 1 << 20, Processes: 512}
	for name, change := range map[string]func(r *SpawnRequest){
		"program outside":      func(r *SpawnRequest) { r.Program = outside },
		"symlink outside":      func(r *SpawnRequest) { r.Program = link },
		"dot dot":              func(r *SpawnRequest) { r.Program = cfg.Programs + "/../" + filepath.Base(outside) },
		"another plugin's dir": func(r *SpawnRequest) { r.Dir = filepath.Join(cfg.Data, "other.plugin") },
		"dir outside":          func(r *SpawnRequest) { r.Dir = "/tmp/example.hello" },
		"core id":              func(r *SpawnRequest) { r.ID, r.Dir = "core.x", filepath.Join(cfg.Data, "core.x") },
		"no memory limit":      func(r *SpawnRequest) { r.MemoryBytes = 0 },
		"huge open files":      func(r *SpawnRequest) { r.OpenFiles = 1 << 30 },
		"no process limit":     func(r *SpawnRequest) { r.Processes = 0 },
		"huge process limit":   func(r *SpawnRequest) { r.Processes = 1 << 30 },
		"not executable":       func(r *SpawnRequest) { r.Program = cfg.Programs },
		// a check's directory only with the check's mark, and the mark only there
		"check's dir unmarked": func(r *SpawnRequest) { r.Dir = filepath.Join(cfg.Data, ".verify", checkToken, "example.hello") },
		"marked own dir":       func(r *SpawnRequest) { r.Check = true },
	} {
		r := ok
		change(&r)
		body := fmt.Sprintf(`{"id":%q,"program":%q,"dir":%q,"check":%t,"open_files":%d,"memory_bytes":%d,"file_bytes":%d,"processes":%d}`,
			r.ID, r.Program, r.Dir, r.Check, r.OpenFiles, r.MemoryBytes, r.FileBytes, r.Processes)
		code, err := c.call(context.Background(), http.MethodPost, "/v1/spawn", []byte(body), nil)
		if err == nil || code != http.StatusForbidden {
			t.Errorf("%s: %d %v", name, code, err)
		}
	}
}

// checkToken is a token of a check of the tests.
const checkToken = "0123456789abcdef0123456789abcdef"

// TestRunnerAuth: without the secret, with an old or a repeated request,
// the runner answers nothing.
func TestRunnerAuth(t *testing.T) {
	c, cfg := runner(t)
	wrong, err := NewClient(cfg.Socket, []byte(strings.Repeat("x", 32)))
	if err != nil {
		t.Fatal(err)
	}
	if code, err := wrong.call(context.Background(), http.MethodGet, "/v1/status", nil, nil); err == nil || code != http.StatusForbidden {
		t.Fatalf("a wrong secret: %d %v", code, err)
	}
	send := func(ts int64, nonce string) int {
		req, _ := http.NewRequest(http.MethodGet, "http://runner/v1/status", nil)
		req.Header.Set(HeaderAuth, strconv.FormatInt(ts, 10)+":"+nonce+":"+Sign(cfg.Secret, ts, nonce, http.MethodGet, "/v1/status", nil))
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	nonce := strings.Repeat("a", 32)
	if got := send(time.Now().Unix(), nonce); got != http.StatusOK {
		t.Fatalf("a fresh request: %d", got)
	}
	if got := send(time.Now().Unix(), nonce); got != http.StatusForbidden {
		t.Fatalf("a repeated request: %d", got)
	}
	if got := send(time.Now().Add(-2*time.Minute).Unix(), strings.Repeat("b", 32)); got != http.StatusForbidden {
		t.Fatalf("an old request: %d", got)
	}
}

// TestNewRefuses: a runner as the wiki's user, a short secret or relative
// paths are refused.
func TestNewRefuses(t *testing.T) {
	sameUserForTests = false
	defer func() { sameUserForTests = true }()
	good := Config{Socket: "/run/r.sock", Secret: []byte(strings.Repeat("s", 32)), Programs: "/p", Data: "/d",
		WikiUID: os.Getuid() + 1, Launcher: "/bin/ewiki"}
	if _, err := New(good, nil); err != nil {
		t.Fatalf("a good configuration: %v", err)
	}
	for name, change := range map[string]func(c *Config){
		"same user":    func(c *Config) { c.WikiUID = os.Getuid() },
		"short secret": func(c *Config) { c.Secret = []byte("short") },
		"relative":     func(c *Config) { c.Data = "data" },
		"no launcher":  func(c *Config) { c.Launcher = "" },
	} {
		c := good
		change(&c)
		if _, err := New(c, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestRunnerUser: a process of another user than the wiki's gets nothing,
// even with the right secret.
func TestRunnerUser(t *testing.T) {
	base := t.TempDir()
	cfg := Config{Socket: filepath.Join(base, "runner.sock"), Secret: []byte(strings.Repeat("s", 32)),
		Programs: base, Data: base, WikiUID: os.Getuid() + 1, Launcher: "/bin/true"}
	srv, err := New(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	defer func() {
		cancel()
		<-done
	}()
	c, err := NewClient(cfg.Socket, cfg.Secret)
	if err != nil {
		t.Fatal(err)
	}
	var code int
	for i := 0; i < 100; i++ {
		if code, err = c.call(context.Background(), http.MethodGet, "/v1/status", nil, nil); code != 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code != http.StatusForbidden {
		t.Fatalf("another user: %d %v", code, err)
	}
}

// TestRunnerLate: the wiki may start before the runner; it waits for it,
// and the plugin starts once the runner is there.
func TestRunnerLate(t *testing.T) {
	if sdkhost.LandlockABI() < 1 {
		t.Skip("the kernel offers no Landlock")
	}
	base := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Socket: filepath.Join(base, "runner.sock"), Secret: []byte(strings.Repeat("s", 32)),
		Programs: filepath.Join(base, "programs"), Data: filepath.Join(base, "data"), WikiUID: os.Getuid(), Launcher: self}
	for _, d := range []string{cfg.Programs, cfg.Data} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	program, sum := hello(t, cfg.Programs)
	c, err := NewClient(cfg.Socket, cfg.Secret)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		time.Sleep(1500 * time.Millisecond) // the runner comes later
		done <- srv.Serve(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	p, err := sdkhost.Start(sdkhost.Spec{ID: "example.hello", Version: "1.0.0", Binary: program, ManifestSHA256: sum,
		Dir: filepath.Join(cfg.Data, "example.hello"), Spawner: c, Group: true,
		Sandbox: sdkhost.Sandbox{Launcher: cfg.Launcher}}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("the wiki did not wait for the runner: %v", err)
	}
	defer p.Stop()
	deadline := time.Now().Add(20 * time.Second)
	for p.Status().State != sdkhost.StateRunning {
		if time.Now().After(deadline) {
			t.Fatalf("not running: %+v", p.Status())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestRunnerRefusalIsFinal: a start the runner refuses switches the
// plugin off at once instead of trying again.
func TestRunnerRefusalIsFinal(t *testing.T) {
	if sdkhost.LandlockABI() < 1 {
		t.Skip("the kernel offers no Landlock")
	}
	c, cfg := runner(t)
	outside := filepath.Join(t.TempDir(), "hello")
	program, sum := hello(t, cfg.Programs)
	if err := os.Rename(program, outside); err != nil {
		t.Fatal(err)
	}
	p, err := sdkhost.Start(sdkhost.Spec{ID: "example.hello", Version: "1.0.0", Binary: outside, ManifestSHA256: sum,
		Dir: filepath.Join(cfg.Data, "example.hello"), Spawner: c, Group: true,
		Sandbox: sdkhost.Sandbox{Launcher: cfg.Launcher}}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	deadline := time.Now().Add(10 * time.Second)
	for p.Status().State != sdkhost.StateDisabled {
		if time.Now().After(deadline) {
			t.Fatalf("not switched off: %+v", p.Status())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if st := p.Status(); st.Crashes != 0 || !strings.Contains(st.Reason, "refused") {
		t.Fatalf("status %+v", st)
	}
}
