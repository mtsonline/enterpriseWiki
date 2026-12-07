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
	p, err := Start(Spec{Sandbox: sandbox(), ID: "test.bad", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: dir, Limits: fast()}, nil)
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
		if e := probe(op, target); !strings.Contains(e, "permission denied") && !strings.Contains(e, "operation not permitted") {
			t.Fatalf("%s %s must be refused, got %q", op, target, e)
		}
	}

	allowed("write", filepath.Join(dir, "own"))
	allowed("read", filepath.Join(dir, "own"))
	allowed("exec", "/bin/true")
	denied("read", secret)
	denied("write", filepath.Join(base, "planted"))
	denied("read", fmt.Sprintf("/proc/%d/environ", os.Getpid()))
	if abi >= 4 {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer lis.Close()
		denied("connect", lis.Addr().String())
	}
	if abi >= 6 {
		denied("signal", strconv.Itoa(os.Getpid()))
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
