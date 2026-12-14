package app

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestConnectionRules: the path a person returns to after a sign-in stays
// on this site; the access goes only to the hosts of its connection; a
// person's connection is reached only in that person's call.
func TestConnectionRules(t *testing.T) {
	for p, ok := range map[string]bool{
		"/app/profile": true, "/app/profile?x=1#top": true, "/e/12": true,
		"": false, "app/profile": false, "//evil.example.net/x": false, "/\\evil.example.net": false,
		"https://evil.example.net": false, "/app/\x00": false, "/a\\b": false,
	} {
		if localPath(p) != ok {
			t.Errorf("localPath(%q) = %v", p, !ok)
		}
	}
	d := &pluginv1.ConnectionDef{Hosts: []string{"api.example.com", "login.example.com:8443"}}
	for hp, ok := range map[[2]string]bool{
		{"api.example.com", "443"}: true, {"login.example.com", "8443"}: true, {"API.example.com", "443"}: true,
		{"api.example.com", "80"}: false, {"login.example.com", "443"}: false, {"evil.example.net", "443"}: false,
	} {
		if connectionHost(d, hp[0], hp[1]) != ok {
			t.Errorf("connectionHost(%v) = %v", hp, !ok)
		}
	}
	b := sdkConnections{in: &Instance{sites: map[string]*App{"main": {Site: "main"}}}}
	call := func(p *identity.Principal) sdkhost.ConnectionQuery {
		return sdkhost.ConnectionQuery{PluginID: "acme.x", Caller: &sdkhost.Caller{Site: "main", Identity: p}}
	}
	for name, c := range map[string]struct {
		q    sdkhost.ConnectionQuery
		want codes.Code
	}{
		"a person":          {call(&identity.Principal{UserID: 5}), codes.OK},
		"a guest":           {call(nil), codes.PermissionDenied},
		"no person (a job)": {sdkhost.ConnectionQuery{PluginID: "acme.x"}, codes.FailedPrecondition},
	} {
		if _, _, err := b.person(c.q); status.Code(err) != c.want {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}
