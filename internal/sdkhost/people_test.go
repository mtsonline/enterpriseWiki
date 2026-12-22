//go:build linux

package sdkhost

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// fakePeople records what reaches the wiki's side.
type fakePeople struct {
	PeopleBackend
	q     PeopleQuery
	calls int
}

func (f *fakePeople) ListPeople(_ context.Context, q PeopleQuery, _ string, _ int64, size int) ([]*pluginv1.Person, error) {
	f.q, f.calls = q, f.calls+1
	out := make([]*pluginv1.Person, size)
	for i := range out {
		out[i] = &pluginv1.Person{Ref: &pluginv1.PersonRef{Id: int64(i + 1)}}
	}
	return out, nil
}

func (f *fakePeople) GetPerson(_ context.Context, q PeopleQuery, id int64) (*pluginv1.Person, error) {
	f.q, f.calls = q, f.calls+1
	// a backend that wrongly hands out an address
	return &pluginv1.Person{Ref: &pluginv1.PersonRef{Id: id, Email: "x@example.com"}, Emails: []string{"x@example.com"}}, nil
}

// TestPeopleChecks: the host refuses People calls without the confirmed
// grants, with invalid arguments or for other wikis before the wiki sees
// them, and tells the wiki which grants hold.
func TestPeopleChecks(t *testing.T) {
	ctx := context.Background()
	service := func(granted ...string) (*peopleService, *fakePeople) {
		f := &fakePeople{}
		return &peopleService{p: &Plugin{spec: Spec{ID: "acme.x", Granted: granted, People: f}}}, f
	}
	s, f := service()
	if _, err := s.GetPerson(ctx, &pluginv1.GetPersonRequest{Ref: &pluginv1.PersonRef{Id: 1}}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("without users.read: %v", err)
	}
	if f.calls != 0 {
		t.Fatalf("a refused call reached the wiki: %d", f.calls)
	}
	s, f = service("users.read")
	if _, err := s.ListGroups(ctx, &pluginv1.ListGroupsRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("groups without groups.read: %v", err)
	}
	if _, err := s.ListMembers(ctx, &pluginv1.ListMembersRequest{Group: &pluginv1.GroupRef{Id: 1}}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("members without groups.read: %v", err)
	}
	if f.calls != 0 {
		t.Fatal("a refused call reached the wiki")
	}
	// the plugin's account (no call token) reaches the wiki without a
	// person; without emails.read no address leaves, even from a backend
	// that hands one out
	p, err := s.GetPerson(ctx, &pluginv1.GetPersonRequest{Ref: &pluginv1.PersonRef{Id: 7}})
	if err != nil || f.q.Caller != nil || f.q.Emails || p.GetRef().GetEmail() != "" || len(p.GetEmails()) != 0 {
		t.Fatalf("plugin account: %v %+v %v", err, f.q, p)
	}
	for name, req := range map[string]*pluginv1.GetPersonRequest{
		"no id":       {Ref: &pluginv1.PersonRef{}},
		"other wiki":  {Ref: &pluginv1.PersonRef{Id: 1, Scope: &pluginv1.Scope{Instance: "wiki.example.com"}}},
		"negative id": {Ref: &pluginv1.PersonRef{Id: -1}},
	} {
		if _, err := s.GetPerson(ctx, req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, req := range map[string]*pluginv1.ListPeopleRequest{
		"page too large": {Query: "ab", Page: &pluginv1.PageRequest{Size: 101}},
		"bad cursor":     {Query: "ab", Page: &pluginv1.PageRequest{Cursor: "x"}},
		"long search":    {Query: strings.Repeat("a", 101)},
		"control":        {Query: "a\x00b"},
		"disabled":       {Query: "ab", IncludeDisabled: true},
	} {
		if _, err := s.ListPeople(ctx, req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if f.calls != 1 {
		t.Fatalf("invalid calls reached the wiki: %d", f.calls)
	}
	// a full page has a cursor, which leads on
	res, err := s.ListPeople(ctx, &pluginv1.ListPeopleRequest{Query: "ab", Page: &pluginv1.PageRequest{Size: 3}})
	if err != nil || res.GetPage().GetNextCursor() != "3" {
		t.Fatalf("page: %v %v", res, err)
	}
	// emails.read and groups.read are told to the wiki
	s, f = service("users.read", "emails.read")
	if p, err := s.GetPerson(ctx, &pluginv1.GetPersonRequest{Ref: &pluginv1.PersonRef{Id: 7}}); err != nil || !f.q.Emails || f.q.Groups || p.GetRef().GetEmail() == "" {
		t.Fatalf("grants told: %v %+v", err, f.q)
	}
	// the plugin's own data about people does not exist yet: said plainly
	if _, err := s.GetPersonData(ctx, &pluginv1.GetPersonDataRequest{}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("person data: %v", err)
	}
}
