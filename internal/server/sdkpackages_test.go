package server_test

// Reading the packages of SDK plugins before installing them (sdk/pkg).

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/internal/version"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// inspectManifest is the manifest of the packages of these tests.
const inspectManifest = `manifest_version: "1"
id: acme.inspect
version: 2.1.0
name: {text: {en: Inspect, de: Prüfen}}
license: Apache-2.0
sdk: ">=1.0"
database: true
grants:
  - key: audit.write
    reason: {text: {en: Records its changes, de: Protokolliert seine Änderungen}}
`

// packageOf packs the files (path → content) as ewiki-plugin pack does.
func packageOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	dir := t.TempDir()
	for p, content := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := pkg.PackDir(dir, &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// inspect sends a package as the interface does; field "" sends the raw
// bytes instead of a form.
func (c *client) inspect(t *testing.T, field string, data []byte) (int, map[string]any) {
	t.Helper()
	body, ctype := io.Reader(bytes.NewReader(data)), "application/octet-stream"
	if field != "" {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile(field, "p.ewp")
		_, _ = fw.Write(data)
		_ = mw.Close()
		body, ctype = &buf, mw.FormDataContentType()
	}
	req, _ := http.NewRequest("POST", c.e.srv.URL+"/api/v1/admin/plugins/sdk/package/inspect", body)
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("X-Requested-With", "ewiki")
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	b, _ := io.ReadAll(res.Body)
	_ = json.Unmarshal(b, &out)
	return res.StatusCode, out
}

// TestSDKPackageInspect reads packages as the wiki will before installing
// them: what it shows, and what it refuses.
func TestSDKPackageInspect(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	good := map[string]string{"plugin.yaml": inspectManifest, "bin/linux-amd64/acme.inspect": "\x7fELF", "migrations/0001_a.sql": "CREATE TABLE a (id int);"}

	code, v := admin.inspect(t, "package", packageOf(t, good))
	if code != 200 || v["id"] != "acme.inspect" || v["version"] != "2.1.0" || v["signature"].(map[string]any)["level"] != "unsigned" {
		t.Fatalf("inspect: %d %v", code, v)
	}
	if d, ok := v["description"].(map[string]any); !ok || len(d) != 0 {
		t.Fatalf("description %v", v["description"])
	}
	if g, _ := v["grants"].([]any); len(g) != 1 || g[0].(map[string]any)["key"] != "audit.write" {
		t.Fatalf("grants %v", v["grants"])
	}
	if p, _ := v["programs"].(map[string]any); p["amd64"] != "acme.inspect" {
		t.Fatalf("programs %v", v["programs"])
	}
	files, _ := v["files"].([]any)
	if len(files) != 4 || files[0].(map[string]any)["path"] != pkg.ManifestSums {
		t.Fatalf("files %v", files)
	}
	for _, f := range files[1:] {
		if s, _ := f.(map[string]any)["sha256"].(string); len(s) != 64 {
			t.Fatalf("file without its sum: %v", f)
		}
	}

	// a program not named after the plugin of the manifest
	bad := map[string]string{"plugin.yaml": inspectManifest, "bin/linux-amd64/acme.other": "\x7fELF"}
	if code, v := admin.inspect(t, "package", packageOf(t, bad)); code != 400 || !strings.Contains(v["error"].(map[string]any)["message"].(string), "acme.other") {
		t.Fatalf("a program of another plugin: %d %v", code, v)
	}
	// a manifest the SDK refuses
	if code, _ := admin.inspect(t, "package", packageOf(t, map[string]string{"plugin.yaml": "id: acme.inspect\n", "bin/linux-amd64/acme.inspect": "\x7fELF"})); code != 400 {
		t.Fatalf("an invalid manifest: %d", code)
	}
	// a capability this wiki does not offer is refused before any consent
	needs := map[string]string{"plugin.yaml": strings.Replace(inspectManifest, "sdk: \">=1.0\"", "sdk: \">=1.0\"\nrequires: [kv@1]", 1),
		"bin/linux-amd64/acme.inspect": "\x7fELF", "migrations/0001_a.sql": "CREATE TABLE a (id int);"}
	if needs["plugin.yaml"] == inspectManifest {
		t.Fatal("the test manifest has no sdk line")
	}
	if code, v := admin.inspect(t, "package", packageOf(t, needs)); code != 400 || !strings.Contains(fmt.Sprint(v), "kv@1") {
		t.Fatalf("a missing capability: %d %v", code, v)
	}
	// texts the manifest names must be in the package, and none it does not name
	texts := strings.Replace(inspectManifest, "sdk: \">=1.0\"", "sdk: \">=1.0\"\nlanguages:\n  - {language: en, file: locales/en.json}", 1)
	for name, files := range map[string]map[string]string{
		"named, missing": {"plugin.yaml": texts},
		"not named":      {"plugin.yaml": inspectManifest, "locales/fr.json": `{}`},
	} {
		files["bin/linux-amd64/acme.inspect"] = "\x7fELF"
		files["migrations/0001_a.sql"] = "CREATE TABLE a (id int);"
		if code, v := admin.inspect(t, "package", packageOf(t, files)); code != 400 || !strings.Contains(fmt.Sprint(v), "locales/") {
			t.Fatalf("texts %s: %d %v", name, code, v)
		}
	}
	withTexts := map[string]string{"plugin.yaml": texts, "locales/en.json": `{"acme.inspect.hi": "Hi"}`,
		"bin/linux-amd64/acme.inspect": "\x7fELF", "migrations/0001_a.sql": "CREATE TABLE a (id int);"}
	if code, v := admin.inspect(t, "package", packageOf(t, withTexts)); code != 200 {
		t.Fatalf("a package with its texts: %d %v", code, v)
	}
	// only as the field "package" of a form, never as raw bytes
	if code, _ := admin.inspect(t, "", packageOf(t, good)); code != 400 {
		t.Fatalf("raw bytes: %d", code)
	}
	if code, _ := admin.inspect(t, "file", packageOf(t, good)); code != 400 {
		t.Fatalf("another field: %d", code)
	}

	// the limits of the expert settings
	big := map[string]string{"plugin.yaml": inspectManifest, "migrations/0001_a.sql": strings.Repeat("-- x\n", 300_000)}
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_package_file_mb": 1}}, nil, 200)
	if code, _ := admin.inspect(t, "package", packageOf(t, big)); code != 400 {
		t.Fatalf("a file over the limit: %d", code)
	}
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_package_mb": 1}}, nil, 200)
	if code, _ := admin.inspect(t, "package", packageOf(t, big)); code != 413 {
		t.Fatalf("a package over the limit: %d", code)
	}

	// signatures: the level of the key, and a refusal when it does not hold
	project, partner, stranger := newPackageKey(t), newPackageKey(t), newPackageKey(t)
	old := sdkplugins.OfficialPackageKeys
	sdkplugins.OfficialPackageKeys = []pkg.PublicKey{project.Public()}
	t.Cleanup(func() { sdkplugins.OfficialPackageKeys = old })
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_package_mb": 256, "core.plugins.sdk_package_file_mb": 128}}, nil, 200)
	level := func(data []byte) (int, map[string]any) {
		code, v := admin.inspect(t, "package", data)
		sig, _ := v["signature"].(map[string]any)
		if code != 200 {
			return code, v
		}
		return code, sig
	}
	if code, sig := level(signPackage(t, packageOf(t, good), project, nil)); code != 200 || sig["level"] != "official" || sig["key"] != project.Public().ID() {
		t.Fatalf("official: %d %v", code, sig)
	}
	endorsed, err := pkg.Endorse(project, "Example Partner", partner.Public(), []string{"acme"}, time.Now().AddDate(0, 1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if code, sig := level(signPackage(t, packageOf(t, good), partner, endorsed)); code != 200 || sig["level"] != "verified" || sig["partner"] != "Example Partner" {
		t.Fatalf("verified: %d %v", code, sig)
	}
	ended, _ := pkg.Endorse(project, "Example Partner", partner.Public(), []string{"acme"}, time.Now().AddDate(0, 0, -2))
	if code, v := level(signPackage(t, packageOf(t, good), partner, ended)); code != 400 || !strings.Contains(fmt.Sprint(v), "ended") {
		t.Fatalf("an ended endorsement: %d %v", code, v)
	}
	if code, v := level(signPackage(t, packageOf(t, good), stranger, nil)); code != 400 || !strings.Contains(fmt.Sprint(v), "does not trust") {
		t.Fatalf("a key the wiki does not trust: %d %v", code, v)
	}

	// instance administrators only, not who manages plugins on a site
	other := csUser(t, e, admin, "pkgmanager", "core.plugins.manage")
	if code, _ := other.inspect(t, "package", packageOf(t, good)); code != 403 {
		t.Fatalf("not an administrator: %d", code)
	}
}

func newPackageKey(t *testing.T) *pkg.PrivateKey {
	t.Helper()
	k, err := pkg.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// signPackage signs a package of acme.inspect 2.1.0 (inspectManifest).
func signPackage(t *testing.T, data []byte, key *pkg.PrivateKey, e *pkg.Endorsement) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := pkg.Sign(bytes.NewReader(data), &out, "acme.inspect", "2.1.0", key, e, pkg.DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// TestSDKPackageKeys: an instance administrator trusts a key of the
// organization through a request (confirmed with a signature, in the key
// log); a package signed with it then has the level organization, until
// the key is removed the same way. Who manages keys without being an
// instance administrator cannot ask.
func TestSDKPackageKeys(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		_, err := e.app.KeyStore.EnsureHybrid(ctx, tx, "core", "core/seal", "keys.purpose.seal")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	origin := passkeyEnv(t, e)
	admin := e.client()
	admin.login("admin", adminPW)
	inst := newKeyVoter(t, admin, origin)
	org := newPackageKey(t)
	good := map[string]string{"plugin.yaml": inspectManifest, "bin/linux-amd64/acme.inspect": "\x7fELF"}
	signedPkg := signPackage(t, packageOf(t, good), org, nil)
	if code, _ := admin.inspect(t, "package", signedPkg); code != 400 {
		t.Fatalf("a key not yet trusted: %d", code)
	}

	// not an instance administrator: refused, even with the right to manage keys
	keeper := csUser(t, e, admin, "pkgkeeper", "core.keys.manage", "core.plugins.manage")
	if code := keeper.do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.plugins.sdk.keys",
		"params": map[string]any{"add": org.Public().String(), "name": "Build team"}}, nil); code != 403 {
		t.Fatalf("a keeper who is no instance administrator: %d", code)
	}
	// a key that is no key, a name on two lines
	if code := admin.do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.plugins.sdk.keys",
		"params": map[string]any{"add": "bm90IGEga2V5", "name": "Build team"}}, nil); code != 400 {
		t.Fatalf("not a key: %d", code)
	}
	if code := admin.do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.plugins.sdk.keys",
		"params": map[string]any{"add": org.Public().String(), "name": "Build\nteam"}}, nil); code != 400 {
		t.Fatalf("a name on two lines: %d", code)
	}

	r := inst.request(t, "core.plugins.sdk.keys", map[string]any{"add": org.Public().String(), "name": "Build team"})
	if code, after := inst.vote(t, r.ID, "confirm"); code != 200 || after.State != "done" {
		t.Fatalf("trust the key: %d %+v", code, after)
	}
	var list struct {
		Keys []struct {
			KeyID string `json:"key_id"`
			Name  string `json:"name"`
		} `json:"keys"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk/keys", nil, &list, 200)
	if len(list.Keys) != 1 || list.Keys[0].KeyID != org.Public().ID() || list.Keys[0].Name != "Build team" {
		t.Fatalf("keys %+v", list)
	}
	if code, v := admin.inspect(t, "package", signedPkg); code != 200 || v["signature"].(map[string]any)["level"] != "organization" {
		t.Fatalf("organization: %d %v", code, v)
	}
	var logged int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM key_log WHERE event='trust' AND key='core.plugins.sdk.keys'`).Scan(&logged); err != nil || logged != 1 {
		t.Fatalf("key log: %d %v", logged, err)
	}

	r = inst.request(t, "core.plugins.sdk.keys", map[string]any{"remove": org.Public().ID()})
	if code, after := inst.vote(t, r.ID, "confirm"); code != 200 || after.State != "done" {
		t.Fatalf("remove the key: %d %+v", code, after)
	}
	if code, _ := admin.inspect(t, "package", signedPkg); code != 400 {
		t.Fatalf("a removed key: %d", code)
	}
	if code := admin.do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.plugins.sdk.keys",
		"params": map[string]any{"remove": org.Public().ID()}}, nil); code != 404 {
		t.Fatalf("remove a key that is not there: %d", code)
	}
}

// TestSDKPackageSubmit (plan P5c): a package handed in waits for an
// administrator; an unsigned one only where config.yaml allows it; the
// licences of its bill of materials are checked; a refused one stays for
// the days of the expert setting, then it and its file are gone.
func TestSDKPackageSubmit(t *testing.T) {
	good := map[string]string{"plugin.yaml": inspectManifest, "bin/linux-amd64/acme.inspect": "\x7fELF",
		"sbom.cdx.json": `{"bomFormat": "CycloneDX", "components": [{"name": "lib", "version": "1", "licenses": [{"expression": "MIT OR GPL-3.0-only"}]}]}`}
	submit := func(c *client, data []byte) (int, map[string]any) {
		t.Helper()
		return c.upload2(t, "/api/v1/admin/plugins/sdk/packages", "package", data)
	}
	// unsigned packages: refused without plugins.sdk_unsigned
	{
		e := setup(t)
		admin := e.client()
		admin.login("admin", adminPW)
		if code, v := submit(admin, packageOf(t, good)); code != 400 || !strings.Contains(fmt.Sprint(v), "sdk_unsigned") {
			t.Fatalf("unsigned without the switch: %d %v", code, v)
		}
	}
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	code, v := submit(admin, packageOf(t, good))
	if code != 201 || v["state"] != "pending" || v["plugin_id"] != "acme.inspect" || v["level"] != "unsigned" {
		t.Fatalf("submit: %d %v", code, v)
	}
	id := int64(v["id"].(float64))
	sum := v["sha256"].(string)
	// without a bill of materials: refused for installing
	noSBOM := map[string]string{"plugin.yaml": inspectManifest, "bin/linux-amd64/acme.inspect": "\x7fELF"}
	if code, v := submit(admin, packageOf(t, noSBOM)); code != 400 || !strings.Contains(fmt.Sprint(v), "bill of materials") {
		t.Fatalf("no bill of materials: %d %v", code, v)
	}
	if lic := v["view"].(map[string]any)["licenses"].([]any); len(lic) != 1 || lic[0] != "MIT OR GPL-3.0-only" {
		t.Fatalf("licences %v", v["view"])
	}
	file := filepath.Join(e.app.Config.Get().Storage.Path, "sdk-packages", "files", sum[:2], sum+".ewp")
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o400 {
		t.Fatalf("package file: %v", err)
	}
	// the same package again: the same waiting record
	if code, again := submit(admin, packageOf(t, good)); code != 201 || int64(again["id"].(float64)) != id {
		t.Fatalf("again: %d %v", code, again)
	}
	// a component under a licence that is not permitted
	bad := map[string]string{"plugin.yaml": inspectManifest, "bin/linux-amd64/acme.inspect": "\x7fELF",
		"sbom.cdx.json": `{"bomFormat": "CycloneDX", "components": [{"name": "lib", "version": "1", "licenses": [{"license": {"id": "GPL-3.0-only"}}]}]}`}
	if code, v := submit(admin, packageOf(t, bad)); code != 400 || !strings.Contains(fmt.Sprint(v), "GPL-3.0-only") {
		t.Fatalf("a licence not permitted: %d %v", code, v)
	}
	var list struct {
		Packages []struct {
			ID    int64  `json:"id"`
			State string `json:"state"`
		} `json:"packages"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk/packages", nil, &list, 200)
	if len(list.Packages) != 1 || list.Packages[0].ID != id {
		t.Fatalf("list %+v", list)
	}
	// refusing: a reason on one line, only a waiting package
	path := fmt.Sprintf("/api/v1/admin/plugins/sdk/packages/%d/refuse", id)
	admin.must("POST", path, map[string]string{"reason": "two\nlines"}, nil, 400)
	admin.must("POST", path, map[string]string{"reason": "Not needed"}, nil, 200)
	admin.must("POST", path, map[string]string{"reason": "Not needed"}, nil, 409)
	// only instance administrators
	other := csUser(t, e, admin, "pkgsubmitter", "core.plugins.manage")
	if code, _ := submit(other, packageOf(t, good)); code != 403 {
		t.Fatalf("not an instance administrator: %d", code)
	}
	other.must("GET", "/api/v1/admin/plugins/sdk/packages", nil, nil, 403)
	// after the days of core.plugins.sdk_package_keep_days: record and file gone
	if _, err := e.app.DB.Exec(context.Background(), `UPDATE sdk_packages SET decided_at = now() - interval '31 days' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(context.Background(), "sdk.packages.prune"); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk/packages", nil, &list, 200)
	if len(list.Packages) != 0 {
		t.Fatalf("not pruned: %+v", list)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("the file stayed: %v", err)
	}
}

// upload2 sends data as the file field of a multipart form to path.
func (c *client) upload2(t *testing.T, path, field string, data []byte) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile(field, "p.ewp")
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", c.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Requested-With", "ewiki")
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	b, _ := io.ReadAll(res.Body)
	_ = json.Unmarshal(b, &out)
	return res.StatusCode, out
}

// TestSDKPackageModules: every Go module compiled into a program must be in
// the bill of materials (read from the program itself, debug/buildinfo).
func TestSDKPackageModules(t *testing.T) {
	src := t.TempDir()
	prog := filepath.Join(src, "bin", "linux-amd64", "example.hello")
	build := exec.Command("go", "build", "-o", prog, "./examples/hello")
	build.Dir = "../../sdk"
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOARCH=amd64")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	raw, err := os.ReadFile("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(src, "plugin.yaml"), raw, 0o644)
	copyHelloFiles(t, src)
	bi, err := buildinfo.ReadFile(prog)
	if err != nil || len(bi.Deps) == 0 {
		t.Fatalf("buildinfo: %v", err)
	}
	pack := func(skip string) []byte {
		t.Helper()
		writeSBOM(t, prog, filepath.Join(src, "sbom.cdx.json"), skip)
		var data bytes.Buffer
		if err := pkg.PackDir(src, &data); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	missing := bi.Deps[0].Path
	if code, v := admin.upload2(t, "/api/v1/admin/plugins/sdk/packages", "package", pack(missing)); code != 400 || !strings.Contains(fmt.Sprint(v), missing) {
		t.Fatalf("a module not listed: %d %v", code, v)
	}
	if code, v := admin.upload2(t, "/api/v1/admin/plugins/sdk/packages", "package", pack("")); code != 201 {
		t.Fatalf("all modules listed: %d %v", code, v)
	}
}

// TestSDKPackageInstall (plan P5c, part 2): a waiting package of the SDK's
// example plugin is installed with the confirmed grants, runs, answers
// through the host, is switched off and on again, and a program changed
// on disk after the installation never runs.
func TestSDKPackageInstall(t *testing.T) {
	src := t.TempDir()
	prog := filepath.Join(src, "bin", "linux-"+runtime.GOARCH, "example.hello")
	build := exec.Command("go", "build", "-o", prog, "./examples/hello")
	build.Dir = "../../sdk"
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	raw, err := os.ReadFile("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "plugin.yaml"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	copyHelloFiles(t, src)
	writeSBOM(t, prog, filepath.Join(src, "sbom.cdx.json"), "")
	var data bytes.Buffer
	if err := pkg.PackDir(src, &data); err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	code, v := admin.upload2(t, "/api/v1/admin/plugins/sdk/packages", "package", data.Bytes())
	if code != 201 {
		t.Fatalf("submit: %d %v", code, v)
	}
	id := int64(v["id"].(float64))
	base := fmt.Sprintf("/api/v1/admin/plugins/sdk/packages/%d", id)
	// only grants and targets the package asks for
	admin.must("POST", base+"/install", map[string]any{"grants": []string{"audit.write"}}, nil, 400)
	admin.must("POST", base+"/install", map[string]any{"net": []string{"evil.example.com"}}, nil, 400)
	// only instance administrators
	other := csUser(t, e, admin, "pkginstaller", "core.plugins.manage")
	other.must("POST", base+"/install", map[string]any{}, nil, 403)

	var rec struct {
		State string `json:"state"`
		Error string `json:"error"`
	}
	admin.must("POST", base+"/install", map[string]any{}, &rec, 200)
	if rec.State != "active" {
		t.Fatalf("installed: %+v", rec)
	}
	var hello map[string]string
	admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &hello, 200)
	if hello["hello"] != "admin" {
		t.Fatalf("greeting %v", hello)
	}
	// unpacked read-only below the storage
	matches, _ := filepath.Glob(filepath.Join(e.app.Config.Get().Storage.Path, "sdk-packages", "installed", "example.hello", "*", "bin", "linux-"+runtime.GOARCH, "example.hello"))
	if len(matches) != 1 {
		t.Fatalf("unpacked program: %v", matches)
	}
	if st, err := os.Stat(matches[0]); err != nil || st.Mode().Perm() != 0o550 {
		t.Fatalf("program mode: %v %v", st.Mode(), err)
	}
	// the installed package a second time: refused when handed in (an
	// update needs a newer version, TestSDKUpdate)
	if code, v = admin.upload2(t, "/api/v1/admin/plugins/sdk/packages", "package", data.Bytes()); code != 409 {
		t.Fatalf("submit again: %d %v", code, v)
	}

	// off: the plugin's actions are gone; on: they answer again
	admin.must("POST", base+"/disable", nil, &rec, 200)
	if rec.State != "disabled" {
		t.Fatalf("disabled: %+v", rec)
	}
	admin.must("GET", "/api/v1/x/example.hello/greeting", nil, nil, 404)
	admin.must("POST", base+"/enable", nil, &rec, 200)
	admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &hello, 200)

	// a program changed on disk after the installation never runs
	admin.must("POST", base+"/disable", nil, nil, 200)
	if err := os.Chmod(matches[0], 0o750); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(matches[0], os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("changed"))
	_ = f.Close()
	if code := admin.do("POST", base+"/enable", nil, nil); code != 400 {
		t.Fatalf("a changed program: %d", code)
	}
	admin.must("GET", "/api/v1/x/example.hello/greeting", nil, nil, 404)

	// an installation cut off by the end of its process: failed after ten minutes
	ctx := context.Background()
	if _, err := e.app.DB.Exec(ctx, `DELETE FROM sdk_packages WHERE id=$1`, id); err != nil { // one installing package per plugin
		t.Fatal(err)
	}
	if code, v = admin.upload2(t, "/api/v1/admin/plugins/sdk/packages", "package", data.Bytes()); code != 201 {
		t.Fatalf("submit after removing the record: %d %v", code, v)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE sdk_packages SET state='installing', decided_at=now() - interval '11 minutes' WHERE state='pending'`); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, "sdk.packages.prune"); err != nil {
		t.Fatal(err)
	}
	var state, msg string
	if err := e.app.DB.QueryRow(ctx, `SELECT state, error FROM sdk_packages`).Scan(&state, &msg); err != nil || state != "failed" || !strings.Contains(msg, "interrupted") {
		t.Fatalf("an interrupted installation: %s %s %v", state, msg, err)
	}
}

// writeSBOM writes a bill of materials that lists the Go modules of the
// program (all but skip), each under a permitted licence (made up).
func writeSBOM(t *testing.T, prog, file, skip string) {
	t.Helper()
	bi, err := buildinfo.ReadFile(prog)
	if err != nil {
		t.Fatalf("buildinfo: %v", err)
	}
	comps := []map[string]any{}
	for _, d := range bi.Deps {
		if d.Path == skip {
			continue
		}
		comps = append(comps, map[string]any{"name": d.Path, "version": d.Version, "purl": "pkg:golang/" + d.Path + "@" + d.Version,
			"licenses": []any{map[string]any{"license": map[string]any{"id": "Apache-2.0"}}}})
	}
	b, _ := json.Marshal(map[string]any{"bomFormat": "CycloneDX", "specVersion": "1.6", "components": comps})
	if err := os.WriteFile(file, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestSDKPackageInbox (plan P5c, part 3): a package put into the folder
// inbox is handed in and waits; one that is refused moves to refused with
// its reason; a link is never followed; a file still being copied waits.
func TestSDKPackageInbox(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	inbox := filepath.Join(e.app.Config.Get().Storage.Path, "sdk-packages", "inbox")
	if err := os.MkdirAll(inbox, 0o750); err != nil {
		t.Fatal(err)
	}
	good := map[string]string{"plugin.yaml": inspectManifest, "bin/linux-amd64/acme.inspect": "\x7fELF",
		"sbom.cdx.json": `{"bomFormat": "CycloneDX", "components": []}`}
	old := time.Now().Add(-time.Minute)
	put := func(name string, data []byte, at time.Time) {
		t.Helper()
		p := filepath.Join(inbox, name)
		if err := os.WriteFile(p, data, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	put("good.ewp", packageOf(t, good), old)
	put("bad.ewp", []byte("not a package"), old)
	put("fresh.ewp", packageOf(t, good), time.Now())
	put("notes.txt", []byte("not for the wiki"), old)
	target := filepath.Join(t.TempDir(), "elsewhere.ewp")
	_ = os.WriteFile(target, packageOf(t, good), 0o640)
	if err := os.Symlink(target, filepath.Join(inbox, "link.ewp")); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(context.Background(), "sdk.packages.inbox"); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Packages []struct {
			PluginID string `json:"plugin_id"`
			State    string `json:"state"`
			Source   string `json:"source"`
		} `json:"packages"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk/packages", nil, &list, 200)
	if len(list.Packages) != 1 || list.Packages[0].Source != "inbox" || list.Packages[0].State != "pending" {
		t.Fatalf("packages %+v", list)
	}
	exists := func(rel string) bool { _, err := os.Lstat(filepath.Join(inbox, rel)); return err == nil }
	if !exists("taken/good.ewp") || exists("good.ewp") {
		t.Fatal("the package taken in was not moved to taken")
	}
	reason, err := os.ReadFile(filepath.Join(inbox, "refused", "bad.ewp.txt"))
	if err != nil || !exists("refused/bad.ewp") || !strings.Contains(string(reason), "bad.ewp") {
		t.Fatalf("the refused package and its reason: %q %v", reason, err)
	}
	if !exists("refused/link.ewp") || !strings.Contains(readFile(t, filepath.Join(inbox, "refused", "link.ewp.txt")), "not a regular file") {
		t.Fatal("a link was not refused")
	}
	if !exists("fresh.ewp") || !exists("notes.txt") {
		t.Fatal("a file still being copied, or one that is no package, was touched")
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestSDKCluster (plan P5c, part 4): in a cluster a package is
// switched on only once every running node has checked it. This process
// is one node (it reports itself and its follower checks the package); a
// second node is simulated through the database.
func TestSDKCluster(t *testing.T) {
	data := helloPackage(t)
	ctx := context.Background()
	const other = "node-b 10.0.0.2:8080"
	// install sets up a cluster of this process and node-b, hands the
	// package in, lets node-b report as report says ("": not at all) and
	// installs; the record afterwards.
	install := func(t *testing.T, report func(e *env, id int64)) (*env, map[string]any) {
		t.Helper()
		e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true; c.Mode = "cluster" })
		admin := e.client()
		admin.login("admin", adminPW)
		admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_cluster_wait_seconds": 10}}, nil, 200)
		if err := e.app.ReportConfig(ctx); err != nil {
			t.Fatal(err)
		}
		e.app.Instance.StartSDKPlugins()
		if _, err := e.app.Instance.Shared.Exec(ctx, `INSERT INTO config_nodes(node, scope, file_sum) VALUES ($1, 'instance', $2)`, other, strings.Repeat("0", 64)); err != nil {
			t.Fatal(err)
		}
		keepNodeRunning(t, e, other)
		code, v := admin.upload2(t, "/api/v1/admin/plugins/sdk/packages", "package", data)
		if code != 201 {
			t.Fatalf("submit: %d %v", code, v)
		}
		id := int64(v["id"].(float64))
		report(e, id)
		var rec map[string]any
		admin.must("POST", fmt.Sprintf("/api/v1/admin/plugins/sdk/packages/%d/install", id), map[string]any{}, &rec, 200)
		return e, rec
	}
	nodeReports := func(e *env, id int64, ok bool, msg string) {
		if _, err := e.app.Instance.Shared.Exec(ctx, `INSERT INTO sdk_package_nodes(package_id, node, ok, error) VALUES ($1,$2,$3,$4)`, id, other, ok, msg); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("ready", func(t *testing.T) {
		e, rec := install(t, func(e *env, id int64) { nodeReports(e, id, true, "") })
		if rec["state"] != "active" {
			t.Fatalf("installed: %v", rec)
		}
		// this node checked the package itself
		var ok bool
		if err := e.app.Instance.Shared.QueryRow(ctx, `SELECT ok FROM sdk_package_nodes WHERE node <> $1`, other).Scan(&ok); err != nil || !ok {
			t.Fatalf("this node's check: %v %v", ok, err)
		}
	})
	t.Run("fails", func(t *testing.T) {
		_, rec := install(t, func(e *env, id int64) { nodeReports(e, id, false, "no space left") })
		if rec["state"] != "failed" || !strings.Contains(fmt.Sprint(rec["error"]), "node-b") || !strings.Contains(fmt.Sprint(rec["error"]), "no space left") {
			t.Fatalf("a failing node: %v", rec)
		}
	})
	t.Run("silent", func(t *testing.T) {
		_, rec := install(t, func(*env, int64) {})
		if rec["state"] != "failed" || !strings.Contains(fmt.Sprint(rec["error"]), "did not check") {
			t.Fatalf("a silent node: %v", rec)
		}
	})
}

// TestSDKClusterUpdate (decision of 09.12.2026): in a cluster an update
// with migrations first has every node stop the version before; a node
// that does not stop it in time makes the update fail before any
// migration ran, and the version before runs again.
func TestSDKClusterUpdate(t *testing.T) {
	v1, v2 := helloPackage(t), helloPackageOf(t, "1.1.0", "1.1.0", true)
	ctx := context.Background()
	const other = "node-b 10.0.0.2:8080"
	const base = "/api/v1/admin/plugins/sdk/packages"
	run := func(t *testing.T, otherStops bool) (*env, map[string]any) {
		t.Helper()
		e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true; c.Mode = "cluster" })
		admin := e.client()
		admin.login("admin", adminPW)
		admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_cluster_wait_seconds": 10}}, nil, 200)
		if err := e.app.ReportConfig(ctx); err != nil {
			t.Fatal(err)
		}
		e.app.Instance.StartSDKPlugins()
		if _, err := e.app.Instance.Shared.Exec(ctx, `INSERT INTO config_nodes(node, scope, file_sum) VALUES ($1, 'instance', $2)`, other, strings.Repeat("0", 64)); err != nil {
			t.Fatal(err)
		}
		keepNodeRunning(t, e, other)
		// node-b checks each package (and, if otherStops, stops the
		// version before when asked)
		submit := func(data []byte) int64 {
			code, v := admin.upload2(t, base, "package", data)
			if code != 201 {
				t.Fatalf("submit: %d %v", code, v)
			}
			id := int64(v["id"].(float64))
			if _, err := e.app.Instance.Shared.Exec(ctx, `INSERT INTO sdk_package_nodes(package_id, node, ok, stopped) VALUES ($1,$2,true,$3)`, id, other, otherStops); err != nil {
				t.Fatal(err)
			}
			return id
		}
		var rec map[string]any
		admin.must("POST", fmt.Sprintf("%s/%d/install", base, submit(v1)), map[string]any{}, &rec, 200)
		if rec["state"] != "active" {
			t.Fatalf("1.0.0: %v", rec)
		}
		admin.must("POST", fmt.Sprintf("%s/%d/install", base, submit(v2)), map[string]any{"data_change": true}, &rec, 200)
		return e, rec
	}
	running := func(e *env) string {
		for _, p := range e.app.Instance.SDK.List() {
			if p.ID == "example.hello" {
				return p.Version
			}
		}
		return ""
	}
	t.Run("stopped", func(t *testing.T) {
		e, rec := run(t, true)
		if rec["state"] != "active" || running(e) != "1.1.0" {
			t.Fatalf("updated: %v, running %q", rec, running(e))
		}
		// this node stopped the version before and said so
		var stopped bool
		if err := e.app.Instance.Shared.QueryRow(ctx, `SELECT stopped FROM sdk_package_nodes WHERE package_id=$1 AND node <> $2`, int64(rec["id"].(float64)), other).Scan(&stopped); err != nil || !stopped {
			t.Fatalf("this node's report: %v %v", stopped, err)
		}
	})
	t.Run("silent", func(t *testing.T) {
		e, rec := run(t, false)
		if rec["state"] != "failed" || !strings.Contains(fmt.Sprint(rec["error"]), "did not stop") {
			t.Fatalf("a node that does not stop: %v", rec)
		}
		// no migration ran: 1.0.0 is active and runs again
		var state string
		if err := e.app.DB.QueryRow(ctx, `SELECT state FROM sdk_packages WHERE version='1.0.0'`).Scan(&state); err != nil || state != "active" {
			t.Fatalf("1.0.0 after the failed update: %q %v", state, err)
		}
		for i := 0; i < 100 && running(e) != "1.0.0"; i++ {
			time.Sleep(50 * time.Millisecond)
		}
		if running(e) != "1.0.0" {
			t.Fatalf("1.0.0 does not run again: %q", running(e))
		}
	})
}

// helloPackage packs the example plugin example.hello (unsigned, with its
// bill of materials).
// copyHelloFiles copies the texts of the example plugin hello (manifest:
// languages) and the scripts and pictures of its views (manifest: ui) into dir, next to
// a copy of its manifest.
func copyHelloFiles(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	// the scripts and the pictures of the canvas (ui/images)
	if err := os.CopyFS(filepath.Join(dir, "ui"), os.DirFS("../../sdk/examples/hello/ui")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "locales"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"en", "de"} {
		raw, err := os.ReadFile(filepath.Join("../../sdk/examples/hello/locales", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "locales", lang+".json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func helloPackage(t *testing.T) []byte {
	t.Helper()
	return helloPackageOf(t, "1.0.0", "1.0.0", false)
}

// helloPackageOf packs example.hello with the manifest of version
// manifest, a program built with the manifest of version program (another
// version: the program refuses to start) and, with migration, a migration
// and a database of its own.
func helloPackageOf(t *testing.T, manifest, program string, migration bool) []byte {
	t.Helper()
	return helloPackageWith(t, manifest, program, migration, migration)
}

// helloPackageWith is helloPackageOf with the manifest's database: true
// set apart from the migration.
func helloPackageWith(t *testing.T, manifest, program string, migration, database bool) []byte {
	t.Helper()
	return helloPackageEdited(t, manifest, program, migration, database, nil)
}

// helloPackageEdited is helloPackageWith with the manifest changed by
// edit (in the package and in the program).
func helloPackageEdited(t *testing.T, manifest, program string, migration, database bool, edit func([]byte) []byte) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		raw = edit(raw)
	}
	// with a migration the plugin asks for a database of its own (else
	// the package is refused: the migration would never run)
	withVersion := func(v string) []byte {
		out := regexp.MustCompile(`(?m)^version: .*$`).ReplaceAll(raw, []byte("version: "+v))
		if database {
			out = append(out, []byte("database: true\n")...)
		}
		return out
	}
	src, work := t.TempDir(), t.TempDir()
	copyHelloFiles(t, src)
	prog := filepath.Join(src, "bin", "linux-"+runtime.GOARCH, "example.hello")
	// the program embeds its manifest: built with the one of its version
	abs, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	mainGo, err := os.ReadFile("../../sdk/examples/hello/main.go")
	if err != nil {
		t.Fatal(err)
	}
	mainGo = bytes.Replace(mainGo, []byte(`Version: "1.0.0"`), []byte(`Version: "`+program+`"`), 1)
	_ = os.WriteFile(filepath.Join(work, "plugin.yaml"), withVersion(program), 0o644)
	_ = os.WriteFile(filepath.Join(work, "main.go"), mainGo, 0o644)
	ov, _ := json.Marshal(map[string]any{"Replace": map[string]string{
		abs: filepath.Join(work, "plugin.yaml"), filepath.Join(filepath.Dir(abs), "main.go"): filepath.Join(work, "main.go")}})
	_ = os.WriteFile(filepath.Join(work, "overlay.json"), ov, 0o644)
	build := exec.Command("go", "build", "-overlay", filepath.Join(work, "overlay.json"), "-o", prog, "./examples/hello")
	build.Dir = "../../sdk"
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	_ = os.WriteFile(filepath.Join(src, "plugin.yaml"), withVersion(manifest), 0o644)
	if migration {
		_ = os.MkdirAll(filepath.Join(src, "migrations"), 0o755)
		_ = os.WriteFile(filepath.Join(src, "migrations", "0001_notes.sql"), []byte("CREATE TABLE notes (id bigint PRIMARY KEY);\n"), 0o644)
	}
	writeSBOM(t, prog, filepath.Join(src, "sbom.cdx.json"), "")
	var data bytes.Buffer
	if err := pkg.PackDir(src, &data); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

// TestSDKUpdate (plan P5d, part 1): a newer version replaces the installed
// one, which is kept as the previous version; older and equal versions are
// refused; an update with migrations needs the confirmation that it
// changes stored data; a failed update brings the version before back,
// except after migrations (then it stays off with the reason).
func TestSDKUpdate(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	e.app.Instance.StartSDKPlugins()
	const base = "/api/v1/admin/plugins/sdk/packages"
	submit := func(data []byte, want int) map[string]any {
		t.Helper()
		code, v := admin.upload2(t, base, "package", data)
		if code != want {
			t.Fatalf("submit: %d (want %d) %v", code, want, v)
		}
		return v
	}
	install := func(v map[string]any, body map[string]any, want int) map[string]any {
		t.Helper()
		var rec map[string]any
		admin.must("POST", fmt.Sprintf("%s/%d/install", base, int64(v["id"].(float64))), body, &rec, want)
		return rec
	}
	state := func(v map[string]any) (string, string) {
		t.Helper()
		var rec map[string]any
		var list struct {
			Packages []map[string]any `json:"packages"`
		}
		admin.must("GET", base, nil, &list, 200)
		for _, r := range list.Packages {
			if r["id"] == v["id"] {
				rec = r
			}
		}
		if rec == nil {
			t.Fatalf("no record %v", v["id"])
		}
		return fmt.Sprint(rec["state"]), fmt.Sprint(rec["error"])
	}
	running := func() string {
		for _, p := range e.app.Instance.SDK.List() {
			if p.ID == "example.hello" {
				return p.Version
			}
		}
		return ""
	}

	v100 := submit(helloPackage(t), 201)
	if rec := install(v100, map[string]any{}, 200); rec["state"] != "active" {
		t.Fatalf("1.0.0: %v", rec)
	}
	// the same package and an older version are refused, and one with a
	// migration but no database of its own (it would never run)
	submit(helloPackage(t), 409)
	submit(helloPackageWith(t, "1.5.0", "1.5.0", true, false), 400)
	submit(helloPackageOf(t, "0.9.0", "0.9.0", false), 400)

	v110 := submit(helloPackageOf(t, "1.1.0", "1.1.0", false), 201)
	if up, _ := v110["update"].(map[string]any); up == nil || up["from_version"] != "1.0.0" || up["newer"] != true || len(up["migrations"].([]any)) != 0 || up["signer_changed"] != false {
		t.Fatalf("update info: %v", v110["update"])
	}
	if rec := install(v110, map[string]any{}, 200); rec["state"] != "active" {
		t.Fatalf("1.1.0: %v", rec)
	}
	if s, _ := state(v100); s != "previous" || running() != "1.1.0" {
		t.Fatalf("after the update: 1.0.0 %s, running %q", s, running())
	}

	// a version with migrations needs the confirmation; this one does not
	// start (its program is of another version) after it may have changed
	// stored data: 1.1.0 stays off with the reason
	v120 := submit(helloPackageOf(t, "1.2.0", "1.1.0", true), 201)
	if up := v120["update"].(map[string]any); len(up["migrations"].([]any)) != 1 {
		t.Fatalf("migrations: %v", up)
	}
	install(v120, map[string]any{}, 400)
	// the check with its examples (plan P5e) refuses a plugin that does not
	// start, before anything changes
	install(v120, map[string]any{"data_change": true}, 409)
	checkFailed(t, e, v120, "no_start")
	// a plugin that passes the check but fails at its start in the wiki
	// (for example on the real data): the failure path of the update
	markChecked(t, e, v120)
	if rec := install(v120, map[string]any{"data_change": true}, 200); rec["state"] != "failed" {
		t.Fatalf("1.2.0: %v", rec)
	}
	if s, why := state(v110); s != "disabled" || !strings.Contains(why, "may have changed stored data") || running() != "" {
		t.Fatalf("after a failed update with migrations: 1.1.0 %s %q, running %q", s, why, running())
	}
	var rec map[string]any
	admin.must("POST", fmt.Sprintf("%s/%d/enable", base, int64(v110["id"].(float64))), map[string]any{}, &rec, 200)

	// a failed update without migrations: 1.1.0 runs again
	v130 := submit(helloPackageOf(t, "1.3.0", "1.1.0", false), 201)
	markChecked(t, e, v130)
	if rec := install(v130, map[string]any{}, 200); rec["state"] != "failed" {
		t.Fatalf("1.3.0: %v", rec)
	}
	if s, _ := state(v110); s != "active" || running() != "1.1.0" {
		t.Fatalf("after a failed update: 1.1.0 %s, running %q", s, running())
	}

	// the next update: 1.1.0 is the previous version, 1.0.0 retired and
	// its files removed
	v140 := submit(helloPackageOf(t, "1.4.0", "1.4.0", false), 201)
	if rec := install(v140, map[string]any{}, 200); rec["state"] != "active" {
		t.Fatalf("1.4.0: %v", rec)
	}
	if s, _ := state(v110); s != "previous" {
		t.Fatalf("1.1.0 after the next update: %s", s)
	}
	if s, _ := state(v100); s != "retired" {
		t.Fatalf("1.0.0 after the next update: %s", s)
	}
	dirs, _ := filepath.Glob(filepath.Join(e.app.Config.Get().Storage.Path, "sdk-packages", "installed", "example.hello", "*"))
	if len(dirs) != 2 || running() != "1.4.0" {
		t.Fatalf("kept versions: %v, running %q", dirs, running())
	}
}

// TestSDKVerifyRequired (plan P5e): a package is installed only after its
// check with its examples passed; the result stays with the package, and a
// check passed in the dialog just before counts for the installation.
func TestSDKVerifyRequired(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	const base = "/api/v1/admin/plugins/sdk/packages"
	// an action without an example
	noExample := helloPackageEdited(t, "1.0.0", "1.0.0", false, false, func(m []byte) []byte {
		return bytes.Replace(m, []byte("    examples:\n      - name: default\n        expect_json: '{\"hello\": \"admin\"}'\n"), nil, 1)
	})
	code, v := admin.upload2(t, base, "package", noExample)
	if code != 201 {
		t.Fatalf("submit: %d %v", code, v)
	}
	admin.must("POST", fmt.Sprintf("%s/%d/install", base, int64(v["id"].(float64))), map[string]any{}, nil, 409)
	checkFailed(t, e, v, "no_example")
	if n := len(e.app.Instance.SDK.List()); n != 0 {
		t.Fatalf("a plugin that did not pass runs: %d", n)
	}

	// the good package: checked in the dialog, then installed with the same
	// grants without a second check
	code, v = admin.upload2(t, base, "package", helloPackage(t))
	if code != 201 {
		t.Fatalf("submit: %d %v", code, v)
	}
	id := int64(v["id"].(float64))
	var res struct {
		Passed bool `json:"passed"`
	}
	admin.must("POST", fmt.Sprintf("%s/%d/verify", base, id), map[string]any{"grants": []string{}}, &res, 200)
	if !res.Passed {
		t.Fatal("the example plugin did not pass")
	}
	var at time.Time
	if err := e.app.DB.QueryRow(t.Context(), `SELECT (verify->>'at')::timestamptz FROM sdk_packages WHERE id=$1`, id).Scan(&at); err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	admin.must("POST", fmt.Sprintf("%s/%d/install", base, id), map[string]any{}, &rec, 200)
	if rec["state"] != "active" {
		t.Fatalf("installed: %v", rec)
	}
	var again time.Time
	if err := e.app.DB.QueryRow(t.Context(), `SELECT (verify->>'at')::timestamptz FROM sdk_packages WHERE id=$1`, id).Scan(&again); err != nil || !again.Equal(at) {
		t.Fatalf("the check ran again: %v %v (%v)", at, again, err)
	}
	if v, ok := rec["verify"].(map[string]any); !ok || v["result"].(map[string]any)["passed"] != true {
		t.Fatalf("the record shows no check: %v", rec["verify"])
	}
}

// markChecked records a passed check with its examples for the package of
// v (no grants, this program of the wiki): the installation does not run
// it again. For tests of what happens after the check.
func markChecked(t *testing.T, e *env, v map[string]any) {
	t.Helper()
	// an update with migrations is checked together with going back to
	// the installed version (plan P5e): the record names it
	var prev map[string]any
	var pid int64
	var psum string
	err := e.app.DB.QueryRow(t.Context(), `SELECT p.id, p.sha256 FROM sdk_packages p JOIN sdk_packages r ON r.plugin_id = p.plugin_id
		WHERE r.id=$1 AND p.state IN ('active','disabled') AND p.id <> r.id ORDER BY p.id DESC LIMIT 1`, int64(v["id"].(float64))).Scan(&pid, &psum)
	if err == nil {
		prev = map[string]any{"id": pid, "sha256": psum}
	}
	rec, _ := json.Marshal(map[string]any{"result": map[string]any{"passed": true, "checks": []any{}}, "grants": []string{}, "previous": prev,
		"version": version.Version, "commit": version.Commit, "at": time.Now()})
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE sdk_packages SET verify=$2 WHERE id=$1`, int64(v["id"].(float64)), rec); err != nil {
		t.Fatal(err)
	}
}

// checkFailed: the package of v did not pass its latest check, with a
// finding of code.
func checkFailed(t *testing.T, e *env, v map[string]any, code string) {
	t.Helper()
	var raw []byte
	if err := e.app.DB.QueryRow(t.Context(), `SELECT verify FROM sdk_packages WHERE id=$1`, int64(v["id"].(float64))).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Result struct {
			Passed bool `json:"passed"`
			Checks []struct {
				Code string `json:"code"`
			} `json:"checks"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Result.Passed || !slices.ContainsFunc(rec.Result.Checks, func(c struct {
		Code string `json:"code"`
	}) bool {
		return c.Code == code
	}) {
		t.Fatalf("the check of package %v: %s", v["id"], raw)
	}
}

// TestSDKUpdateKey: an update must come from the key of the installed
// version or from the project (decision of 09.12.2026); another trusted
// key is refused already when the package is handed in.
func TestSDKUpdateKey(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	e.app.Instance.StartSDKPlugins()
	project, partnerA, partnerB := newPackageKey(t), newPackageKey(t), newPackageKey(t)
	old := sdkplugins.OfficialPackageKeys
	sdkplugins.OfficialPackageKeys = []pkg.PublicKey{project.Public()}
	t.Cleanup(func() { sdkplugins.OfficialPackageKeys = old })
	endorse := func(k *pkg.PrivateKey, name string) *pkg.Endorsement {
		en, err := pkg.Endorse(project, name, k.Public(), []string{"example"}, time.Now().AddDate(0, 1, 0))
		if err != nil {
			t.Fatal(err)
		}
		return en
	}
	endA, endB := endorse(partnerA, "Partner A"), endorse(partnerB, "Partner B")
	signed := func(version string, k *pkg.PrivateKey, en *pkg.Endorsement) []byte {
		var out bytes.Buffer
		if err := pkg.Sign(bytes.NewReader(helloPackageOf(t, version, version, false)), &out, "example.hello", version, k, en, pkg.DefaultLimits()); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	const base = "/api/v1/admin/plugins/sdk/packages"
	submit := func(data []byte, want int) map[string]any {
		t.Helper()
		code, v := admin.upload2(t, base, "package", data)
		if code != want {
			t.Fatalf("submit: %d (want %d) %v", code, want, v)
		}
		return v
	}
	install := func(v map[string]any) {
		t.Helper()
		var rec map[string]any
		admin.must("POST", fmt.Sprintf("%s/%d/install", base, int64(v["id"].(float64))), map[string]any{}, &rec, 200)
		if rec["state"] != "active" {
			t.Fatalf("install: %v", rec)
		}
	}
	install(submit(signed("1.0.0", partnerA, endA), 201))
	// another partner's key: refused, and the reason names the way
	if v := submit(signed("1.1.0", partnerB, endB), 409); !strings.Contains(fmt.Sprint(v), "remove the plugin") {
		t.Fatalf("another key: %v", v)
	}
	// the same key, then the project's
	install(submit(signed("1.1.0", partnerA, endA), 201))
	install(submit(signed("1.2.0", project, nil), 201))
	// after the project's key, the partner's is another key again
	submit(signed("1.3.0", partnerA, endA), 409)
	install(submit(signed("1.3.0", project, nil), 201))
	// a key change signed by the installed key and the new one: the new
	// key may follow (it is still endorsed on its own); the change names
	// the former key
	change, err := pkg.ChangeKey(project, partnerB, "example.hello", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := pkg.SignWith(bytes.NewReader(helloPackageOf(t, "1.4.0", "1.4.0", false)), &out, "example.hello", "1.4.0", partnerB,
		pkg.SignOptions{Endorsement: endB, KeyChange: change}, pkg.DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	v := submit(out.Bytes(), 201)
	if view, _ := v["view"].(map[string]any); view["signature"].(map[string]any)["key_changed_from"] != project.Public().ID() {
		t.Fatalf("the key change in the view: %v", view["signature"])
	}
	install(v)
	// a key change from another key than the installed one does not help
	stray, err := pkg.ChangeKey(partnerA, project, "example.hello", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := pkg.SignWith(bytes.NewReader(helloPackageOf(t, "1.5.0", "1.5.0", false)), &out, "example.hello", "1.5.0", project,
		pkg.SignOptions{KeyChange: stray}, pkg.DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	install(submit(out.Bytes(), 201)) // the project's key may always follow
	out.Reset()
	stray2, err := pkg.ChangeKey(partnerB, partnerA, "example.hello", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := pkg.SignWith(bytes.NewReader(helloPackageOf(t, "1.6.0", "1.6.0", false)), &out, "example.hello", "1.6.0", partnerA,
		pkg.SignOptions{Endorsement: endA, KeyChange: stray2}, pkg.DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	submit(out.Bytes(), 409) // installed: the project's key, the change is from partner B
}

// TestSDKRollback (plan P5d, part 2): an installed plugin goes back to its
// previous version unless its version changed stored data; if the previous
// version does not start, the installed one keeps running; installing the
// same version again after going back and pruning the retired record
// leaves the new installation intact.
func TestSDKRollback(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	e.app.Instance.StartSDKPlugins()
	ctx := context.Background()
	const base = "/api/v1/admin/plugins/sdk/packages"
	install := func(data []byte, body map[string]any) int64 {
		t.Helper()
		code, v := admin.upload2(t, base, "package", data)
		if code != 201 {
			t.Fatalf("submit: %d %v", code, v)
		}
		id := int64(v["id"].(float64))
		var rec map[string]any
		admin.must("POST", fmt.Sprintf("%s/%d/install", base, id), body, &rec, 200)
		if rec["state"] != "active" {
			t.Fatalf("install: %v", rec)
		}
		return id
	}
	record := func(id int64) map[string]any {
		t.Helper()
		var list struct {
			Packages []map[string]any `json:"packages"`
		}
		admin.must("GET", base, nil, &list, 200)
		for _, r := range list.Packages {
			if int64(r["id"].(float64)) == id {
				return r
			}
		}
		t.Fatalf("no record %d", id)
		return nil
	}
	running := func() string {
		for _, p := range e.app.Instance.SDK.List() {
			if p.ID == "example.hello" {
				return p.Version
			}
		}
		return ""
	}
	rollback := func(id int64, want int) map[string]any {
		t.Helper()
		var rec map[string]any
		admin.must("POST", fmt.Sprintf("%s/%d/rollback", base, id), map[string]any{}, &rec, want)
		return rec
	}

	v100 := install(helloPackage(t), map[string]any{})
	rollback(v100, 409) // nothing to go back to
	v110 := install(helloPackageOf(t, "1.1.0", "1.1.0", false), map[string]any{})
	// only instance administrators
	other := csUser(t, e, admin, "pkgroller", "core.plugins.manage")
	other.must("POST", fmt.Sprintf("%s/%d/rollback", base, v110), map[string]any{}, nil, 403)
	if rb, _ := record(v110)["rollback"].(map[string]any); rb == nil || rb["to_version"] != "1.0.0" || len(rb["migrations"].([]any)) != 0 {
		t.Fatalf("rollback info: %v", record(v110)["rollback"])
	}

	// the previous version does not start (its program changed on disk):
	// 1.1.0 keeps running
	prog, _ := filepath.Glob(filepath.Join(e.app.Config.Get().Storage.Path, "sdk-packages", "installed", "example.hello", "1.0.0-*", "bin", "*", "example.hello"))
	if len(prog) != 1 {
		t.Fatalf("program of 1.0.0: %v", prog)
	}
	orig, err := os.ReadFile(prog[0])
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(prog[0], 0o700)
	if err := os.WriteFile(prog[0], append(slices.Clone(orig), 0), 0o700); err != nil {
		t.Fatal(err)
	}
	rollback(v110, 400)
	if record(v110)["state"] != "active" || record(v100)["state"] != "previous" || running() != "1.1.0" {
		t.Fatalf("after a failed going back: %v %v, running %q", record(v110)["state"], record(v100)["state"], running())
	}
	if err := os.WriteFile(prog[0], orig, 0o500); err != nil {
		t.Fatal(err)
	}

	// back to 1.0.0: it runs again, 1.1.0 is retired
	if rec := rollback(v110, 200); rec["state"] != "active" || rec["version"] != "1.0.0" || running() != "1.0.0" {
		t.Fatalf("went back: %v, running %q", rec, running())
	}
	if record(v110)["state"] != "retired" {
		t.Fatalf("1.1.0 after going back: %v", record(v110)["state"])
	}
	rollback(v100, 409) // only one step back

	// 1.1.0 again: its own directory; pruning the retired record keeps the
	// new installation and the package file both name
	again := install(helloPackageOf(t, "1.1.0", "1.1.0", false), map[string]any{})
	if _, err := e.app.DB.Exec(ctx, `UPDATE sdk_packages SET decided_at = now() - interval '400 days' WHERE id=$1`, v110); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, "sdk.packages.prune"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM sdk_packages WHERE id=$1`, v110).Scan(&n); err != nil || n != 0 {
		t.Fatalf("retired record pruned: %d %v", n, err)
	}
	var file string
	if err := e.app.DB.QueryRow(ctx, `SELECT sha256 FROM sdk_packages WHERE id=$1`, again).Scan(&file); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.app.Config.Get().Storage.Path, "sdk-packages", "files", file[:2], file+".ewp")); err != nil {
		t.Fatalf("the package file of the installed version: %v", err)
	}
	admin.must("POST", fmt.Sprintf("%s/%d/disable", base, again), nil, nil, 200)
	var rec map[string]any
	admin.must("POST", fmt.Sprintf("%s/%d/enable", base, again), nil, &rec, 200)
	if rec["state"] != "active" || running() != "1.1.0" {
		t.Fatalf("the installation after pruning: %v, running %q", rec, running())
	}

	// a version with migrations: its check also ran version 1.1.0 on the
	// migrated data (plan P5e), so going back is possible and tolerates
	// exactly that migration
	v120 := install(helloPackageOf(t, "1.2.0", "1.2.0", true), map[string]any{"data_change": true})
	rb := record(v120)["rollback"].(map[string]any)
	if len(rb["migrations"].([]any)) != 1 || rb["proven"] != true {
		t.Fatalf("rollback info with migrations: %v", rb)
	}
	if prev := record(v120)["verify"].(map[string]any)["previous"].(map[string]any); int64(prev["id"].(float64)) != again {
		t.Fatalf("the check went back to %v, not to %d", prev, again)
	}
	if rec := rollback(v120, 200); rec["version"] != "1.1.0" || running() != "1.1.0" {
		t.Fatalf("went back after proven migrations: %v, running %q", rec, running())
	}
	tol, _ := record(again)["tolerate_migrations"].([]any)
	if len(tol) != 1 || tol[0].(map[string]any)["name"] != "0001_notes.sql" {
		t.Fatalf("tolerated migrations of 1.1.0: %v", record(again)["tolerate_migrations"])
	}
	// switched off and on, it starts again with them
	admin.must("POST", fmt.Sprintf("%s/%d/disable", base, again), nil, nil, 200)
	admin.must("POST", fmt.Sprintf("%s/%d/enable", base, again), nil, nil, 200)
	if running() != "1.1.0" {
		t.Fatalf("1.1.0 switched on again: %q", running())
	}

	// not proven (the part going back failed): only through the backup
	v120b := install(helloPackageOf(t, "1.2.0", "1.2.0", true), map[string]any{"data_change": true})
	if _, err := e.app.DB.Exec(ctx, `UPDATE sdk_packages SET verify = jsonb_set(verify, '{result,rollback,passed}', 'false') WHERE id=$1`, v120b); err != nil {
		t.Fatal(err)
	}
	if rb := record(v120b)["rollback"].(map[string]any); rb["proven"] != false {
		t.Fatalf("rollback info, not proven: %v", rb)
	}
	rollback(v120b, 409)
	if running() != "1.2.0" {
		t.Fatalf("after a refused going back: %q", running())
	}
	// proven for another previous version: not proven either
	if _, err := e.app.DB.Exec(ctx, `UPDATE sdk_packages SET verify = jsonb_set(jsonb_set(verify, '{result,rollback,passed}', 'true'), '{previous,id}', '0') WHERE id=$1`, v120b); err != nil {
		t.Fatal(err)
	}
	rollback(v120b, 409)
}

// TestSDKRemove (plan P5d, part 3): removing stops an installed plugin and
// deletes its files and those of its previous version; its data stays,
// and it can be installed again.
func TestSDKRemove(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	e.app.Instance.StartSDKPlugins()
	const base = "/api/v1/admin/plugins/sdk/packages"
	install := func(data []byte) int64 {
		t.Helper()
		code, v := admin.upload2(t, base, "package", data)
		if code != 201 {
			t.Fatalf("submit: %d %v", code, v)
		}
		id := int64(v["id"].(float64))
		var rec map[string]any
		admin.must("POST", fmt.Sprintf("%s/%d/install", base, id), map[string]any{}, &rec, 200)
		if rec["state"] != "active" {
			t.Fatalf("install: %v", rec)
		}
		return id
	}
	loaded := func() bool { ok, _ := e.app.Instance.SDK.Loaded("example.hello"); return ok }
	installed := filepath.Join(e.app.Config.Get().Storage.Path, "sdk-packages", "installed", "example.hello", "*")
	v100 := install(helloPackage(t))
	v110 := install(helloPackageOf(t, "1.1.0", "1.1.0", false))
	// data of the plugin: a file in its own directory
	data := filepath.Join(e.app.Config.Get().Storage.Path, "sdk-plugins", "example.hello", "keep.txt")
	if err := os.WriteFile(data, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	// only instance administrators
	other := csUser(t, e, admin, "pkgremover", "core.plugins.manage")
	other.must("POST", fmt.Sprintf("%s/%d/remove", base, v110), map[string]any{}, nil, 403)
	admin.must("POST", fmt.Sprintf("%s/%d/remove", base, v100), map[string]any{}, nil, 409) // the previous version, not installed

	var rec map[string]any
	admin.must("POST", fmt.Sprintf("%s/%d/remove", base, v110), map[string]any{}, &rec, 200)
	if dirs, _ := filepath.Glob(installed); rec["state"] != "removed" || loaded() || len(dirs) != 0 {
		t.Fatalf("removed: %v, loaded %v, files %v", rec["state"], loaded(), dirs)
	}
	admin.must("GET", "/api/v1/x/example.hello/greeting", nil, nil, 404)
	if b, err := os.ReadFile(data); err != nil || string(b) != "data" {
		t.Fatalf("the plugin's data: %q %v", b, err)
	}
	admin.must("POST", fmt.Sprintf("%s/%d/remove", base, v110), map[string]any{}, nil, 409) // only once

	// installed again: it runs and finds its data
	install(helloPackageOf(t, "1.1.0", "1.1.0", false))
	if !loaded() {
		t.Fatal("installed again: not loaded")
	}
	if _, err := os.Stat(data); err != nil {
		t.Fatalf("the plugin's data after installing again: %v", err)
	}
}

// TestSDKInstallWhileSyncing: the sync of the installing process (here
// set off every 20 ms by notifications) never removes a plugin being
// installed or switched on, and never adds one being switched off.
func TestSDKInstallWhileSyncing(t *testing.T) {
	data := helloPackage(t)
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	e.app.Instance.StartSDKPlugins()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			_, _ = e.app.Instance.Shared.Exec(ctx, `SELECT pg_notify('ewiki_sdk_packages', 'test')`)
			time.Sleep(20 * time.Millisecond)
		}
	}()
	defer wg.Wait()
	defer stop()
	code, v := admin.upload2(t, "/api/v1/admin/plugins/sdk/packages", "package", data)
	if code != 201 {
		t.Fatalf("submit: %d %v", code, v)
	}
	id := int64(v["id"].(float64))
	var rec map[string]any
	admin.must("POST", fmt.Sprintf("/api/v1/admin/plugins/sdk/packages/%d/install", id), map[string]any{}, &rec, 200)
	if rec["state"] != "active" {
		t.Fatalf("installed while syncing: %v", rec)
	}
	for _, step := range []struct{ path, state string }{{"disable", "disabled"}, {"enable", "active"}} {
		admin.must("POST", fmt.Sprintf("/api/v1/admin/plugins/sdk/packages/%d/%s", id, step.path), map[string]any{}, &rec, 200)
		if rec["state"] != step.state {
			t.Fatalf("%s while syncing: %v", step.path, rec)
		}
		// a few more syncs: the plugin stays as the record says
		time.Sleep(200 * time.Millisecond)
		if loaded, _ := e.app.Instance.SDK.Loaded("example.hello"); loaded != (step.state == "active") {
			t.Fatalf("after %s the plugin is loaded: %v", step.path, loaded)
		}
	}
}

// keepNodeRunning has the simulated node report every few seconds until
// the test ends, as a running node does: a node counts only while it
// reported within two minutes, and checking a package can take longer
// than that on a busy machine.
func keepNodeRunning(t *testing.T, e *env, node string) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				_, _ = e.app.Instance.Shared.Exec(ctx, `UPDATE config_nodes SET seen_at = now() WHERE node = $1`, node)
			}
		}
	}()
	t.Cleanup(func() { stop(); <-done })
}
