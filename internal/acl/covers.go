package acl

import (
	"context"
	"fmt"
	"slices"

	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Exceeds reports a place where target has more than caller from rules
// that name target: a rule for its account, one of its groups or one of
// its roles, on a category, an element or an instance. It returns "" when
// caller has at least as much everywhere. Rules for guests and for all
// signed-in people give caller the same, so they are left out.
//
// The rule (decision of the project owner, 10.12.2026): whoever changes
// another account (its password, addresses, second factor, sign-ins) or
// puts it into a group or a role must already have every right this gives
// at the places it gives them. Taking over an account, or giving one more
// rights, never gives anyone more than they have (security review round 4;
// guardTarget and guardRoles in package auth). For a group or role about
// to be given, target holds only those groups or roles.
//
// within (not 0) leaves out the places in that category and below: there
// the caller has been trusted with the members of the groups of the
// category (core.categories.members, decision of the project owner,
// 04.12.2026).
func (s *Service) Exceeds(ctx context.Context, caller, target *identity.Principal, within int64) (string, error) {
	if target == nil {
		return "", nil
	}
	sn, err := s.load(ctx)
	if err != nil {
		return "", err
	}
	inside := func(cat int64) bool { return within != 0 && contains(sn.ancestors[cat], within) }
	names := func(st string, id *int64) bool {
		if id == nil {
			return false
		}
		switch st {
		case "user":
			return target.UserID > 0 && *id == target.UserID
		case "group":
			return slices.Contains(target.Groups, *id)
		case "role":
			return slices.Contains(target.Roles, *id)
		}
		return false
	}
	// categories (map order does not matter: any place is enough)
	for cat, rules := range sn.rules {
		if inside(cat) || !slices.ContainsFunc(rules, func(r Rule) bool { return names(r.SubjectType, r.SubjectID) }) {
			continue
		}
		if more := s.perms(sn, target, cat) &^ s.perms(sn, caller, cat); more != 0 {
			return fmt.Sprintf("category %d", cat), nil
		}
		if missing(s.actions(sn, target, cat), s.actions(sn, caller, cat)) {
			return fmt.Sprintf("category %d", cat), nil
		}
	}
	// elements with own rules
	for id, ei := range sn.elems {
		if inside(ei.cat) || !slices.ContainsFunc(ei.rules, func(r ElementRule) bool { return names(r.SubjectType, r.SubjectID) }) {
			continue
		}
		if more := s.elemPerms(sn, target, id, ei.cat) &^ s.elemPerms(sn, caller, id, ei.cat); more != 0 {
			return fmt.Sprintf("element %d", id), nil
		}
		if missing(s.elemActions(sn, target, id, ei.cat), s.elemActions(sn, caller, id, ei.cat)) {
			return fmt.Sprintf("element %d", id), nil
		}
	}
	// instances: their type and category, in one query
	var ids []int64
	for id, rules := range sn.instance {
		if slices.ContainsFunc(rules, func(r InstanceRule) bool { return names(r.SubjectType, r.SubjectID) }) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return "", nil
	}
	// acl: internal – the type and category of instances, no content
	rows, err := s.pool.Query(ctx, `SELECT id, type, category_id FROM elements WHERE id = ANY($1)`, ids)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var inst Instance
		if err := rows.Scan(&inst.ID, &inst.Type, &inst.CategoryID); err != nil {
			return "", err
		}
		if inside(inst.CategoryID) {
			continue
		}
		if missing(s.instanceActions(sn, target, inst), s.instanceActions(sn, caller, inst)) {
			return fmt.Sprintf("instance %d", inst.ID), nil
		}
	}
	return "", rows.Err()
}

// missing reports whether want holds an action has lacks.
func missing(want, has []string) bool {
	for _, a := range want {
		if !slices.Contains(has, a) {
			return true
		}
	}
	return false
}
