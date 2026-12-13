package auth_ldap

import "testing"

// TestPlaintext: passwords go over the network unencrypted only with
// ldap:// without StartTLS to another computer.
func TestPlaintext(t *testing.T) {
	for _, c := range []struct {
		url      string
		startTLS bool
		want     bool
	}{
		{"ldap://ldap.example.com:389", false, true},
		{"LDAP://ldap.example.com", false, true},
		{"ldap://10.0.0.5", false, true},
		{"ldap://ldap.example.com:389", true, false},
		{"ldaps://ldap.example.com:636", false, false},
		{"ldapi:///var/run/slapd/ldapi", false, false},
		{"ldap://localhost:389", false, false},
		{"ldap://127.0.0.1:389", false, false},
		{"ldap://[::1]:389", false, false},
		{"", false, false},
	} {
		if got := Plaintext(c.url, c.startTLS); got != c.want {
			t.Errorf("%q start_tls=%v: %v, want %v", c.url, c.startTLS, got, c.want)
		}
	}
}
