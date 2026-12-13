//go:build linux

package sdkhost

import (
	"context"
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// bins holds the plugin programs built once for all tests.
var bins string

func TestMain(m *testing.M) {
	// the test program is also the sandbox launcher, like the wiki's
	if len(os.Args) > 1 && os.Args[1] == SandboxArg {
		os.Exit(SandboxMain(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == seccompProbeArg {
		os.Exit(seccompProbeMain(os.Args[2:]))
	}
	dir, err := os.MkdirTemp("", "ewiki-sdkhost-")
	if err != nil {
		panic(err)
	}
	bins = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// build makes a plugin program (once per name).
func build(t *testing.T, name, dir, pkg string, ldflags string) string {
	t.Helper()
	out := filepath.Join(bins, name)
	if _, err := os.Stat(out); err == nil {
		return out
	}
	cmd := exec.Command("go", "build", "-o", out, "-ldflags", ldflags, pkg)
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", name, err, b)
	}
	return out
}

func helloPlugin(t *testing.T) (string, []byte) {
	bin := build(t, "hello", "../../sdk", "./examples/hello", "")
	m, err := os.ReadFile("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(m)
	return bin, sum[:]
}

func badPlugin(t *testing.T, mode string) (string, []byte) {
	bin := build(t, "bad-"+mode, ".", "./testdata/badplugin", "-X main.mode="+mode)
	sum := sha256.Sum256([]byte("test manifest of test.bad"))
	return bin, sum[:]
}

// sandbox confines the test plugins like the wiki does, with the test
// program as the launcher.
func sandbox() Sandbox {
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return Sandbox{Launcher: self}
}

// fast are limits for tests: short waits, few crashes.
func fast() Limits {
	l := DefaultLimits()
	l.StartTimeout, l.PingInterval, l.PingTimeout, l.PingFailures = 5*time.Second, 100*time.Millisecond, 200*time.Millisecond, 2
	l.BackoffMin, l.BackoffMax, l.MaxCrashes, l.CrashWindow, l.StopGrace = 50*time.Millisecond, 200*time.Millisecond, 3, time.Minute, 2*time.Second
	return l
}

// waitState polls until the plugin is in state (at most 15 s).
func waitState(t *testing.T, p *Plugin, state string) Status {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		st := p.Status()
		if st.State == state {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain for %s: %+v", state, st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// TestHelloPlugin: the example plugin of the SDK is started as a real
// process, answers the handshake, starts, lives; calls carry the session;
// Stop ends the process.
func TestHelloPlugin(t *testing.T) {
	bin, sum := helloPlugin(t)
	dir := filepath.Join(t.TempDir(), "example.hello")
	p, err := Start(Spec{Sandbox: sandbox(), ID: "example.hello", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: dir, HostVersion: "test", Limits: fast()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	st := waitState(t, p, StateRunning)
	if st.PID == 0 || st.SDK != plugin.SDKVersion || !alive(st.PID) {
		t.Fatalf("running: %+v", st)
	}
	res, err := p.Client().Ping(context.Background(), &pluginv1.PingRequest{})
	if err != nil || res.GetState() != pluginv1.PingResponse_STATE_OK {
		t.Fatalf("ping: %v %v", res, err)
	}
	// the sockets of the run are for the plugin's user only
	runs, _ := filepath.Glob(filepath.Join(dir, "run-*"))
	if len(runs) != 1 {
		t.Fatalf("directories of runs: %v", runs)
	}
	if fi, _ := os.Stat(runs[0]); fi.Mode().Perm() != 0o700 {
		t.Fatalf("directory of the run: %v", fi.Mode())
	}
	for _, s := range []string{"host.sock", "plugin.sock", "net.sock"} {
		fi, err := os.Stat(filepath.Join(runs[0], s))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", s, err, fi.Mode())
		}
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("directory: %v", fi.Mode())
	}
	// another process (this test) cannot use the host's socket: the kernel
	// says it is not the plugin
	conn, err := grpc.NewClient("unix://"+filepath.Join(runs[0], "host.sock"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	_, err = pluginv1.NewHostClient(conn).Hello(ctx, &pluginv1.HelloRequest{StartSecret: "x"})
	cancel()
	_ = conn.Close()
	if status.Code(err) != codes.Unavailable { // closed by the host before any call reached it
		t.Fatalf("another process reached the host's socket: %v", err)
	}
	// the plugin's socket refuses calls without the session
	pc, err := grpc.NewClient("unix://"+filepath.Join(runs[0], "plugin.sock"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	_, err = pluginv1.NewPluginClient(pc).Ping(ctx, &pluginv1.PingRequest{})
	cancel()
	_ = pc.Close()
	if err == nil || !strings.Contains(err.Error(), "session") {
		t.Fatalf("a call without the session: %v", err)
	}

	p.Stop()
	if st := p.Status(); st.State != StateStopped {
		t.Fatalf("after Stop: %+v", st)
	}
	deadline := time.Now().Add(5 * time.Second)
	for alive(st.PID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if alive(st.PID) {
		t.Fatal("the process lives on after Stop")
	}
}

// TestRefusedPlugins: a program that is not the installed plugin, or that
// breaks the handshake, is switched off at once with the reason.
func TestRefusedPlugins(t *testing.T) {
	for mode, reason := range map[string]string{
		"wrongsecret":   "wrong start secret",
		"wrongid":       `"test.other", not "test.bad"`,
		"wrongmanifest": "another manifest",
	} {
		t.Run(mode, func(t *testing.T) {
			bin, sum := badPlugin(t, mode)
			p, err := Start(Spec{Sandbox: sandbox(), ID: "test.bad", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"), Limits: fast()}, nil)
			if err != nil {
				t.Fatal(err)
			}
			st := waitState(t, p, StateDisabled)
			if !strings.Contains(st.Reason, reason) || st.Crashes != 0 {
				t.Fatalf("reason: %+v", st)
			}
			p.Stop()
		})
	}
	// the right program, but another version installed
	bin, sum := badPlugin(t, "good")
	p, err := Start(Spec{Sandbox: sandbox(), ID: "test.bad", Version: "2.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"), Limits: fast()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st := waitState(t, p, StateDisabled); !strings.Contains(st.Reason, `version "1.0.0", installed is "2.0.0"`) {
		t.Fatalf("version: %+v", st)
	}
	p.Stop()
}

// TestCrashingPlugins: a plugin that crashes, hangs, does not start or does
// not answer the handshake is restarted with growing waits and switched
// off after too many crashes; the last lines it wrote are kept.
func TestCrashingPlugins(t *testing.T) {
	for mode, reason := range map[string]string{
		"crash":   "the process ended",
		"hang":    "no sign of life",
		"nostart": "cannot start",
		"silent":  "no handshake in time",
	} {
		t.Run(mode, func(t *testing.T) {
			bin, sum := badPlugin(t, mode)
			lim := fast()
			if mode == "silent" {
				lim.StartTimeout = 300 * time.Millisecond
			}
			p, err := Start(Spec{Sandbox: sandbox(), ID: "test.bad", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"), Limits: lim}, nil)
			if err != nil {
				t.Fatal(err)
			}
			st := waitState(t, p, StateDisabled)
			if st.Crashes != lim.MaxCrashes || !strings.Contains(st.Reason, "switched off after 3 crashes") || !strings.Contains(st.Reason, reason) {
				t.Fatalf("switched off: %+v", st)
			}
			p.Stop()
		})
	}
}

// TestRestartAfterKill: a plugin killed from outside comes back.
func TestRestartAfterKill(t *testing.T) {
	bin, sum := helloPlugin(t)
	p, err := Start(Spec{Sandbox: sandbox(), ID: "example.hello", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"), Limits: fast()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	first := waitState(t, p, StateRunning)
	if err := syscall.Kill(first.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		st := p.Status()
		if st.State == StateRunning && st.PID != first.PID && st.Crashes == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not restarted: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestSocketRoom: a plugin directory too long for the sockets of a run is
// refused with the cause and the remedy, not with "invalid argument" from
// bind; the longest directory that still fits works.
func TestSocketRoom(t *testing.T) {
	base := t.TempDir()
	fits := filepath.Join(base, "p")
	if pad := maxSocketPath - len(longestRunSocket(fits)); pad > 0 {
		fits = filepath.Join(base, strings.Repeat("d", pad)+"p")
	}
	if len(longestRunSocket(fits)) != maxSocketPath {
		t.Skipf("the temporary directory %s is already too long", base)
	}
	bin, sum := helloPlugin(t)
	ok, err := Start(Spec{Sandbox: sandbox(), ID: "example.hello", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: fits, Limits: fast()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, ok, StateRunning)
	ok.Stop()
	long := filepath.Join(base, strings.Repeat("d", len(fits)-len(base))+"px")
	p, err := Start(Spec{Sandbox: sandbox(), ID: "example.hello", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: long, Limits: fast()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	st := waitState(t, p, StateDisabled)
	if !strings.Contains(st.Reason, "too long for the plugin's sockets") || !strings.Contains(st.Reason, "storage.path") {
		t.Fatalf("reason: %+v", st)
	}
	p.Stop()
}
