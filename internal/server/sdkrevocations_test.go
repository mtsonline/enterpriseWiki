package server_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// TestSDKRevocations (plan P5b, part 3): the wiki takes a revocation list
// signed by the project, never an older one; installed plugins on it are
// switched off (their data stays) and cannot be switched on; a revoked
// version or key is refused when a package is read; only instance
// administrators.
func TestSDKRevocations(t *testing.T) {
	project, partner, stranger := newPackageKey(t), newPackageKey(t), newPackageKey(t)
	old := sdkplugins.OfficialPackageKeys
	sdkplugins.OfficialPackageKeys = []pkg.PublicKey{project.Public()}
	t.Cleanup(func() { sdkplugins.OfficialPackageKeys = old })
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	e.app.Instance.StartSDKPlugins()
	const base = "/api/v1/admin/plugins/sdk"
	list := func(key *pkg.PrivateKey, serial int64, entries ...pkg.Revocation) []byte {
		t.Helper()
		b, err := pkg.Revoke(key, serial, time.Now(), entries)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	take := func(c *client, data []byte) (int, map[string]any) {
		t.Helper()
		return c.upload2(t, base+"/revocations", "list", data)
	}
	var have struct {
		Serial  int64 `json:"serial"`
		Entries []any `json:"entries"`
	}
	admin.must("GET", base+"/revocations", nil, &have, 200)
	if have.Serial != 0 || len(have.Entries) != 0 {
		t.Fatalf("before any list: %+v", have)
	}

	// an installed plugin
	code, v := admin.upload2(t, base+"/packages", "package", helloPackage(t))
	if code != 201 {
		t.Fatalf("submit: %d %v", code, v)
	}
	id := int64(v["id"].(float64))
	admin.must("POST", fmt.Sprintf("%s/packages/%d/install", base, id), map[string]any{}, nil, 200)
	loaded := func() bool { ok, _ := e.app.Instance.SDK.Loaded("example.hello"); return ok }
	if !loaded() {
		t.Fatal("installed: not loaded")
	}

	// only instance administrators; only lists of the project
	other := csUser(t, e, admin, "revoker", "core.plugins.manage")
	if code, _ := take(other, list(project, 1)); code != 403 {
		t.Fatalf("not an instance administrator: %d", code)
	}
	if code, v := take(admin, list(stranger, 1, pkg.Revocation{Plugin: "example.hello", Reason: "broken"})); code != 400 || !strings.Contains(fmt.Sprint(v), "not signed with a key of the project") {
		t.Fatalf("a list of another key: %d %v", code, v)
	}
	tampered := bytes.Replace(list(project, 1, pkg.Revocation{Plugin: "example.other", Reason: "broken"}), []byte("example.other"), []byte("example.elsewh"), 1)
	if code, _ := take(admin, tampered); code != 400 {
		t.Fatalf("a changed list: %d", code)
	}

	// list 2 revokes the installed version: it is switched off at once
	code, v = take(admin, list(project, 2, pkg.Revocation{Plugin: "example.hello", Versions: []string{"1.0.0"}, Reason: "leaks data"}))
	if code != 200 || fmt.Sprint(v["switched_off"]) != "[example.hello]" {
		t.Fatalf("taking list 2: %d %v", code, v)
	}
	if loaded() {
		t.Fatal("a revoked plugin still runs")
	}
	rec, err := e.app.SDKPackage(context.Background(), id)
	if err != nil || rec.State != "disabled" || !strings.Contains(rec.Reason, "leaks data") {
		t.Fatalf("the record: %+v %v", rec, err)
	}
	if code := admin.do("POST", fmt.Sprintf("%s/packages/%d/enable", base, id), map[string]any{}, nil); code != 400 {
		t.Fatalf("switching a revoked plugin on: %d", code)
	}
	if code, v := admin.upload2(t, base+"/packages", "package", helloPackage(t)); code != 400 || !strings.Contains(fmt.Sprint(v), "revoked") {
		t.Fatalf("handing in a revoked version: %d %v", code, v)
	}
	// never back to an older list, nor the same again
	for _, s := range []int64{1, 2} {
		if code, _ := take(admin, list(project, s)); code != 409 {
			t.Fatalf("list %d after list 2: %d", s, code)
		}
	}
	admin.must("GET", base+"/revocations", nil, &have, 200)
	if have.Serial != 2 || len(have.Entries) != 1 {
		t.Fatalf("the list the wiki has: %+v", have)
	}

	// a revoked key: a package of the partner is refused
	endorsed, err := pkg.Endorse(project, "Example Partner", partner.Public(), []string{"acme"}, time.Now().AddDate(0, 1, 0))
	if err != nil {
		t.Fatal(err)
	}
	signed := signPackage(t, packageOf(t, map[string]string{"plugin.yaml": inspectManifest, "bin/linux-amd64/acme.inspect": "\x7fELF"}), partner, endorsed)
	if code, _ := admin.inspect(t, "package", signed); code != 200 {
		t.Fatalf("the partner's package before: %d", code)
	}
	if code, _ := take(admin, list(project, 3, pkg.Revocation{Key: partner.Public().ID(), Reason: "key lost"})); code != 200 {
		t.Fatalf("taking list 3: %d", code)
	}
	if code, v := admin.inspect(t, "package", signed); code != 400 || !strings.Contains(fmt.Sprint(v), "key lost") {
		t.Fatalf("the partner's package after: %d %v", code, v)
	}
	// list 3 no longer names the hello version: it can run again
	admin.must("POST", fmt.Sprintf("%s/packages/%d/enable", base, id), map[string]any{}, nil, 200)
	if !loaded() {
		t.Fatal("no longer revoked: not loaded again")
	}
}
