package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Recipients from the wiki: people and groups an issue goes to besides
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
	default:
		http.Error(w, "kind is person or group", http.StatusBadRequest)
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
// the sender may see them: the first address of each person who is not
// disabled, at most max addresses.
func (n *newsletter) audienceAddresses(ctx context.Context, db *sql.DB, st string, nl, max int64) ([]string, error) {
	list, err := audienceOf(ctx, db, st, nl)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	done := map[int64]bool{}
	var out []string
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
		out = append(out, addr)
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
		case "group":
			cursor := ""
			for {
				res, err := n.host.People.ListMembers(ctx, &pluginv1.ListMembersRequest{Group: &pluginv1.GroupRef{Id: e.ID}, Page: &pluginv1.PageRequest{Size: 100, Cursor: cursor}})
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

// addWikiContacts makes the addresses contacts of the newsletter (source
// "wiki") within tx, except those that are contacts already and those
// that left the newsletter before (their hash is kept).
func addWikiContacts(ctx context.Context, tx *sql.Tx, st string, nl int64, addrs []string, by int64) error {
	for _, addr := range addrs {
		h := addressHash(addr)
		if _, err := tx.ExecContext(ctx, `INSERT INTO contacts (site, newsletter, address, state, source, consent_version, added_by, address_hash, confirmed_at)
			SELECT $1, $2, $3, 'active', 'wiki', $4, $5, $6, now()
			WHERE NOT EXISTS (SELECT 1 FROM contacts WHERE site = $1 AND newsletter = $2 AND (lower(address) = $3 AND state = 'active' OR state = 'left' AND address_hash = $6))
			ON CONFLICT DO NOTHING`, st, nl, addr, consentWiki, by, h[:]); err != nil {
			return err
		}
	}
	return nil
}
