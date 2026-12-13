package server_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// TestKeysInventory: the inventory of keys names the keys of the core and
// of plugins with the quantum traffic light, shows facts only (never a
// secret part) and needs the permission core.keys.view.
func TestKeysInventory(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	// a webhook (a column of secrets) and the key pair of the SAML service provider
	admin.must("POST", "/api/v1/admin/webhooks", map[string]any{"name": "All", "url": "https://hooks.example.com/in", "format": "json", "secret": "core-secret",
		"events": []string{"element.create"}}, nil, 201)
	newFakeSAML(t, e, nil)

	type item struct {
		ID        string `json:"id"`
		Owner     string `json:"owner"`
		Purpose   string `json:"purpose"`
		Algorithm string `json:"algorithm"`
		Store     string `json:"store"`
		Protected bool   `json:"protected"`
		Count     *int   `json:"count"`
		Expires   string `json:"expires"`
		Light     string `json:"light"`
		Advice    string `json:"advice"`
	}
	var inv struct {
		Items  []item         `json:"items"`
		Lights map[string]int `json:"lights"`
	}
	_, raw := admin.raw("/api/v1/admin/keys", nil)
	for _, secret := range []string{"core-secret", "PRIVATE KEY", "ews1:"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("the inventory shows a secret (%q): %s", secret, raw)
		}
	}
	admin.must("GET", "/api/v1/admin/keys", nil, &inv, 200)
	by := map[string]item{}
	for _, it := range inv.Items {
		by[it.ID] = it
	}
	if v := by["core/vault"]; v.Algorithm != "plain" || v.Store != "unsealed" || v.Light != "" || v.Advice != "keys.advice.vault_plain" {
		t.Fatalf("vault in the mode plain: %+v", v)
	}
	// hybrid; the key of the test versions is yellow with the note to replace it
	if l := by["core/license@1"]; l.Algorithm != "Ed25519 + ML-DSA-65" || l.Light != "yellow" || l.Store != "program" || l.Advice != "keys.advice.license_test" {
		t.Fatalf("license key: %+v", l)
	}
	if w := by["core/secrets.webhooks"]; w.Count == nil || *w.Count != 1 || w.Purpose != "keys.purpose.webhooks" || w.Protected || w.Light != "green" || w.Advice != "" {
		t.Fatalf("secrets of webhooks (plain is the chosen mode, no advice): %+v", w)
	}
	// keys with an entry of their own are not listed again as secrets
	for _, id := range []string{"core/secrets.signature_keys", "core/secrets.plugin_shib_sp", "core/secrets.plugin_smime_certs"} {
		if _, ok := by[id]; ok {
			t.Fatalf("%s listed twice", id)
		}
	}
	// RSA that decrypts assertions: red, from the plugin
	sp := by["auth.shib/sp"]
	if sp.Owner != "auth.shib" || sp.Light != "red" || !strings.HasPrefix(sp.Algorithm, "RSA-") || sp.Expires == "" || sp.Advice != "auth.shib.keys_sp_advice" {
		t.Fatalf("SAML key: %+v", sp)
	}
	if inv.Items[0].Light != "red" || inv.Lights["red"] < 1 || inv.Lights["yellow"] < 1 {
		t.Fatalf("red first, counted: %+v %v", inv.Items[0], inv.Lights)
	}

	// the permission: refused without it, allowed with it (a role)
	var u, role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "kim", "password": "Passw0rd!Passw0rd"}, &u, 201)
	kim := e.client()
	kim.login("kim", "Passw0rd!Passw0rd")
	if code := kim.do("GET", "/api/v1/admin/keys", nil, nil); code != 403 {
		t.Fatalf("without core.keys.view: %d", code)
	}
	if code := e.client().do("GET", "/api/v1/admin/keys", nil, nil); code != 401 {
		t.Fatalf("guest: %d", code)
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Key watch", "permissions": []string{"core.keys.view"}}, &role, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	kim.must("GET", "/api/v1/admin/keys", nil, &inv, 200)

	// the same facts as a CBOM (CycloneDX 1.7), for the permission to view
	var bom struct {
		BOMFormat   string `json:"bomFormat"`
		SpecVersion string `json:"specVersion"`
		Components  []struct {
			Name             string         `json:"name"`
			CryptoProperties map[string]any `json:"cryptoProperties"`
		} `json:"components"`
	}
	kim.must("GET", "/api/v1/admin/keys/cbom", nil, &bom, 200)
	names := map[string]bool{}
	for _, c := range bom.Components {
		names[c.Name] = true
	}
	if bom.BOMFormat != "CycloneDX" || bom.SpecVersion != "1.7" || !names["core/vault"] || !names["ML-DSA-65"] {
		t.Fatalf("cbom: %+v", bom)
	}
	var rawBOM json.RawMessage
	kim.must("GET", "/api/v1/admin/keys/cbom", nil, &rawBOM, 200)
	if strings.Contains(string(rawBOM), "PRIVATE KEY") || strings.Contains(string(rawBOM), "\"private\"") {
		t.Fatal("the CBOM holds a secret part")
	}
}
