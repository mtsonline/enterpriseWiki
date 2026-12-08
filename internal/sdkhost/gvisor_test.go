//go:build linux

package sdkhost

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGVisorOnlyWhereReal: gVisor without Landlock is accepted only where
// the process really runs under gVisor; a claim alone starts nothing.
func TestGVisorOnlyWhereReal(t *testing.T) {
	if InGVisor() {
		t.Skip("this test runs under gVisor")
	}
	if _, err := (LocalSpawner{}).Sandbox(Sandbox{Launcher: "/bin/ewiki", GVisor: true}); err == nil {
		t.Fatal("gVisor accepted outside gVisor")
	}
	bin, sum := badPlugin(t, "good")
	spec := Spec{ID: "test.bad", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: filepath.Join(t.TempDir(), "p"),
		Limits: fast(), Sandbox: Sandbox{Launcher: sandbox().Launcher, GVisor: true}}
	if _, err := Start(spec, nil); err == nil {
		t.Fatal("a plugin started under a claimed gVisor")
	}
	// the launcher itself refuses the claim as well (run as its own process:
	// it sets limits on itself before it checks)
	out, err := exec.Command(sandbox().Launcher, SandboxArg, t.TempDir(), bin, "64", "0", "0", "gvisor").CombinedOutput() // #nosec G204 -- the test program
	if err == nil || !strings.Contains(string(out), "not running under gVisor") {
		t.Fatalf("the launcher accepted a claimed gVisor: %v %s", err, out)
	}
}

// TestGVisorKernel: only gVisor's own kernel counts, not a look-alike.
func TestGVisorKernel(t *testing.T) {
	for _, release := range []string{"4.19.0-gvisor", "4.4.0"} {
		if !gvisorKernel(release, "#1 SMP Sun Jan 10 15:06:54 PST 2016") {
			t.Fatalf("gVisor's kernel %s not recognised", release)
		}
	}
	for _, k := range [][2]string{{"4.4.0", "#1 SMP"}, {"4.19.0-gvisor", "#1 SMP PREEMPT_DYNAMIC Debian"}, {"6.12.0", "#1 SMP Sun Jan 10 15:06:54 PST 2016"}, {"", ""}} {
		if gvisorKernel(k[0], k[1]) {
			t.Fatalf("taken for gVisor: %v", k)
		}
	}
}
