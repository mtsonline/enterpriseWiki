//go:build linux

package sdkhost

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestSandbox: a real plugin process tries what Landlock must forbid. It
// may work in its own directory, but cannot read or write outside it, not
// read the wiki's process, not connect by TCP and not signal the wiki.
func TestSandbox(t *testing.T) {
	abi := LandlockABI()
	if abi < 1 {
		t.Skip("the kernel offers no Landlock")
	}
	bin, sum := badPlugin(t, "http")
	base := t.TempDir()
	secret := filepath.Join(base, "secret")
	if err := os.WriteFile(secret, []byte("wiki secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "p")
	lim := fast()
	lim.FileBytes = 1 << 20 // small enough to write one byte more in the test
	p, err := Start(Spec{Sandbox: sandbox(), ID: "test.bad", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: dir, Limits: lim}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	st := waitState(t, p, StateRunning)
	if st.Sandbox != fmt.Sprintf("landlock-%d", abi) {
		t.Fatalf("sandbox %q", st.Sandbox)
	}
	probe := func(op, target string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		if err := p.ForwardHTTP(rec, httptest.NewRequest("GET", "/x?op="+op+"&target="+target, nil),
			Call{Path: "probe", MaxBody: 1, MaxResponse: 1 << 16}); err != nil {
			t.Fatal(err)
		}
		var out struct{ Err string }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: %s", op, target, rec.Body)
		}
		return out.Err
	}
	allowed := func(op, target string) {
		t.Helper()
		if e := probe(op, target); e != "" {
			t.Fatalf("%s %s must work: %s", op, target, e)
		}
	}
	denied := func(op, target string) {
		t.Helper()
		if e := probe(op, target); !strings.Contains(e, "permission denied") && !strings.Contains(e, "operation not permitted") &&
			!strings.Contains(e, "address family not supported") {
			t.Fatalf("%s %s must be refused, got %q", op, target, e)
		}
	}

	allowed("write", filepath.Join(dir, "own"))
	allowed("read", filepath.Join(dir, "own"))
	allowed("exec", "/bin/true")
	denied("read", secret)
	denied("write", filepath.Join(base, "planted"))
	denied("read", fmt.Sprintf("/proc/%d/environ", os.Getpid()))
	// network and signals are locked on every kernel (seccomp), not only
	// where Landlock knows them (TCP from ABI 4, signals from ABI 6, UDP
	// not at all here)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lis.Close()
	denied("connect", lis.Addr().String())
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	denied("udp", udp.LocalAddr().String())
	denied("signal", strconv.Itoa(os.Getpid()))
	denied("group", "")
	denied("ptrace", strconv.Itoa(os.Getpid()))
	denied("uring", "")
	allowed("selfsignal", "")

	// the resource limits, set by the launcher before the plugin runs:
	// open files, memory, file size, processes, no core dumps, a lower
	// priority (nice 10, the kernel reports 20-10); none can be raised
	want := fmt.Sprintf("nofile=%d/%d data=%d/%d fsize=%d/%d core=0/0 nproc=%d/%d nice=0/0 prio=10 gomemlimit=%d", lim.OpenFiles, lim.OpenFiles,
		lim.MemoryBytes, lim.MemoryBytes, lim.FileBytes, lim.FileBytes, lim.Processes, lim.Processes, lim.MemoryBytes/10*9)
	if got := probe("limits", ""); got != want {
		t.Fatalf("limits %q, want %q", got, want)
	}
	denied("raise", "")
	if os.Geteuid() != 0 {
		// root may raise its priority whatever RLIMIT_NICE says
		denied("unnice", "")
	}
	if e := probe("bigfile", strconv.FormatUint(lim.FileBytes, 10)); !strings.Contains(e, "file too large") {
		t.Fatalf("a file over the limit: %q", e)
	}
}

// TestSandboxRequired: without a launcher the host refuses to start a
// plugin; only an explicit Off starts it unconfined, and says so.
func TestSandboxRequired(t *testing.T) {
	bin, sum := badPlugin(t, "good")
	spec := Spec{ID: "test.bad", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"), Limits: fast()}
	if _, err := Start(spec, nil); err == nil {
		t.Fatal("a plugin started without a sandbox")
	}
	spec.Sandbox.Off = true
	p, err := Start(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if st := waitState(t, p, StateRunning); st.Sandbox != "off" {
		t.Fatalf("sandbox %q", st.Sandbox)
	}
}
