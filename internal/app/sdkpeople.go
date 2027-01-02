package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// sdkPeople answers the SDK plugins' calls to the People service with
// exactly the rules the wiki applies to the person of the call token
// (an API key's limits and --as hold, because the call token carries the
// identity of the request):
//
//   - a card (GetPerson, Resolve) as on the person page (auth.Person):
//     core.people.view and a list scope, counted against
//     core.people.views_per_hour, the e-mail address only where the person
//     may see it and the administrator confirmed emails.read;
//   - lists of people (ListPeople, ListMembers) only with the reference,
//     as the user search of the dialogs (core.users.lookup): no card, no
//     address; the members of a group only with core.groups.manage, as in
//     the administration;
//   - groups as GET /api/v1/groups lists them (auth.ListGroups).
//
// Without a person (the plugin's account) nobody is found. What the
// caller may not see answers like what does not exist.
type sdkPeople struct{ in *Instance }

// errNobody is the answer for whatever the caller may not see.
var errNobody = status.Error(codes.NotFound, "not found")

// lookupMin is the shortest search of a list of people, as in the user
// search of the dialogs: nobody walks through all people page by page
// without core.users.manage.
const lookupMin = 2

// as returns the site of the call and a context that acts for its person
// on that site; ok is false for the plugin's account or an unknown site.
func (b sdkPeople) as(ctx context.Context, q sdkhost.PeopleQuery) (*App, *identity.Principal, context.Context, bool) {
	if q.Caller == nil {
		return nil, nil, nil, false
	}
	p, ok := q.Caller.Identity.(*identity.Principal)
	a := b.in.Site(q.Caller.Site)
	if !ok || p == nil || a == nil {
		return nil, nil, nil, false
	}
	ctx = identity.With(identity.WithScope(identity.WithSite(ctx, a.Site), a.Scope), p)
	return a, p, ctx, true
}

// grpcError turns the wiki's answers into gRPC codes; a refusal of the
// person (401, 403) is "not found" too, so a plugin learns nothing about
// people its caller may not see.
func grpcError(err error) error {
	code, _, msg := apperr.Status(err)
	switch code {
	case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
		return errNobody
	case http.StatusTooManyRequests:
		return status.Error(codes.ResourceExhausted, msg)
	case http.StatusBadRequest:
		return status.Error(codes.InvalidArgument, msg)
	}
	return err
}

// GetPerson returns the card of a person the caller may open.
func (b sdkPeople) GetPerson(ctx context.Context, q sdkhost.PeopleQuery, id int64) (*pluginv1.Person, error) {
	a, _, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNobody
	}
	x, err := a.Auth.Person(ctx, id)
	if err != nil {
		return nil, grpcError(err)
	}
	out := &pluginv1.Person{Ref: &pluginv1.PersonRef{Id: x.ID, Username: x.Handle, DisplayName: x.DisplayName}, Language: x.Language, TimeZone: x.TimeZone}
	if q.Emails && x.Email != "" {
		out.Ref.Email = strings.ToLower(x.Email)
		out.Emails = []string{out.Ref.Email}
	}
	// the card without the photo (a file of the wiki, not data for plugins)
	card := map[string]string{}
	for k, v := range x.Card {
		if k != "photo" {
			card[k] = v
		}
	}
	raw, err := json.Marshal(card)
	if err != nil {
		return nil, err
	}
	out.ProfileJson = string(raw)
	return out, nil
}

// Resolve finds a person by reference ("ewiki:user:42"), confirmed e-mail
// address (stored in lower case; only with emails.read and only an address the caller may see, so that
// nobody learns whose an address is) or handle ("name@provider", or a
// user name that only one account has), then answers as GetPerson.
func (b sdkPeople) Resolve(ctx context.Context, q sdkhost.PeopleQuery, identifier string) (*pluginv1.Person, error) {
	a, _, actx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNobody
	}
	if rest, ok := strings.CutPrefix(identifier, "ewiki:user:"); ok {
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil || id <= 0 {
			return nil, errNobody
		}
		return b.GetPerson(ctx, q, id)
	}
	if addr, err := auth.NormalizeEmail(identifier); q.Emails && err == nil && addr != "" {
		var id int64
		var hidden bool
		err := a.DB.QueryRow(actx, `SELECT u.id, COALESCE(u.profile->>'email_hidden', '') = 'true' FROM user_emails e JOIN users u ON u.id = e.user_id
			WHERE e.email = $1 AND e.verified AND u.kind = 'person'`, addr).Scan(&id, &hidden)
		switch {
		case err == nil:
			if !a.Auth.EmailVisible(actx, id, hidden) {
				return nil, errNobody
			}
			return b.GetPerson(ctx, q, id)
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, err
		}
	}
	// a handle, or a user name that exactly one account has
	rows, err := a.DB.Query(actx, `SELECT id FROM users WHERE kind = 'person'
		AND (lower(username || '@' || provider) = lower($1) OR lower(username) = lower($1)) ORDER BY id LIMIT 2`, identifier)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	if len(ids) != 1 {
		return nil, errNobody
	}
	return b.GetPerson(ctx, q, ids[0])
}

// ListPeople lists the active people the caller may find, as the user
// search of the dialogs does: everybody with core.users.list_all, else
// the members of the own groups (core.users.list_own) and themselves.
func (b sdkPeople) ListPeople(ctx context.Context, q sdkhost.PeopleQuery, search string, after int64, size int) ([]*pluginv1.Person, error) {
	a, p, ctx, ok := b.as(ctx, q)
	if !ok {
		return []*pluginv1.Person{}, nil
	}
	scope := auth.ListScope(p, "users")
	if scope == auth.ListNone {
		return []*pluginv1.Person{}, nil
	}
	if len([]rune(search)) < lookupMin && !perm.HasP(p, "core.users.manage") {
		return nil, status.Errorf(codes.InvalidArgument, "a search of at least %d characters is needed", lookupMin)
	}
	like := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(search)
	rows, err := a.DB.Query(ctx, `SELECT id, username || '@' || provider, display_name FROM users u
		WHERE NOT disabled AND kind = 'person' AND id > $4
		AND ($1 = '' OR username ILIKE $1 || '%' OR username || '@' || provider ILIKE $1 || '%' OR display_name ILIKE '%' || $1 || '%')
		AND ($2 OR u.id = $3 OR EXISTS (SELECT 1 FROM user_groups x JOIN user_groups y ON x.group_id = y.group_id WHERE x.user_id = u.id AND y.user_id = $3))
		ORDER BY id LIMIT $5`, like, scope == auth.ListAll, p.ID(), after, size)
	if err != nil {
		return nil, err
	}
	return collectRefs(rows)
}

// collectRefs reads rows of id, handle and name into people with only
// their reference.
func collectRefs(rows pgx.Rows) ([]*pluginv1.Person, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*pluginv1.Person, error) {
		ref := &pluginv1.PersonRef{}
		err := r.Scan(&ref.Id, &ref.Username, &ref.DisplayName)
		return &pluginv1.Person{Ref: ref}, err
	})
}

// groups lists the groups the caller may see (auth.ListGroups); the
// member counts only with core.groups.manage, as there.
func (b sdkPeople) groups(ctx context.Context, a *App) ([]*pluginv1.Group, error) {
	v, err := a.Auth.ListGroups(ctx)
	if err != nil {
		code, _, _ := apperr.Status(err)
		if code == http.StatusForbidden || code == http.StatusUnauthorized {
			return []*pluginv1.Group{}, nil
		}
		return nil, err
	}
	var out []*pluginv1.Group
	switch list := v.(type) {
	case []auth.Group: // with core.groups.manage
		for _, g := range list {
			out = append(out, &pluginv1.Group{Ref: &pluginv1.GroupRef{Id: g.ID, Name: g.Name}, Description: g.Description, MemberCount: int64(g.Members)})
		}
	case []auth.GroupName:
		for _, g := range list {
			out = append(out, &pluginv1.Group{Ref: &pluginv1.GroupRef{Id: g.ID, Name: g.Name}, Description: g.Description})
		}
	default:
		return nil, errors.New("unexpected list of groups")
	}
	return out, nil
}

// GetGroup returns a group the caller may see.
func (b sdkPeople) GetGroup(ctx context.Context, q sdkhost.PeopleQuery, id int64) (*pluginv1.Group, error) {
	a, _, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNobody
	}
	list, err := b.groups(ctx, a)
	if err != nil {
		return nil, err
	}
	for _, g := range list {
		if g.GetRef().GetId() == id {
			return g, nil
		}
	}
	return nil, errNobody
}

// ListGroups lists the groups the caller may see, ordered by id, with a
// search in their names.
func (b sdkPeople) ListGroups(ctx context.Context, q sdkhost.PeopleQuery, search string, after int64, size int) ([]*pluginv1.Group, error) {
	a, _, ctx, ok := b.as(ctx, q)
	if !ok {
		return []*pluginv1.Group{}, nil
	}
	list, err := b.groups(ctx, a)
	if err != nil {
		return nil, err
	}
	search = strings.ToLower(search)
	out := []*pluginv1.Group{}
	for _, g := range sortedGroups(list) {
		if g.GetRef().GetId() > after && strings.Contains(strings.ToLower(g.GetRef().GetName()), search) {
			out = append(out, g)
			if len(out) == size {
				break
			}
		}
	}
	return out, nil
}

// sortedGroups orders groups by id (the cursor of the pages).
func sortedGroups(list []*pluginv1.Group) []*pluginv1.Group {
	out := slices.Clone(list)
	slices.SortFunc(out, func(x, y *pluginv1.Group) int { return cmp.Compare(x.GetRef().GetId(), y.GetRef().GetId()) })
	return out
}

// ListMembers lists the active members of a group the caller may see,
// only with core.groups.manage (as in the administration).
func (b sdkPeople) ListMembers(ctx context.Context, q sdkhost.PeopleQuery, group, after int64, size int) ([]*pluginv1.Person, error) {
	a, _, actx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNobody
	}
	if _, err := b.GetGroup(ctx, q, group); err != nil {
		return nil, err
	}
	ids, err := a.Auth.GroupMembers(actx, group)
	if err != nil {
		return nil, grpcError(err)
	}
	rows, err := a.DB.Query(actx, `SELECT id, username || '@' || provider, display_name FROM users
		WHERE id = ANY($1) AND id > $2 AND NOT disabled AND kind = 'person' ORDER BY id LIMIT $3`, ids, after, size)
	if err != nil {
		return nil, err
	}
	return collectRefs(rows)
}

// roles lists the roles the caller may see (auth.ListRoles: all with
// core.roles.list_all, else their own); the member counts only with
// core.roles.manage, as there.
func (b sdkPeople) roles(ctx context.Context, a *App) ([]*pluginv1.Role, error) {
	v, err := a.Auth.ListRoles(ctx)
	if err != nil {
		code, _, _ := apperr.Status(err)
		if code == http.StatusForbidden || code == http.StatusUnauthorized {
			return []*pluginv1.Role{}, nil
		}
		return nil, err
	}
	var out []*pluginv1.Role
	switch list := v.(type) {
	case []auth.Role: // with core.roles.manage
		for _, r := range list {
			out = append(out, &pluginv1.Role{Ref: &pluginv1.RoleRef{Id: r.ID, Name: r.Name}, Description: r.Description, MemberCount: int64(r.Members)})
		}
	case []auth.RoleName:
		for _, r := range list {
			out = append(out, &pluginv1.Role{Ref: &pluginv1.RoleRef{Id: r.ID, Name: r.Name}, Description: r.Description})
		}
	default:
		return nil, errors.New("unexpected list of roles")
	}
	slices.SortFunc(out, func(x, y *pluginv1.Role) int { return cmp.Compare(x.GetRef().GetId(), y.GetRef().GetId()) })
	return out, nil
}

// GetRole returns a role the caller may see.
func (b sdkPeople) GetRole(ctx context.Context, q sdkhost.PeopleQuery, id int64) (*pluginv1.Role, error) {
	a, _, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNobody
	}
	list, err := b.roles(ctx, a)
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		if r.GetRef().GetId() == id {
			return r, nil
		}
	}
	return nil, errNobody
}

// ListRoles lists the roles the caller may see, ordered by id, with a
// search in their names.
func (b sdkPeople) ListRoles(ctx context.Context, q sdkhost.PeopleQuery, search string, after int64, size int) ([]*pluginv1.Role, error) {
	a, _, ctx, ok := b.as(ctx, q)
	if !ok {
		return []*pluginv1.Role{}, nil
	}
	list, err := b.roles(ctx, a)
	if err != nil {
		return nil, err
	}
	search = strings.ToLower(search)
	out := []*pluginv1.Role{}
	for _, r := range list {
		if r.GetRef().GetId() > after && strings.Contains(strings.ToLower(r.GetRef().GetName()), search) {
			out = append(out, r)
			if len(out) == size {
				break
			}
		}
	}
	return out, nil
}

// ListRoleMembers lists the active people with a role the caller may see,
// directly or through a group, only with core.roles.manage (as in the
// administration).
func (b sdkPeople) ListRoleMembers(ctx context.Context, q sdkhost.PeopleQuery, role, after int64, size int) ([]*pluginv1.Person, error) {
	a, _, actx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNobody
	}
	if _, err := b.GetRole(ctx, q, role); err != nil {
		return nil, err
	}
	ids, err := a.Auth.RoleMembers(actx, role)
	if err != nil {
		return nil, grpcError(err)
	}
	rows, err := a.DB.Query(actx, `SELECT id, username || '@' || provider, display_name FROM users
		WHERE id = ANY($1) AND id > $2 AND NOT disabled AND kind = 'person' ORDER BY id LIMIT $3`, ids, after, size)
	if err != nil {
		return nil, err
	}
	return collectRefs(rows)
}
