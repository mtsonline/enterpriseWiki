package server_test

// Reading the packages of SDK plugins before installing them (sdk/pkg).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// inspectManifest is the manifest of the packages of these tests.
const inspectManifest = `manifest_version: "1"
id: acme.inspect
version: 2.1.0
name: {text: {en: Inspect, de: Prüfen}}
license: Apache-2.0
sdk: ">=1.0"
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
