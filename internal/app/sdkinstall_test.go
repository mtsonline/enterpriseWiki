package app

import (
	"testing"

	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// TestCheckConfirmed: only grants and targets the package asks for; grants
// that see all data of an area only for signed packages.
func TestCheckConfirmed(t *testing.T) {
	view := func(level string) *SDKPackageView {
		return &SDKPackageView{Signature: pkg.Verdict{Level: level}, Grants: []SDKPackageGrant{
			{Key: "audit.write"}, {Key: "content.index"}, {Key: "net:api.example.com"}}}
	}
	cases := []struct {
		name  string
		level string
		in    SDKInstallInput
		ok    bool
	}{
		{"nothing", pkg.LevelUnsigned, SDKInstallInput{}, true},
		{"asked", pkg.LevelUnsigned, SDKInstallInput{Grants: []string{"audit.write"}, Net: []string{"api.example.com"}}, true},
		{"not asked", pkg.LevelUnsigned, SDKInstallInput{Grants: []string{"notify.send"}}, false},
		{"target as grant", pkg.LevelUnsigned, SDKInstallInput{Grants: []string{"net:api.example.com"}}, false},
		{"other target", pkg.LevelUnsigned, SDKInstallInput{Net: []string{"evil.example.com"}}, false},
		{"provider unsigned", pkg.LevelUnsigned, SDKInstallInput{Grants: []string{"content.index"}}, false},
		{"provider organization", pkg.LevelOrganization, SDKInstallInput{Grants: []string{"content.index"}}, true},
		{"provider official", pkg.LevelOfficial, SDKInstallInput{Grants: []string{"content.index"}}, true},
	}
	for _, c := range cases {
		if err := checkConfirmed(view(c.level), c.in); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
