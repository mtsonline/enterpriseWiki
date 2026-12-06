package config

import "testing"

// TestValidateKeyStore: the store of new keys and the connection to
// OpenBao are checked when the configuration is read: https (http only to
// the machine itself), an address without user, path or query, either a
// token file or AppRole, names that cannot leave the mount.
func TestValidateKeyStore(t *testing.T) {
	ok := OpenBao{Address: "https://openbao.example.com:8200", RoleID: "role"}
	for name, c := range map[string]struct {
		s    Secrets
		good bool
	}{
		"default":           {Secrets{}, true},
		"sealed":            {Secrets{KeyStore: "db-sealed"}, true},
		"openbao":           {Secrets{KeyStore: "openbao", OpenBao: ok}, true},
		"unknown store":     {Secrets{KeyStore: "hsm"}, false},
		"http elsewhere":    {Secrets{KeyStore: "openbao", OpenBao: OpenBao{Address: "http://openbao.example.com:8200", RoleID: "r"}}, false},
		"http loopback":     {Secrets{KeyStore: "openbao", OpenBao: OpenBao{Address: "http://127.0.0.1:8200", RoleID: "r"}}, true},
		"user in address":   {Secrets{KeyStore: "openbao", OpenBao: OpenBao{Address: "https://u:p@openbao.example.com", RoleID: "r"}}, false},
		"path in address":   {Secrets{KeyStore: "openbao", OpenBao: OpenBao{Address: "https://openbao.example.com/v1", RoleID: "r"}}, false},
		"no sign-in":        {Secrets{KeyStore: "openbao", OpenBao: OpenBao{Address: "https://openbao.example.com"}}, false},
		"both sign-ins":     {Secrets{KeyStore: "openbao", OpenBao: OpenBao{Address: "https://openbao.example.com", RoleID: "r", TokenFile: "/t"}}, false},
		"mount leaves":      {Secrets{KeyStore: "openbao", OpenBao: OpenBao{Address: "https://openbao.example.com", RoleID: "r", Mount: "../sys"}}, false},
		"prefix with slash": {Secrets{KeyStore: "openbao", OpenBao: OpenBao{Address: "https://openbao.example.com", RoleID: "r", KeyPrefix: "a/b"}}, false},
		"bad env name":      {Secrets{KeyStore: "openbao", OpenBao: OpenBao{Address: "https://openbao.example.com", RoleID: "r", SecretIDEnv: "x y"}}, false},
	} {
		err := validateKeyStore(c.s)
		if (err == nil) != c.good {
			t.Errorf("%s: %v", name, err)
		}
	}
}
