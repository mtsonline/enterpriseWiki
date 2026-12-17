package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckConnections: a connection names its hosts, each a net target
// of the manifest; OAuth 2.0 addresses are https on those hosts; a key has
// none; the credential goes only into a header that is safe to fill; a
// connection of each person is described as personal data.
func TestCheckConnections(t *testing.T) {
	en := func(s string) *pluginv1.LocalizedText {
		return &pluginv1.LocalizedText{Text: map[string]string{"en": s}}
	}
	oauth := func() *pluginv1.ConnectionDef {
		return &pluginv1.ConnectionDef{Name: "crm", Label: en("CRM"), Kind: pluginv1.ConnectionDef_KIND_OAUTH2,
			AuthorizeUrl: "https://login.example.com/authorize", TokenUrl: "https://login.example.com/token",
			RevokeUrl: "https://login.example.com/revoke", Scopes: []string{"read", "contacts.write"},
			Hosts: []string{"login.example.com", "api.example.com"}, ApplyAs: "bearer"}
	}
	key := func() *pluginv1.ConnectionDef {
		return &pluginv1.ConnectionDef{Name: "maps", Label: en("Maps"), Kind: pluginv1.ConnectionDef_KIND_API_KEY,
			Hosts: []string{"maps.example.com:8443"}, ApplyAs: "X-Api-Key"}
	}
	mf := func(defs ...*pluginv1.ConnectionDef) *pluginv1.Manifest {
		return &pluginv1.Manifest{Id: "acme.x", Connections: defs, Grants: []*pluginv1.Grant{
			{Key: "net:login.example.com"}, {Key: "net:api.example.com:443"}, {Key: "net:maps.example.com:8443"}, {Key: "net:localhost:8180"}}}
	}
	perPerson := oauth()
	perPerson.PerPerson = true
	described := mf(perPerson)
	described.PersonalData = []*pluginv1.PersonalDataDef{{Name: "crm"}}
	local := oauth()
	local.AuthorizeUrl, local.TokenUrl, local.RevokeUrl, local.Hosts = "http://localhost:8180/auth", "http://localhost:8180/token", "", []string{"localhost:8180"}
	withAccount := oauth()
	withAccount.PerPerson, withAccount.AccountUrl, withAccount.AccountField = true, "https://api.example.com/me", "/data/id"
	accounted := mf(withAccount)
	accounted.PersonalData = []*pluginv1.PersonalDataDef{{Name: "crm"}}
	for name, m := range map[string]*pluginv1.Manifest{
		"OAuth 2.0 and a key":        mf(oauth(), key()),
		"a person's, described":      described,
		"a service on this computer": mf(local),
		"with the account's id":      accounted,
	} {
		if err := checkConnections(m); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	change := func(f func(d *pluginv1.ConnectionDef)) *pluginv1.Manifest {
		d := oauth()
		f(d)
		return mf(d)
	}
	// a person's connection, described, changed by f
	changeP := func(f func(d *pluginv1.ConnectionDef)) *pluginv1.Manifest {
		d := oauth()
		d.PerPerson = true
		f(d)
		m := mf(d)
		m.PersonalData = []*pluginv1.PersonalDataDef{{Name: "crm"}}
		return m
	}
	for name, m := range map[string]*pluginv1.Manifest{
		"bad name":                 change(func(d *pluginv1.ConnectionDef) { d.Name = "CRM!" }),
		"twice":                    mf(oauth(), oauth()),
		"no label":                 change(func(d *pluginv1.ConnectionDef) { d.Label = nil }),
		"no hosts":                 change(func(d *pluginv1.ConnectionDef) { d.Hosts = nil }),
		"host not a net target":    change(func(d *pluginv1.ConnectionDef) { d.Hosts = append(d.Hosts, "evil.example.net") }),
		"host with a path":         change(func(d *pluginv1.ConnectionDef) { d.Hosts = []string{"api.example.com/x"} }),
		"token elsewhere":          change(func(d *pluginv1.ConnectionDef) { d.TokenUrl = "https://evil.example.net/token" }),
		"authorize elsewhere":      change(func(d *pluginv1.ConnectionDef) { d.AuthorizeUrl = "https://evil.example.net/a" }),
		"plain http":               change(func(d *pluginv1.ConnectionDef) { d.TokenUrl = "http://login.example.com/token" }),
		"user in the address":      change(func(d *pluginv1.ConnectionDef) { d.TokenUrl = "https://u:p@login.example.com/token" }),
		"settings reference":       change(func(d *pluginv1.ConnectionDef) { d.TokenUrl = "https://login.example.com/{settings.t}/token" }),
		"no token address":         change(func(d *pluginv1.ConnectionDef) { d.TokenUrl = "" }),
		"bad scope":                change(func(d *pluginv1.ConnectionDef) { d.Scopes = []string{"a b"} }),
		"too many scopes":          change(func(d *pluginv1.ConnectionDef) { d.Scopes = strings.Fields(strings.Repeat("s ", 51)) }),
		"header Cookie":            change(func(d *pluginv1.ConnectionDef) { d.ApplyAs = "Cookie" }),
		"header Proxy-…":           change(func(d *pluginv1.ConnectionDef) { d.ApplyAs = "Proxy-Authorization" }),
		"header Ewiki-…":           change(func(d *pluginv1.ConnectionDef) { d.ApplyAs = "Ewiki-Connection" }),
		"no kind":                  change(func(d *pluginv1.ConnectionDef) { d.Kind = pluginv1.ConnectionDef_KIND_UNSPECIFIED }),
		"a key with addresses":     mf(func() *pluginv1.ConnectionDef { d := key(); d.TokenUrl = "https://maps.example.com:8443/t"; return d }()),
		"a person's, undescribed":  mf(perPerson),
		"account of the wiki":      change(func(d *pluginv1.ConnectionDef) { d.AccountUrl, d.AccountField = "https://api.example.com/me", "/id" }),
		"account url alone":        changeP(func(d *pluginv1.ConnectionDef) { d.AccountUrl = "https://api.example.com/me" }),
		"account elsewhere":        changeP(func(d *pluginv1.ConnectionDef) { d.AccountUrl, d.AccountField = "https://evil.example.net/me", "/id" }),
		"account field no pointer": changeP(func(d *pluginv1.ConnectionDef) { d.AccountUrl, d.AccountField = "https://api.example.com/me", "id" }),
		"a key with an account":    mf(func() *pluginv1.ConnectionDef { d := key(); d.AccountField = "/id"; return d }()),
	} {
		if err := checkConnections(m); err == nil {
			t.Errorf("%s is refused", name)
		}
	}
}
