package server_test

import (
	"slices"
	"testing"
)

// TestLDAPPlaintextWarning (decision of the project owner, 09.12.2026):
// the overview of the administration names an LDAP directory that is
// reached without TLS; with StartTLS or ldaps:// it does not.
func TestLDAPPlaintextWarning(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	plain := func() []string {
		var st struct {
			Plain []string `json:"auth_plaintext"`
		}
		admin.must("GET", "/api/v1/admin/status", nil, &st, 200)
		return st.Plain
	}
	if got := plain(); len(got) != 0 {
		t.Fatalf("without LDAP: %v", got)
	}
	e.setPluginSettings(t, "auth.ldap", map[string]any{"name": "Directory", "url": "ldap://ldap.example.com:389", "base_dn": "dc=example,dc=com"})
	if got := plain(); !slices.Contains(got, "Directory (ldap)") {
		t.Fatalf("LDAP without TLS not named: %v", got)
	}
	e.setPluginSettings(t, "auth.ldap", map[string]any{"name": "Directory", "url": "ldap://ldap.example.com:389", "start_tls": true, "base_dn": "dc=example,dc=com"})
	if got := plain(); len(got) != 0 {
		t.Fatalf("with StartTLS: %v", got)
	}
	e.setPluginSettings(t, "auth.ldap", map[string]any{"name": "Directory", "url": "ldaps://ldap.example.com:636", "base_dn": "dc=example,dc=com"})
	if got := plain(); len(got) != 0 {
		t.Fatalf("with ldaps: %v", got)
	}
}
