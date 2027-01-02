//go:build linux

package sdkhost

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Limits of one call to the People service.
const (
	peoplePageDefault = 50
	peoplePageMax     = 100
	maxIdentifier     = 320 // bytes: the longest e-mail address and then some
	maxSearch         = 100 // characters of a search
)

// peopleService is the People service of one run of the plugin
// (capability people@1, contract host_people.proto). It checks the
// grants and the arguments; who may see whom is the wiki's rule, applied
// by the PeopleBackend for the person of the call token.
type peopleService struct {
	pluginv1.UnimplementedPeopleServer
	p *Plugin
}

// errNoPersonData: this host keeps no data of plugins about people.
var errNoPersonData = status.Error(codes.Unimplemented, "the wiki does not keep data of plugins about people here")

// query checks the grants the call needs and finds whom it acts for.
func (s *peopleService) query(ctx context.Context, grants ...string) (PeopleQuery, PeopleBackend, error) {
	b := s.p.spec.People
	if b == nil {
		return PeopleQuery{}, nil, errNoBackend
	}
	for _, g := range grants {
		if !slices.Contains(s.p.spec.Granted, g) {
			return PeopleQuery{}, nil, status.Errorf(codes.PermissionDenied, "the administrator did not confirm the grant %s for this plugin", g)
		}
	}
	c, err := s.p.CallerOf(ctx)
	if err != nil {
		return PeopleQuery{}, nil, status.Error(codes.Unauthenticated, err.Error())
	}
	return PeopleQuery{PluginID: s.p.spec.ID, Caller: c, Emails: slices.Contains(s.p.spec.Granted, "emails.read"),
		Groups: slices.Contains(s.p.spec.Granted, "groups.read")}, b, nil
}

// localID returns the id of a reference to a person or group of this
// wiki. A reference to another wiki (federation, which this wiki does
// not have) finds nothing.
func localID(scope *pluginv1.Scope, id int64) (int64, error) {
	if scope.GetInstance() != "" {
		return 0, status.Error(codes.NotFound, "not found")
	}
	if id <= 0 {
		return 0, status.Error(codes.InvalidArgument, "the reference needs an id")
	}
	return id, nil
}

// cleanText checks a search or identifier: valid UTF-8, no control
// characters, within its limit.
func cleanText(v string, maxBytes, maxRunes int) (string, error) {
	v = strings.TrimSpace(v)
	switch {
	case len(v) > maxBytes || utf8.RuneCountInString(v) > maxRunes:
		return "", status.Errorf(codes.InvalidArgument, "at most %d characters", maxRunes)
	case !utf8.ValidString(v) || strings.ContainsFunc(v, unicode.IsControl):
		return "", status.Error(codes.InvalidArgument, "not a valid text")
	}
	return v, nil
}

// page reads a page request: the size (default 50, at most 100) and the
// cursor, which is the last id of the page before.
func page(p *pluginv1.PageRequest) (after int64, size int, err error) {
	size = int(p.GetSize())
	switch {
	case size == 0:
		size = peoplePageDefault
	case size < 0 || size > peoplePageMax:
		return 0, 0, status.Errorf(codes.InvalidArgument, "a page has between 1 and %d entries", peoplePageMax)
	}
	if c := p.GetCursor(); c != "" {
		after, err = strconv.ParseInt(c, 10, 64)
		if err != nil || after <= 0 {
			return 0, 0, status.Error(codes.InvalidArgument, "not a cursor of this list")
		}
	}
	return after, size, nil
}

// next is the cursor after a full page, empty after the last one.
func next(n, size int, last int64) *pluginv1.PageResponse {
	if n < size {
		return &pluginv1.PageResponse{}
	}
	return &pluginv1.PageResponse{NextCursor: strconv.FormatInt(last, 10)}
}

// withoutEmails removes the addresses of people unless the administrator
// confirmed emails.read: the backend leaves them out already, the host
// makes sure (defence in depth).
func withoutEmails(q PeopleQuery, people ...*pluginv1.Person) {
	if q.Emails {
		return
	}
	for _, p := range people {
		p.Emails = nil
		if p.GetRef() != nil {
			p.Ref.Email = ""
		}
	}
}

// Resolve finds a person by e-mail address, handle or reference.
func (s *peopleService) Resolve(ctx context.Context, req *pluginv1.ResolveRequest) (*pluginv1.Person, error) {
	q, b, err := s.query(ctx, "users.read")
	if err != nil {
		return nil, err
	}
	id, err := cleanText(req.GetIdentifier(), maxIdentifier, maxIdentifier)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "an e-mail address, handle or reference is needed")
	}
	res, err := b.Resolve(ctx, q, id)
	if err != nil {
		return nil, backendError(err)
	}
	withoutEmails(q, res)
	return res, nil
}

// GetPerson returns what the caller may see of a person.
func (s *peopleService) GetPerson(ctx context.Context, req *pluginv1.GetPersonRequest) (*pluginv1.Person, error) {
	q, b, err := s.query(ctx, "users.read")
	if err != nil {
		return nil, err
	}
	id, err := localID(req.GetRef().GetScope(), req.GetRef().GetId())
	if err != nil {
		return nil, err
	}
	res, err := b.GetPerson(ctx, q, id)
	if err != nil {
		return nil, backendError(err)
	}
	withoutEmails(q, res)
	return res, nil
}

// ListPeople lists the people the caller may find; with a group, its
// members (as ListMembers).
func (s *peopleService) ListPeople(ctx context.Context, req *pluginv1.ListPeopleRequest) (*pluginv1.ListPeopleResponse, error) {
	if req.GetGroup() != nil {
		if req.GetQuery() != "" || req.GetIncludeDisabled() {
			return nil, status.Error(codes.InvalidArgument, "the members of a group are listed without a search")
		}
		return s.ListMembers(ctx, &pluginv1.ListMembersRequest{Group: req.GetGroup(), Page: req.GetPage()})
	}
	if req.GetIncludeDisabled() {
		return nil, status.Error(codes.Unimplemented, "the wiki does not list disabled people to plugins")
	}
	q, b, err := s.query(ctx, "users.read")
	if err != nil {
		return nil, err
	}
	search, err := cleanText(req.GetQuery(), 4*maxSearch, maxSearch)
	if err != nil {
		return nil, err
	}
	after, size, err := page(req.GetPage())
	if err != nil {
		return nil, err
	}
	// federated: this wiki has no partner wikis, so only its own people
	list, err := b.ListPeople(ctx, q, search, after, size)
	if err != nil {
		return nil, backendError(err)
	}
	withoutEmails(q, list...)
	return &pluginv1.ListPeopleResponse{People: list, Page: next(len(list), size, lastPerson(list))}, nil
}

func lastPerson(list []*pluginv1.Person) int64 {
	if len(list) == 0 {
		return 0
	}
	return list[len(list)-1].GetRef().GetId()
}

// GetGroup returns a group the caller may see.
func (s *peopleService) GetGroup(ctx context.Context, req *pluginv1.GetGroupRequest) (*pluginv1.Group, error) {
	q, b, err := s.query(ctx, "groups.read")
	if err != nil {
		return nil, err
	}
	id, err := localID(req.GetRef().GetScope(), req.GetRef().GetId())
	if err != nil {
		return nil, err
	}
	res, err := b.GetGroup(ctx, q, id)
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}

// ListGroups lists the groups the caller may see.
func (s *peopleService) ListGroups(ctx context.Context, req *pluginv1.ListGroupsRequest) (*pluginv1.ListGroupsResponse, error) {
	q, b, err := s.query(ctx, "groups.read")
	if err != nil {
		return nil, err
	}
	search, err := cleanText(req.GetQuery(), 4*maxSearch, maxSearch)
	if err != nil {
		return nil, err
	}
	after, size, err := page(req.GetPage())
	if err != nil {
		return nil, err
	}
	list, err := b.ListGroups(ctx, q, search, after, size)
	if err != nil {
		return nil, backendError(err)
	}
	var last int64
	if len(list) > 0 {
		last = list[len(list)-1].GetRef().GetId()
	}
	return &pluginv1.ListGroupsResponse{Groups: list, Page: next(len(list), size, last)}, nil
}

// ListMembers lists the members of a group, as far as the caller may see
// them.
func (s *peopleService) ListMembers(ctx context.Context, req *pluginv1.ListMembersRequest) (*pluginv1.ListPeopleResponse, error) {
	q, b, err := s.query(ctx, "users.read", "groups.read")
	if err != nil {
		return nil, err
	}
	id, err := localID(req.GetGroup().GetScope(), req.GetGroup().GetId())
	if err != nil {
		return nil, err
	}
	after, size, err := page(req.GetPage())
	if err != nil {
		return nil, err
	}
	list, err := b.ListMembers(ctx, q, id, after, size)
	if err != nil {
		return nil, backendError(err)
	}
	withoutEmails(q, list...)
	return &pluginv1.ListPeopleResponse{People: list, Page: next(len(list), size, lastPerson(list))}, nil
}

// GetRole returns a role the caller may see (grant roles.read).
func (s *peopleService) GetRole(ctx context.Context, req *pluginv1.GetRoleRequest) (*pluginv1.Role, error) {
	q, b, err := s.query(ctx, "roles.read")
	if err != nil {
		return nil, err
	}
	if req.GetRef().GetId() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "a role is named by its id")
	}
	res, err := b.GetRole(ctx, q, req.GetRef().GetId())
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}

// ListRoles lists the roles the caller may see, with a search in their
// names.
func (s *peopleService) ListRoles(ctx context.Context, req *pluginv1.ListRolesRequest) (*pluginv1.ListRolesResponse, error) {
	q, b, err := s.query(ctx, "roles.read")
	if err != nil {
		return nil, err
	}
	search, err := cleanText(req.GetQuery(), 4*maxSearch, maxSearch)
	if err != nil {
		return nil, err
	}
	after, size, err := page(req.GetPage())
	if err != nil {
		return nil, err
	}
	list, err := b.ListRoles(ctx, q, search, after, size)
	if err != nil {
		return nil, backendError(err)
	}
	var last int64
	if len(list) > 0 {
		last = list[len(list)-1].GetRef().GetId()
	}
	return &pluginv1.ListRolesResponse{Roles: list, Page: next(len(list), size, last)}, nil
}

// ListRoleMembers lists the people with a role (directly or through a
// group), as far as the caller may see them (grants users.read and
// roles.read).
func (s *peopleService) ListRoleMembers(ctx context.Context, req *pluginv1.ListRoleMembersRequest) (*pluginv1.ListPeopleResponse, error) {
	q, b, err := s.query(ctx, "users.read", "roles.read")
	if err != nil {
		return nil, err
	}
	if req.GetRole().GetId() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "a role is named by its id")
	}
	after, size, err := page(req.GetPage())
	if err != nil {
		return nil, err
	}
	list, err := b.ListRoleMembers(ctx, q, req.GetRole().GetId(), after, size)
	if err != nil {
		return nil, backendError(err)
	}
	withoutEmails(q, list...)
	return &pluginv1.ListPeopleResponse{People: list, Page: next(len(list), size, lastPerson(list))}, nil
}

// personDataQuery finds whom a call about the plugin's data of a person
// acts for; the data are the plugin's own, so no grant is needed.
func (s *peopleService) personDataQuery(ctx context.Context) (PeopleQuery, PersonDataBackend, error) {
	b := s.p.spec.PersonData
	if b == nil {
		return PeopleQuery{}, nil, errNoPersonData
	}
	c, err := s.p.CallerOf(ctx)
	if err != nil {
		return PeopleQuery{}, nil, status.Error(codes.Unauthenticated, err.Error())
	}
	return PeopleQuery{PluginID: s.p.spec.ID, Caller: c}, b, nil
}

// GetPersonData reads the plugin's value of a key for the person of the
// call (person_data in the manifest).
func (s *peopleService) GetPersonData(ctx context.Context, req *pluginv1.GetPersonDataRequest) (*pluginv1.PersonData, error) {
	q, b, err := s.personDataQuery(ctx)
	if err != nil {
		return nil, err
	}
	return b.GetPersonData(ctx, q, req.GetPerson(), req.GetKey())
}

// PutPersonData writes the plugin's value of a key for the person of the
// call, optimistically (base_version).
func (s *peopleService) PutPersonData(ctx context.Context, req *pluginv1.PutPersonDataRequest) (*pluginv1.PersonData, error) {
	q, b, err := s.personDataQuery(ctx)
	if err != nil {
		return nil, err
	}
	return b.PutPersonData(ctx, q, req.GetPerson(), req.GetKey(), req.GetValueJson(), req.GetBaseVersion())
}
