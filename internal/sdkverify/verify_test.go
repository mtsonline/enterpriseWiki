package sdkverify

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	_ "github.com/mtsonline/enterprisewiki/plugins/all" // the compiled-in plugins, as in the program (local sign-in)
)

func TestMain(m *testing.M) {
	// the test program is also the sandbox launcher, like the wiki's
	if len(os.Args) > 1 && os.Args[1] == sdkhost.SandboxArg {
		os.Exit(sdkhost.SandboxMain(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// packagePlugin builds the SDK's example plugin example.package and
// writes its manifest, changed by change.
func packagePlugin(t *testing.T, change func(string) string) (program, manifest string) {
	t.Helper()
	return packagePluginCode(t, change, nil)
}

// packagePluginCode is packagePlugin with a changed program too (changeMain
// nil keeps it).
func packagePluginCode(t *testing.T, change, changeMain func(string) string) (program, manifest string) {
	t.Helper()
	dir := t.TempDir()
	orig, err := filepath.Abs("../../sdk/examples/package/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := os.ReadFile(orig)
	if err != nil {
		t.Fatal(err)
	}
	manifest = filepath.Join(dir, "plugin.yaml")
	if err := os.WriteFile(manifest, []byte(change(string(m))), 0o600); err != nil {
		t.Fatal(err)
	}
	// the program carries the sum of its manifest: built with the changed one
	overlay := filepath.Join(dir, "overlay.json")
	replace := map[string]string{orig: manifest}
	if changeMain != nil {
		origMain := filepath.Join(filepath.Dir(orig), "main.go")
		src, err := os.ReadFile(origMain)
		if err != nil {
			t.Fatal(err)
		}
		changed := filepath.Join(dir, "main.go")
		if err := os.WriteFile(changed, []byte(changeMain(string(src))), 0o600); err != nil {
			t.Fatal(err)
		}
		replace[origMain] = changed
	}
	b, _ := json.Marshal(map[string]any{"Replace": replace})
	if err := os.WriteFile(overlay, b, 0o600); err != nil {
		t.Fatal(err)
	}
	program = filepath.Join(dir, "example.package")
	cmd := exec.Command("go", "build", "-overlay", overlay, "-o", program, "./examples/package")
	cmd.Dir = "../../sdk"
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return program, manifest
}

// TestVerify: the example plugin passes; an action without an example, an
// answer that is not what the example expects, and an example that needs
// another system are reported as such. The databases of the check are
// gone afterwards.
func TestVerify(t *testing.T) {
	url := os.Getenv("EWIKI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("EWIKI_TEST_DATABASE_URL not set")
	}
	if sdkhost.LandlockABI() < 1 {
		t.Skip("the kernel offers no Landlock")
	}
	before := checkDatabases(t, url)
	log := slog.New(slog.DiscardHandler)
	runCode := func(change, changeMain func(string) string) *Result {
		t.Helper()
		program, manifest := packagePluginCode(t, change, changeMain)
		res, err := Run(context.Background(), Input{DatabaseURL: url, PluginID: "example.package", Program: program, Manifest: manifest}, log)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	run := func(change func(string) string) *Result { t.Helper(); return runCode(change, nil) }
	same := func(s string) string { return s }
	res := run(same)
	if !res.Passed || len(res.Checks) != 2 {
		t.Fatalf("the example plugin: %+v", res)
	}
	for _, c := range res.Checks {
		if c.State != Passed || (c.Way != "api" && c.Way != "cli") {
			t.Fatalf("check %+v", c)
		}
	}

	wrong := run(func(s string) string { return strings.Replace(s, `{"installed": true}`, `{"installed": false}`, 1) })
	if wrong.Passed || wrong.Checks[0].State != Failed || !strings.Contains(wrong.Checks[0].Detail, "does not contain") {
		t.Fatalf("a wrong answer: %+v", wrong)
	}
	none := run(func(s string) string { return s[:strings.Index(s, "    examples:")] })
	if none.Passed || len(none.Checks) != 1 || none.Checks[0].Code != "no_example" {
		t.Fatalf("an action without example: %+v", none)
	}
	other := run(func(s string) string {
		return strings.Replace(s, "      - name: default\n", "      - name: default\n        requires: [ldap]\n", 1)
	})
	if !other.Passed || other.Checks[0].State != NotChecked {
		t.Fatalf("an example that needs another system: %+v", other)
	}

	// givens may be actions of the core (a category to work in)
	core := run(func(s string) string {
		return strings.Replace(s, "      - name: default\n", "      - name: default\n        given: [core.categories.create#default]\n", 1)
	})
	if !core.Passed {
		t.Fatalf("a given of the core: %+v", core)
	}
	unknown := run(func(s string) string {
		return strings.Replace(s, "      - name: default\n", "      - name: default\n        given: [example.none.create#default]\n", 1)
	})
	if unknown.Passed || !strings.Contains(unknown.Checks[0].Detail, "neither the plugin nor the core") {
		t.Fatalf("an unknown given: %+v", unknown)
	}

	// invalid inputs from the schemas: the host refuses them before the
	// plugin sees them (sdkplugins/route.go), even where the plugin itself
	// would fail with a server error
	query := func(s string) string {
		return strings.Replace(s, "    response:\n", "    query:\n      json: '{\"type\": \"object\", \"properties\": {\"n\": {\"type\": \"integer\"}}}'\n    response:\n", 1)
	}
	fails := func(s string) string {
		return strings.Replace(s, `w.Header().Set("Content-Type", "application/json")`,
			`if r.URL.Query().Get("n") == "x" { http.Error(w, "n", http.StatusInternalServerError); return }
		w.Header().Set("Content-Type", "application/json")`, 1)
	}
	shielded := runCode(query, fails)
	if !shielded.Passed || len(shielded.Checks) != 3 || shielded.Checks[2].Code != "invalid_input" || shielded.Checks[2].State != Passed || shielded.Checks[2].Detail != "1" {
		t.Fatalf("invalid inputs: %+v", shielded)
	}

	// no database of a check is left
	if after := checkDatabases(t, url); after != before {
		t.Fatalf("databases of checks are left: %d, before %d", after, before)
	}
}

// checkDatabases counts the databases of checks (only this package's
// tests make them, one after the other).
func checkDatabases(t *testing.T, url string) int {
	t.Helper()
	pool, err := db.Open(context.Background(), url, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_database WHERE datname LIKE 'ewiki\_verify\_%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestVerifyExamplePlugins: the example plugins of the SDK pass the check
// with the grants their tests confirm (tests/plugins/sdk-dev.sh), so they
// can be installed once the check is required.
func TestVerifyExamplePlugins(t *testing.T) {
	url := os.Getenv("EWIKI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("EWIKI_TEST_DATABASE_URL not set")
	}
	if sdkhost.LandlockABI() < 1 {
		t.Skip("the kernel offers no Landlock")
	}
	for id, grants := range map[string][]string{
		"hello": {"content.inspect", "workflow.run", "files.inspect", "audit.export", "analytics.read", "content.read", "media.read", "mail.inbound", "mail.sign"},
		"notes": {"audit.write", "notify.send", "mail.send", "content.read", "content.write", "users.read", "emails.read"},
	} {
		t.Run(id, func(t *testing.T) {
			program := filepath.Join(t.TempDir(), id)
			cmd := exec.Command("go", "build", "-o", program, "./examples/"+id)
			cmd.Dir = "../../sdk"
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("build: %v\n%s", err, out)
			}
			manifest, err := filepath.Abs("../../sdk/examples/" + id + "/plugin.yaml")
			if err != nil {
				t.Fatal(err)
			}
			res, err := Run(context.Background(), Input{DatabaseURL: url, PluginID: "example." + id, Program: program, Manifest: manifest, Grants: grants},
				slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range res.Checks {
				if c.State == Failed {
					t.Errorf("%s %s %s: %s %s", c.Action, c.Example, c.Way, c.Code, c.Detail)
				}
			}
			if !res.Passed {
				t.Fatal("did not pass")
			}
		})
	}
}
