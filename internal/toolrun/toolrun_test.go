package toolrun

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain: started with Arg, the test program is the launcher, as the
// wiki's program is.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == Arg {
		os.Exit(Main(os.Args[2:]))
	}
	Enable()
	os.Exit(m.Run())
}

// TestLimitsHold: the tool runs with the kernel's limits: address space,
// CPU time, file size and no core dumps.
func TestLimitsHold(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limits exist on Linux only")
	}
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Skip("no cat")
	}
	lim := Limits{Memory: 300 << 20, CPUSeconds: 7, FileBytes: 4096, Output: 1 << 20, Timeout: 10 * time.Second}
	out, err := Output(context.Background(), lim, false, cat, "/proc/self/limits")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"Max address space":  "314572800",
		"Max cpu time":       "7",
		"Max file size":      "4096",
		"Max core file size": "0",
	} {
		m := regexp.MustCompile(name + `\s+(\S+)\s+(\S+)`).FindStringSubmatch(string(out))
		if m == nil || m[1] != want || m[2] != want {
			t.Errorf("%s: %v, want %s", name, m, want)
		}
	}
}

// TestOutputLimit: more output than allowed stops the tool; cut off, or
// refused.
func TestOutputLimit(t *testing.T) {
	head, err := exec.LookPath("head")
	if err != nil {
		t.Skip("no head")
	}
	lim := Limits{Memory: 300 << 20, CPUSeconds: 10, FileBytes: 4096, Output: 1000, Timeout: 10 * time.Second}
	out, err := Output(context.Background(), lim, true, head, "-c", "10000000", "/dev/zero")
	if err != nil || len(out) != 1000 {
		t.Fatalf("cut off: %d bytes, %v", len(out), err)
	}
	if _, err := Output(context.Background(), lim, false, head, "-c", "10000000", "/dev/zero"); !errors.Is(err, ErrTooMuch) {
		t.Fatalf("refused: %v", err)
	}
	// the time limit
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	lim.Timeout = 200 * time.Millisecond
	start := time.Now()
	if _, err := Output(context.Background(), lim, false, sleep, "10"); err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("time limit: %v after %v", err, time.Since(start))
	}
}

// TestLauncherRefuses: the launcher takes only absolute tools and
// positive limits.
func TestLauncherRefuses(t *testing.T) {
	for _, args := range [][]string{
		{"1", "1", "1", "cat"},
		{"0", "1", "1", "/bin/cat"},
		{"x", "1", "1", "/bin/cat"},
		{"1", "1"},
	} {
		if code := Main(args); code != 3 {
			t.Errorf("%s: %d", strings.Join(args, " "), code)
		}
	}
}
