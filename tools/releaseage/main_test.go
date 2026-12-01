package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeLock(t *testing.T, pkgs map[string]map[string]any) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"packages": pkgs})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "package-lock.json")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func entry(name, version string) map[string]any {
	return map[string]any{"version": version, "resolved": registry + name + "/-/x-" + version + ".tgz"}
}

func TestChangedVersions(t *testing.T) {
	older, err := versions(writeLock(t, map[string]map[string]any{
		"":                              {"name": "web"},
		"node_modules/a":                entry("a", "1.0.0"),
		"node_modules/@s/b":             entry("@s/b", "2.0.0"),
		"node_modules/a/node_modules/c": entry("c", "1.0.0"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	newer, err := versions(writeLock(t, map[string]map[string]any{
		"":                              {"name": "web"},
		"node_modules/a":                entry("a", "1.0.0"),    // unchanged
		"node_modules/@s/b":             entry("@s/b", "2.1.0"), // updated, scoped
		"node_modules/d":                entry("d", "0.1.0"),    // new
		"node_modules/x/node_modules/c": entry("c", "1.0.0"),    // moved, same version
		"node_modules/l":                {"link": true, "version": "9.9.9"},
		"node_modules/g":                {"version": "1.0.0", "resolved": "git+https://example.com/g.git"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	got := changed(older, newer)
	if len(got) != 2 || got[0] != (pkg{"@s/b", "2.1.0"}) || got[1] != (pkg{"d", "0.1.0"}) {
		t.Fatalf("changed: %+v", got)
	}
}

func TestCheckAge(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/@s%2Fb":
			_ = json.NewEncoder(w).Encode(map[string]any{"time": map[string]string{"2.1.0": now.Add(-30 * time.Hour).Format(time.RFC3339)}})
		case "/d":
			_ = json.NewEncoder(w).Encode(map[string]any{"time": map[string]string{"0.1.0": now.Add(-100 * time.Hour).Format(time.RFC3339)}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	adv := advisoryServer(t, nil)
	problems, fixes := check(srv.URL+"/", adv, []pkg{{"@s/b", "2.1.0"}, {"d", "0.1.0"}, {"gone", "1.0.0"}, {"d", "9.9.9"}}, 72*time.Hour, now)
	if len(problems) != 3 || len(fixes) != 0 || !strings.Contains(problems[0], "@s/b@2.1.0 was published 30h0m0s ago") ||
		!strings.Contains(problems[1], "gone") || !strings.Contains(problems[2], "d@9.9.9: no publication time") {
		t.Fatalf("problems: %q, fixes %q", problems, fixes)
	}
}

// advisoryServer answers like the GitHub Advisory Database with the given
// advisories for every package.
func advisoryServer(t *testing.T, list []map[string]any) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ecosystem") != "npm" || r.URL.Query().Get("affects") == "" {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		var out []map[string]any
		for _, a := range list {
			if a["pkg"] == r.URL.Query().Get("affects") {
				out = append(out, a)
			}
		}
		if out == nil {
			out = []map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func advisory(name, fixed string, withdrawn bool) map[string]any {
	a := map[string]any{"pkg": name, "vulnerabilities": []map[string]any{{
		"package": map[string]string{"ecosystem": "npm", "name": name}, "first_patched_version": fixed}}}
	if withdrawn {
		a["withdrawn_at"] = "2026-11-01T00:00:00Z"
	}
	return a
}

// TestSecurityFix: a young version passes only as the first patched version
// of a known, not withdrawn advisory of the same package.
func TestSecurityFix(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"time": map[string]string{
			"1.0.1": now.Add(-5 * time.Hour).Format(time.RFC3339), "1.0.2": now.Add(-2 * time.Hour).Format(time.RFC3339)}})
	}))
	defer reg.Close()
	adv := advisoryServer(t, []map[string]any{
		advisory("fixed", "1.0.1", false),
		advisory("withdrawn", "1.0.1", true),
		advisory("other", "1.0.1", false),
	})
	problems, fixes := check(reg.URL+"/", adv, []pkg{{"fixed", "1.0.1"}, {"fixed", "1.0.2"}, {"withdrawn", "1.0.1"}, {"plain", "1.0.1"}}, 72*time.Hour, now)
	if len(fixes) != 1 || !strings.Contains(fixes[0], "fixed@1.0.1") {
		t.Fatalf("fixes: %q", fixes)
	}
	if len(problems) != 3 || !strings.Contains(problems[0], "fixed@1.0.2") || !strings.Contains(problems[1], "withdrawn@1.0.1") || !strings.Contains(problems[2], "plain@1.0.1") {
		t.Fatalf("problems: %q", problems)
	}
	// the database cannot be read: refused, not let pass
	problems, fixes = check(reg.URL+"/", "http://127.0.0.1:9", []pkg{{"fixed", "1.0.1"}}, 72*time.Hour, now)
	if len(problems) != 1 || len(fixes) != 0 || !strings.Contains(problems[0], "advisories could not be read") {
		t.Fatalf("unreadable database: %q %q", problems, fixes)
	}
}

// TestRealRegistry asks the real npm registry (as the CI does).
func TestRealRegistry(t *testing.T) {
	if testing.Short() {
		t.Skip("needs the npm registry")
	}
	old := []pkg{{"left-pad", "1.3.0"}} // published 2018
	if p, _ := check(registry, advisories, old, 72*time.Hour, time.Now()); len(p) != 0 {
		t.Fatalf("old version refused: %q", p)
	}
	if p, _ := check(registry, advisories, old, 100*365*24*time.Hour, time.Now()); len(p) != 1 {
		t.Fatalf("too young version accepted: %q", p)
	}
	// a real security fix (GHSA-c2qf-rxjj-qqgw, semver 7.5.2) passes as one, even when "too young";
	// the CI always asks the real database, elsewhere a network that blocks it skips this part
	fix := []pkg{{"semver", "7.5.2"}}
	p, f := check(registry, advisories, fix, 100*365*24*time.Hour, time.Now())
	if len(p) == 1 && strings.Contains(p[0], "HTTP 403") && os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("the GitHub Advisory Database is not reachable from here")
	}
	if len(p) != 0 || len(f) != 1 {
		t.Fatalf("security fix: problems %q, fixes %q", p, f)
	}
}
