package auth

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// maxSubjectName limits a name to look up (the longest user name with its
// provider, or an e-mail address).
const maxSubjectName = 320

// ResolveSubject turns the name of a user, group or role (kind "user",
// "group" or "role") into its id, so that the API and the CLI can be used
// with the names people know instead of ids (wish of the project owner,
// 01.12.2026). Only subjects the caller may list are found
// (core.<kind>.list_all or list_own, as in the choosers of the interface):
// a name outside that view gives ErrNotInView, like a name nobody has, so
// it tells nothing about anybody outside the view.
//
// A user is found by
//   - the user name of a local account ("lea") or the user name with its
//     sign-in provider ("lea@local", "j.doe@ldap"),
//   - the wiki user name (alias),
//   - the primary confirmed e-mail address, only where the caller may see
//     that address (EmailVisible). Unconfirmed addresses never count:
//     anybody can add someone else's address to their own account and
//     would then receive what was meant for that person.
//
// Groups and roles are found by their name. Upper and lower case do not
// matter; a name that fits more than one subject is refused, and the id has
// to be given instead.
func (s *Service) ResolveSubject(ctx context.Context, kind, name string) (int64, error) {
	p := identity.From(ctx)
	if p == nil {
		return 0, apperr.ErrUnauthorized
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxSubjectName {
		return 0, ErrNotInView
	}
	var ids []int64
	var err error
	switch kind {
	case "user":
		ids, err = s.resolveUser(ctx, p, name)
	case "group":
		ids, err = s.resolveNamed(ctx, p, "groups", name, p.Groups)
	case "role":
		ids, err = s.resolveNamed(ctx, p, "roles", name, p.Roles)
	default:
		return 0, apperr.BadRequest("only users, groups and roles have names to look up")
	}
	if err != nil {
		return 0, err
	}
	switch len(ids) {
	case 0:
		return 0, ErrNotInView
	case 1:
		return ids[0], nil
	}
	return 0, apperr.BadRequest("the name %q fits more than one %s: give the id instead", name, kind)
}

// resolveNamed finds a group or role by name among those the caller may
// list (all, or only the own ones).
func (s *Service) resolveNamed(ctx context.Context, p *identity.Principal, table, name string, own []int64) ([]int64, error) {
	scope := ListScope(p, table)
	if scope == ListNone {
		return nil, nil
	}
	// table is "groups" or "roles", never taken from the request; a name
	// means a group of the site, never one of a category (named by "#ID")
	only := ""
	if table == "groups" {
		only = " AND category_id IS NULL"
	}
	rows, err := s.pool.Query(ctx, `SELECT id FROM `+table+` WHERE lower(name) = lower($1)`+only+` AND ($2 OR id = ANY($3)) ORDER BY id LIMIT 2`,
		name, scope == ListAll, own)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// resolveUser finds the users a name fits among those the caller may list
// (all, or the caller and the members of the own groups). A match only by
// the e-mail address counts where the caller may see that address.
func (s *Service) resolveUser(ctx context.Context, p *identity.Principal, name string) ([]int64, error) {
	scope := ListScope(p, "users")
	if scope == ListNone {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT u.id, m.by_name, u.profile->>'email_hidden' = 'true'
		FROM users u
		CROSS JOIN LATERAL (SELECT
			(u.provider = 'local' AND lower(u.username) = lower($1))
			OR lower(u.username || '@' || u.provider) = lower($1)
			OR COALESCE(lower(u.alias) = lower($1), false) AS by_name,
			EXISTS (SELECT 1 FROM user_emails e WHERE e.user_id = u.id AND e.is_primary AND e.verified AND e.email = lower($1)) AS by_email) m
		WHERE (m.by_name OR m.by_email)
		AND ($2 OR u.id = $3 OR EXISTS (SELECT 1 FROM user_groups a JOIN user_groups b ON a.group_id = b.group_id WHERE a.user_id = u.id AND b.user_id = $3))
		ORDER BY u.id LIMIT 3`, name, scope == ListAll, p.ID())
	if err != nil {
		return nil, err
	}
	type match struct {
		id     int64
		byName bool
		hidden *bool
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (match, error) {
		var m match
		return m, r.Scan(&m.id, &m.byName, &m.hidden)
	})
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, m := range found {
		// at most three rows (LIMIT): a match by name counts; a match only
		// by the address counts where the caller may see the address
		if m.byName || s.EmailVisible(ctx, m.id, m.hidden != nil && *m.hidden) {
			ids = append(ids, m.id)
		}
	}
	return ids, nil
}
