package sdkhost

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// fakeAccounts is a ConnectionsBackend that knows one person for every
// chat account.
type fakeAccounts struct {
	ConnectionsBackend
	asked int
}

func (f *fakeAccounts) ResolveAccount(context.Context, ConnectionQuery, string, string) (*pluginv1.PersonRef, *Call, error) {
	f.asked++
	who := &pluginv1.Principal{Kind: pluginv1.Principal_KIND_PERSON, Person: &pluginv1.PersonRef{Id: 7, Username: "pia"}}
	return &pluginv1.PersonRef{Id: 7, Username: "pia"}, &Call{RequestID: "r", Principal: who, Site: "main"}, nil
}

// TestResolveAccountOnlyInbound: the host asks for the person of a chat
// account only in a call of an inbound endpoint (KIND_SYSTEM), never in a
// call of a person or of the plugin itself; the token it gives ends
// within a minute and stands for the person the wiki named.
func TestResolveAccountOnlyInbound(t *testing.T) {
	ctx := context.Background()
	f := &fakeAccounts{}
	s := &connectionsService{p: &Plugin{spec: Spec{ID: "acme.chat", Connections: f, Limits: Limits{CallTokenTTL: 5 * time.Minute}}}}
	s.p.tokens = map[string]caller{
		"person": {Caller: Caller{Principal: &pluginv1.Principal{Kind: pluginv1.Principal_KIND_PERSON}, Site: "main"}, expires: time.Now().Add(time.Minute)},
		"system": {Caller: Caller{Principal: &pluginv1.Principal{Kind: pluginv1.Principal_KIND_SYSTEM, System: "acme.chat.hook"}, Site: "main"}, expires: time.Now().Add(time.Minute)},
	}
	with := func(tok string) context.Context {
		if tok == "" {
			return ctx
		}
		return metadata.NewIncomingContext(ctx, metadata.Pairs(CallTokenHeader, tok))
	}
	req := &pluginv1.ResolveAccountRequest{Name: "account", Account: "sub-1"}
	for _, tok := range []string{"", "person"} {
		if _, err := s.ResolveAccount(with(tok), req); status.Code(err) != codes.PermissionDenied {
			t.Errorf("token %q: %v", tok, err)
		}
	}
	if f.asked != 0 {
		t.Fatal("the wiki was asked outside an inbound endpoint")
	}
	res, err := s.ResolveAccount(with("system"), req)
	if err != nil || res.GetPerson().GetUsername() != "pia" {
		t.Fatalf("in an inbound endpoint: %v %v", res, err)
	}
	if d := time.Until(res.GetContext().GetDeadline().AsTime()); d > time.Minute || d <= 0 {
		t.Fatalf("the token lasts %v", d)
	}
	c, err := s.p.callerOfToken(res.GetContext().GetCallToken())
	if err != nil || c.Principal.GetPerson().GetUsername() != "pia" {
		t.Fatalf("the token stands for %v %v", c, err)
	}
}
