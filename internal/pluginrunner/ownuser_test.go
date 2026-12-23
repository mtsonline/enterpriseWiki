//go:build linux

package pluginrunner

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mtsonline/enterprisewiki/internal/sdkfiles"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

// TestRunnerOwnUsers: with a range of user ids, each plugin runs as a
// user of its own, reached through the access lists of the wiki: the
// example plugin starts and runs, keeps its id across a new runner, and
// its user cannot enter another plugin's directory. Needs root (to change
// users) and Landlock.
func TestRunnerOwnUsers(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("changing users needs root")
	}
	if sdkhost.LandlockABI() < 1 {
		t.Skip("the kernel offers no Landlock")
	}
	base := t.TempDir()
	// plugins of their own users pass through the directories above theirs
	for d := base; d != "/" && d != os.TempDir(); d = filepath.Dir(d) {
		if err := os.Chmod(d, 0o711); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// the launcher where every plugin's user reaches it (the test binary
	// lies in a private build directory)
	launcher := filepath.Join(base, "launcher")
	copyFile(t, self, launcher, 0o755)
	rng := UIDRange{First: 230000, Last: 230009}
	cfg := Config{Socket: filepath.Join(base, "runner.sock"), Secret: []byte(strings.Repeat("s", 32)),
		Programs: filepath.Join(base, "programs"), Data: filepath.Join(base, "data"), WikiUID: os.Getuid(), Launcher: launcher,
		PluginUIDs: &rng, UIDState: filepath.Join(base, "uids.json")}
	for _, d := range []string{cfg.Programs, cfg.Data} {
		if err := os.MkdirAll(d, 0o711); err != nil {
			t.Fatal(err)
		}
	}
	program, sum := hello(t, cfg.Programs)
	c := startRunner(t, cfg)

	u, err := c.PluginUser("example.hello")
	if err != nil || u == nil || !rng.Contains(u.UID) {
		t.Fatalf("user of the plugin: %+v %v", u, err)
	}
	lim := sdkhost.DefaultLimits()
	lim.PingInterval, lim.PingTimeout = 100*time.Millisecond, time.Second
	dir := filepath.Join(cfg.Data, "example.hello")
	// files from before the plugin had a user of its own: the runner's
	// (here root's), readable only by it; they are handed over at the start
	old := map[string]string{"top.txt": "kept", "sub/deep/a.txt": "kept too"}
	for name, content := range old {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := sdkhost.Start(sdkhost.Spec{ID: "example.hello", Version: "1.0.0", Binary: program, ManifestSHA256: sum,
		Dir: dir, Limits: lim, Spawner: c, Sandbox: sdkhost.Sandbox{Launcher: launcher}}, slog.New(slog.DiscardHandler))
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
	if st := p.Status(); st.State != sdkhost.StateRunning || !st.OwnUser || st.UID != u.UID {
		t.Fatalf("state %+v", st)
	}
	for name, content := range old {
		full := filepath.Join(dir, name)
		got, err := os.ReadFile(full)
		st, serr := os.Stat(full)
		if err != nil || serr != nil || string(got) != content || int(st.Sys().(*syscall.Stat_t).Uid) != u.UID {
			t.Fatalf("%s after the hand-over: %q %v %v", name, got, err, serr)
		}
	}
	for _, gone := range []string{".handover", ".handover-new"} {
		if _, err := os.Lstat(filepath.Join(dir, gone)); err == nil {
			t.Fatalf("%s is left", gone)
		}
	}
	// no backup while the plugin runs: its files would change
	if _, err := c.Files(context.Background(), "example.hello", io.Discard); err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("files of a running plugin: %v", err)
	}
	p.Stop()

	// a file only the plugin's user may read: the runner backs it up and
	// deletes it as that user
	write := exec.Command("/bin/sh", "-c", "umask 077; mkdir -p sub && echo secret-of-the-plugin > sub/f.txt")
	write.Dir = dir
	write.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(u.UID), Gid: uint32(u.UID), Groups: []uint32{}}}
	if out, err := write.CombinedOutput(); err != nil {
		t.Fatalf("writing as the plugin: %v %s", err, out)
	}
	var tarred bytes.Buffer
	if found, err := c.Files(context.Background(), "example.hello", &tarred); err != nil || !found {
		t.Fatalf("files: %v %v", found, err)
	}
	if names := tarNames(t, tarred.Bytes()); !slices.Contains(names, "sub/f.txt") {
		t.Fatalf("the backup holds %v", names)
	}
	// the helper is the plugin's user, not root: what that user may not
	// touch stays
	locked := filepath.Join(dir, "locked")
	if err := os.MkdirAll(filepath.Join(locked, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setxattr(locked, "system.posix_acl_access", []byte{2, 0, 0, 0, 1, 0, 7, 0, 255, 255, 255, 255, 4, 0, 0, 0, 255, 255, 255, 255, 32, 0, 0, 0, 255, 255, 255, 255}, 0); err != nil {
		t.Fatal(err)
	}
	if err := c.EmptyFiles(context.Background(), "example.hello"); err == nil {
		t.Fatal("the helper removed a folder only root may change")
	}
	if err := os.RemoveAll(locked); err != nil {
		t.Fatal(err)
	}
	if err := c.EmptyFiles(context.Background(), "example.hello"); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("after emptying: %v %v", entries, err)
	}
	if found, err := c.Files(context.Background(), "example.none", io.Discard); found || err != nil {
		t.Fatalf("a plugin without files: %v %v", found, err)
	}

	// another plugin's user gets nothing of this plugin's directory
	other, err := c.PluginUser("example.other")
	if err != nil || other == nil || other.UID == u.UID {
		t.Fatalf("user of another plugin: %+v %v", other, err)
	}
	cmd := exec.Command("/bin/ls", dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(other.UID), Gid: uint32(other.UID), Groups: []uint32{}}}
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("another plugin's user listed the directory: %s", out)
	}
	// the plugin's own user may
	cmd = exec.Command("/bin/ls", dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(u.UID), Gid: uint32(u.UID), Groups: []uint32{}}}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the plugin's user: %v %s", err, out)
	}

	// a new runner with the same state keeps the ids
	cfg2 := cfg
	cfg2.Socket = filepath.Join(base, "runner2.sock")
	c2 := startRunner(t, cfg2)
	if again, err := c2.PluginUser("example.hello"); err != nil || again.UID != u.UID {
		t.Fatalf("after a restart: %+v %v", again, err)
	}
}

// startRunner serves cfg until the test ends.
func startRunner(t *testing.T, cfg Config) *Client {
	t.Helper()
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
			return c
		} else if i > 100 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func copyFile(t *testing.T, from, to string, mode os.FileMode) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// tarNames lists the entries of a tar stream.
func tarNames(t *testing.T, b []byte) []string {
	t.Helper()
	var names []string
	tr := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
}

// TestRunnerFiles: without users of their own the runner backs up and
// deletes a plugin's files as its own user; links are neither followed
// nor kept, and only plugin ids are accepted.
func TestRunnerFiles(t *testing.T) {
	c, cfg := runner(t)
	dir := filepath.Join(cfg.Data, "example.files")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "a.txt"), []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("not the plugin's"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if found, err := c.Files(context.Background(), "example.files", &b); err != nil || !found {
		t.Fatalf("files: %v %v", found, err)
	}
	if names := tarNames(t, b.Bytes()); !slices.Equal(names, []string{"sub", "sub/a.txt"}) {
		t.Fatalf("the backup holds %v", names)
	}
	if _, err := c.Files(context.Background(), "../x", io.Discard); err == nil {
		t.Fatal("a path was accepted as plugin id")
	}
	if err := c.EmptyFiles(context.Background(), "example.files"); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("after emptying: %v", entries)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("the link's target: %v", err)
	}
}

// TestHandOverSteps: the steps of the hand-over keep every file whatever
// step a crash stops at: an unfinished copy is thrown away, the old files
// go only once the copy is complete, and placing never overwrites.
func TestHandOverSteps(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{"a.txt": "A", "sub/b.txt": "BB"}
	for name, content := range files {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "run-123"), 0o700); err != nil {
		t.Fatal(err)
	}
	// an unfinished copy of an earlier start
	if err := os.MkdirAll(filepath.Join(dir, handoverNew, "half"), 0o700); err != nil {
		t.Fatal(err)
	}
	pick := oldEntry(os.Getuid() + 1) // all of this test's files count as the old owner's
	var b bytes.Buffer
	if _, err := sdkfiles.TarSome(dir, &b, pick); err != nil {
		t.Fatal(err)
	}
	if names := tarNames(t, b.Bytes()); slices.Contains(names, "run-123") || slices.Contains(names, handoverNew+"/half") {
		t.Fatalf("the copy holds %v", names)
	}
	if err := receive(dir, &b); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, handoverNew)); err == nil {
		t.Fatal("the unfinished copy is left")
	}
	// a truncated copy never becomes .handover
	if err := receive(t.TempDir(), bytes.NewReader([]byte("not a tar"))); err == nil {
		t.Fatal("a broken copy was taken")
	}
	if err := sdkfiles.RemoveSome(dir, pick); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); err == nil {
		t.Fatal("an old file is left")
	}
	if _, err := os.Stat(filepath.Join(dir, "run-123")); err != nil {
		t.Fatal("a run of the wiki was removed")
	}
	// placing never overwrites what is there
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := place(dir); err == nil {
		t.Fatal("placing overwrote a file")
	}
	if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := place(dir); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != content {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, handover)); err == nil {
		t.Fatal(".handover is left")
	}
}

// TestDropTo: the runner started as root (a container) becomes its own
// user at once and keeps only the right to start plugins as their users.
// Needs root; the program is built without cgo, as the shipped one.
func TestDropTo(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	base := t.TempDir()
	if err := os.Chmod(base, 0o711); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(base, "runnerdrop")
	build := exec.Command("go", "build", "-o", program, "./tests/runnerdrop")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	secret := filepath.Join(base, "root-only")
	if err := os.WriteFile(secret, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(program, "240000:240000", secret).CombinedOutput()
	if err != nil || string(out) != "ok 240001\n" {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := exec.Command(program, "0:0", secret).CombinedOutput(); err == nil {
		t.Fatalf("root as the runner's user: %s", out)
	}
}
