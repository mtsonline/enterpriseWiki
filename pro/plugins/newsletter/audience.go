package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Recipients from the wiki: people, groups and roles an issue goes to besides
// the contacts. The host answers every question about them as the person
// who asks may see them (People with the call token), so a manager adds
// only people and groups they see, and an issue reaches only the members
// its sender sees. Their addresses become contacts with the source "wiki"
// when an issue is sent; an address that left the newsletter stays out.

// consentWiki is the version of what applies to recipients from the wiki:
// a manager of the newsletter chose them (internal news, for example).
const consentWiki = "wiki-1"

// audienceEntry is a person or group of the wiki the newsletter goes to.
type audienceEntry struct {
	Kind  string `json:"kind"`
	ID    int64  `json:"id"`
	Label string `json:"label"`
}

// listAudience lists the people and groups of the newsletter.
func listAudience(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	list, err := audienceOf(r.Context(), db, siteOf(r), nl)
	if err != nil {
		dbError(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"audience": list})
}

func audienceOf(ctx context.Context, db *sql.DB, st string, nl int64) ([]audienceEntry, error) {
	rows, err := db.QueryContext(ctx, `SELECT kind, ref, label FROM audience WHERE site = $1 AND newsletter = $2 ORDER BY kind, label, ref LIMIT 1000`, st, nl)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []audienceEntry{}
	for rows.Next() {
		var e audienceEntry
		if err := rows.Scan(&e.Kind, &e.ID, &e.Label); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// addAudience adds a person (by e-mail address or user name) or a group
// (by its name) as the person who asks may see them.
func (n *newsletter) addAudience(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(in.Name)
	ctx := plugin.ForCall(r.Context())
	var e audienceEntry
	switch in.Kind {
	case "person":
		p, err := n.host.People.Resolve(ctx, &pluginv1.ResolveRequest{Identifier: name})
		if err != nil {
			peopleError(w, err)
			return
		}
		e = audienceEntry{Kind: "person", ID: p.GetRef().GetId(), Label: p.GetRef().GetDisplayName()}
	case "group":
		g, err := n.groupNamed(ctx, name)
		if err != nil {
			peopleError(w, err)
			return
		}
		e = audienceEntry{Kind: "group", ID: g.GetRef().GetId(), Label: g.GetRef().GetName()}
	case "role":
		role, err := n.roleNamed(ctx, name)
		if err != nil {
			peopleError(w, err)
			return
		}
		e = audienceEntry{Kind: "role", ID: role.GetRef().GetId(), Label: role.GetRef().GetName()}
	default:
		http.Error(w, "kind is person, group or role", http.StatusBadRequest)
		return
	}
	if e.ID <= 0 {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	call := plugin.Call(r.Context())
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO audience (site, newsletter, kind, ref, label, added_by) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (site, newsletter, kind, ref) DO UPDATE SET label = EXCLUDED.label`, site(call), nl, e.Kind, e.ID, e.Label, personID(call)); err != nil {
			return err
		}
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.audience.add", nl, map[string]any{"kind": e.Kind, "id": e.ID})
	})
	if err != nil {
		dbError(w)
		return
	}
	writeJSON(w, http.StatusCreated, e)
}

// removeAudience removes a person or group; contacts made from it stay
// until they leave or a manager removes them.
func removeAudience(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	kind := r.PathValue("kind")
	ref, ok := pathID(w, r, "ref")
	if !ok {
		return
	}
	call := plugin.Call(r.Context())
	found := false
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `DELETE FROM audience WHERE site = $1 AND newsletter = $2 AND kind = $3 AND ref = $4`, site(call), nl, kind, ref)
		if err != nil {
			return err
		}
		if k, _ := res.RowsAffected(); k == 0 {
			return nil
		}
		found = true
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.audience.remove", nl, map[string]any{"kind": kind, "id": ref})
	})
	switch {
	case err != nil:
		dbError(w)
	case !found:
		http.Error(w, "not found", http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// groupNamed finds the group with exactly this name among those the
// person may see.
func (n *newsletter) groupNamed(ctx context.Context, name string) (*pluginv1.Group, error) {
	cursor := ""
	for range 20 { // at most 20 pages of groups that contain the name
		res, err := n.host.People.ListGroups(ctx, &pluginv1.ListGroupsRequest{Query: name, Page: &pluginv1.PageRequest{Size: 100, Cursor: cursor}})
		if err != nil {
			return nil, err
		}
		for _, g := range res.GetGroups() {
			if strings.EqualFold(g.GetRef().GetName(), name) {
				return g, nil
			}
		}
		if cursor = res.GetPage().GetNextCursor(); cursor == "" {
			break
		}
	}
	return nil, status.Error(codes.NotFound, "no such group")
}

// roleNamed finds the role with exactly this name among those the person
// may see (grant roles.read).
func (n *newsletter) roleNamed(ctx context.Context, name string) (*pluginv1.Role, error) {
	cursor := ""
	for range 20 { // at most 20 pages of roles that contain the name
		res, err := n.host.People.ListRoles(ctx, &pluginv1.ListRolesRequest{Query: name, Page: &pluginv1.PageRequest{Size: 100, Cursor: cursor}})
		if err != nil {
			return nil, err
		}
		for _, r := range res.GetRoles() {
			if strings.EqualFold(r.GetRef().GetName(), name) {
				return r, nil
			}
		}
		if cursor = res.GetPage().GetNextCursor(); cursor == "" {
			break
		}
	}
	return nil, status.Error(codes.NotFound, "no such role")
}

// peopleError answers a refusal of the People service.
func peopleError(w http.ResponseWriter, err error) {
	switch status.Code(err) {
	case codes.NotFound:
		http.Error(w, "not found", http.StatusNotFound)
	case codes.PermissionDenied:
		http.Error(w, status.Convert(err).Message(), http.StatusForbidden)
	case codes.InvalidArgument:
		http.Error(w, status.Convert(err).Message(), http.StatusBadRequest)
	default:
		http.Error(w, "the wiki did not answer", http.StatusBadGateway)
	}
}

// errAudienceTooLarge: the people of the wiki alone exceed the limit of
// recipients.
var errAudienceTooLarge = errors.New("too many recipients from the wiki")

// audienceAddresses resolves the people and groups of the newsletter as
// the sender may see them: the first address and the display name of each
// person who is not disabled, at most max of them.
func (n *newsletter) audienceAddresses(ctx context.Context, db *sql.DB, st string, nl, max int64) ([]newContact, error) {
	list, err := audienceOf(ctx, db, st, nl)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	done := map[int64]bool{}
	var out []newContact
	take := func(p *pluginv1.Person) error {
		if p.GetDisabled() || len(p.GetEmails()) == 0 {
			return nil
		}
		addr, err := normalAddress(p.GetEmails()[0])
		if err != nil || seen[addr] {
			// an address the newsletter cannot use is left out
			return nil
		}
		seen[addr] = true
		name := cleanName(p.GetRef().GetDisplayName())
		if utf8.RuneCountInString(name) > 200 {
			name = ""
		}
		lang, ok := normalLang(p.GetLanguage())
		if !ok {
			lang = "" // the wiki's default language
		}
		out = append(out, newContact{address: addr, name: name, lang: lang})
		if int64(len(out)) > max {
			return errAudienceTooLarge
		}
		return nil
	}
	// a person with the addresses the sender may see (the members of a
	// group come without them)
	person := func(id int64) error {
		if done[id] {
			return nil
		}
		done[id] = true
		p, err := n.host.People.GetPerson(ctx, &pluginv1.GetPersonRequest{Ref: &pluginv1.PersonRef{Id: id}})
		if status.Code(err) == codes.NotFound {
			return nil // gone, or not visible to the sender
		}
		if err != nil {
			return err
		}
		return take(p)
	}
	for _, e := range list {
		switch e.Kind {
		case "person":
			if err := person(e.ID); err != nil {
				return nil, err
			}
		case "group", "role":
			cursor := ""
			for {
				page := &pluginv1.PageRequest{Size: 100, Cursor: cursor}
				var res *pluginv1.ListPeopleResponse
				var err error
				if e.Kind == "group" {
					res, err = n.host.People.ListMembers(ctx, &pluginv1.ListMembersRequest{Group: &pluginv1.GroupRef{Id: e.ID}, Page: page})
				} else {
					res, err = n.host.People.ListRoleMembers(ctx, &pluginv1.ListRoleMembersRequest{Role: &pluginv1.RoleRef{Id: e.ID}, Page: page})
				}
				if status.Code(err) == codes.NotFound {
					break
				}
				if err != nil {
					return nil, err
				}
				for _, p := range res.GetPeople() {
					if err := person(p.GetRef().GetId()); err != nil {
						return nil, err
					}
				}
				if cursor = res.GetPage().GetNextCursor(); cursor == "" {
					break
				}
			}
		}
	}
	return out, nil
}

// addWikiContacts makes the people contacts of the newsletter (source
// "wiki") within tx, except those that are contacts already and those
// that left the newsletter before (their hash is kept). A sign-up that
// waits stays: the person confirms it or it ends. The people who are
// contacts from the wiki already get the language they chose there now.
func addWikiContacts(ctx context.Context, tx *sql.Tx, st string, nl int64, people []newContact, by int64) error {
	if _, _, err := addContactsTx(ctx, tx, st, nl, people, contactSource{"wiki", consentWiki, false}, by); err != nil {
		return err
	}
	if len(people) == 0 {
		return nil
	}
	addrs := make([]string, len(people))
	langs := make([]string, len(people))
	for i, p := range people {
		addrs[i], langs[i] = p.address, p.lang
	}
	_, err := tx.ExecContext(ctx, `UPDATE contacts c SET lang = u.lang FROM unnest($3::text[], $4::text[]) AS u(address, lang)
		WHERE c.site = $1 AND c.newsletter = $2 AND c.source = 'wiki' AND c.state = 'active' AND lower(c.address) = u.address AND c.lang <> u.lang`,
		st, nl, addrs, langs)
	return err
}
