package app

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestPersonDataReachesOnlyTheCaller: a plugin reaches the data of the
// person of the call only; never another person's, never without a
// signed-in person, never of another wiki.
func TestPersonDataReachesOnlyTheCaller(t *testing.T) {
	in := &Instance{sites: map[string]*App{"main": {Site: "main"}}}
	b := sdkPersonData{in: in}
	call := func(p *identity.Principal) sdkhost.PeopleQuery {
		return sdkhost.PeopleQuery{PluginID: "acme.x", Caller: &sdkhost.Caller{Site: "main", Identity: p}}
	}
	pia := call(&identity.Principal{UserID: 5})
	for name, c := range map[string]struct {
		q    sdkhost.PeopleQuery
		ref  *pluginv1.PersonRef
		want codes.Code
	}{
		"the caller, implied":   {pia, nil, codes.OK},
		"the caller, named":     {pia, &pluginv1.PersonRef{Id: 5}, codes.OK},
		"another person":        {pia, &pluginv1.PersonRef{Id: 6}, codes.PermissionDenied},
		"a person of elsewhere": {pia, &pluginv1.PersonRef{Id: 5, Scope: &pluginv1.Scope{Instance: "other.example.com"}}, codes.PermissionDenied},
		"a guest":               {call(nil), nil, codes.PermissionDenied},
		"no person (a job)":     {sdkhost.PeopleQuery{PluginID: "acme.x"}, nil, codes.FailedPrecondition},
	} {
		_, uid, err := b.person(c.q, c.ref)
		if status.Code(err) != c.want || (err == nil && uid != 5) {
			t.Errorf("%s: %v (account %d), want %v", name, err, uid, c.want)
		}
	}
}
