package content

import (
	"context"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// The first rules of a new element: the tabs "Permissions" and
// "Additional permissions" of the editor when it creates an element
// (decision of the project owner, 03.12.2026). They are checked like the
// rules given later, before anything is stored, and stored in the
// transaction that creates the element: the element never exists with
// other permissions than asked for.

// firstRules are the checked first rules of a new element.
type firstRules struct {
	element  []ElementRuleInput
	instance []InstanceRuleInput
	// creatorListed: the instance rules name the creator, so they replace
	// the default rule of the creator (creatorManages)
	creatorListed bool
}

// checkFirstRules checks the first rules of a new element of type typ in
// category cat (see AddElementRule and SetInstanceRights for the rules).
func (s *Service) checkFirstRules(ctx context.Context, cat int64, typ string, el []ElementRuleInput, inst []InstanceRuleInput) (*firstRules, error) {
	out := &firstRules{}
	p := identity.From(ctx)
	admin := p.Admin()
	catPerms, _ := s.acl.Perms(ctx, p, cat)
	manager := admin || (catPerms&acl.Manage != 0 && s.acl.ManagesByRule(ctx, p, cat))
	catActs, _ := s.acl.Actions(ctx, p, cat)
	if len(el) > 0 {
		// own rules of a page: whoever may give rights on it (managers of
		// the category by a rule and administrators, as for a page with
		// rules; they keep that right, so nobody locks themselves out)
		if !manager {
			return nil, apperr.Forbidden("rules of a page need the permission to give rights on it")
		}
		if max := limits.Value(s.cfg.Get(), limits.ElementRules); int64(len(el)) > max {
			return nil, apperr.BadRequest("at most %d rules per page (expert setting %s)", max, limits.ElementRules)
		}
		seen := map[string]bool{}
		for i := range el {
			r := el[i]
			if err := checkElementRuleShape(&r); err != nil {
				return nil, err
			}
			if r.SubjectID != nil {
				if err := s.subjectChoosable(ctx, place{cat: cat}, r.SubjectType, *r.SubjectID); err != nil {
					return nil, err
				}
			}
			if !admin {
				for _, a := range r.Actions {
					if !slices.Contains(catActs, a) {
						return nil, apperr.BadRequest("you cannot grant the permission %s, which you do not have", a)
					}
				}
			}
			if k := subjectKey(r.SubjectType, r.SubjectID); seen[k] {
				return nil, apperr.BadRequest("a subject appears twice in the rules")
			} else {
				seen[k] = true
			}
			out.element = append(out.element, r)
		}
	}
	if len(inst) > 0 {
		allowed := perm.InstanceKeys(typ)
		if len(allowed) == 0 {
			return nil, apperr.BadRequest("elements of type %q have no permissions of their own", typ)
		}
		if len(inst) > MaxInstanceRules {
			return nil, apperr.BadRequest("at most %d rules per instance", MaxInstanceRules)
		}
		// what the creator may give: everything as a manager of the category
		// or an administrator, else what the category gives them and the
		// rule "manage" they get as its creator
		mine := slices.Clone(allowed)
		if !manager {
			mine = []string{}
			for _, a := range catActs {
				if slices.Contains(allowed, a) {
					mine = append(mine, a)
				}
			}
			if mk := manageKey(typ); mk != "" {
				mine = append(mine, mk)
			}
		}
		seen := map[string]bool{}
		for i, r := range inst {
			switch r.SubjectType {
			case "user", "group", "role":
				if r.SubjectID == nil || *r.SubjectID <= 0 {
					return nil, apperr.BadRequest("rule %d: subject_id is required", i+1)
				}
				if !(r.SubjectType == "user" && *r.SubjectID == p.ID()) {
					if err := s.subjectChoosable(ctx, place{cat: cat}, r.SubjectType, *r.SubjectID); err != nil {
						return nil, err
					}
				}
			case "authenticated":
				if r.SubjectID != nil {
					return nil, apperr.BadRequest("rule %d: authenticated has no subject_id", i+1)
				}
			default:
				return nil, apperr.BadRequest("rule %d: subject_type must be user, group, role or authenticated", i+1)
			}
			if len(r.Actions) == 0 {
				return nil, apperr.BadRequest("rule %d: choose at least one permission", i+1)
			}
			for _, a := range r.Actions {
				if !slices.Contains(allowed, a) {
					return nil, apperr.BadRequest("rule %d: %q is not a permission of %s", i+1, a, typ)
				}
				if !slices.Contains(mine, a) {
					return nil, apperr.Forbidden("you cannot grant %q: you do not have it yourself", a)
				}
			}
			if k := subjectKey(r.SubjectType, r.SubjectID); seen[k] {
				return nil, apperr.BadRequest("a subject appears twice in the rules")
			} else {
				seen[k] = true
			}
			if r.SubjectType == "user" && r.SubjectID != nil && *r.SubjectID == p.ID() {
				out.creatorListed = true
			}
			out.instance = append(out.instance, r)
		}
	}
	return out, nil
}

// checkElementRuleShape checks a rule of a page without the grantor: the
// preset, the bits of a page (always with view), plugin permissions that
// exist, guests view only.
func checkElementRuleShape(in *ElementRuleInput) error {
	switch in.Preset {
	case "":
	case perm.Reader:
		in.Permissions, in.Actions = acl.View, perm.Preset(perm.Reader)
	case perm.Editor:
		in.Permissions, in.Actions = acl.View|acl.Edit|acl.Delete, perm.Preset(perm.Editor)
	case perm.Guest:
		in.Permissions, in.Actions = acl.View, perm.Preset(perm.Guest)
	default:
		return apperr.BadRequest("preset must be reader, editor or guest")
	}
	if in.Actions == nil {
		in.Actions = []string{}
	}
	if in.Permissions <= 0 || in.Permissions&^acl.ElementBits != 0 {
		return apperr.BadRequest("permissions of a page: view (1), edit (2), delete (8), grant (32)")
	}
	if in.Permissions&acl.View == 0 {
		return apperr.BadRequest("a rule of a page always includes view")
	}
	if err := perm.ValidateElement(in.Actions); err != nil {
		return err
	}
	switch in.SubjectType {
	case "guest", "authenticated":
		in.SubjectID = nil
	case "user", "group", "role":
		if in.SubjectID == nil || *in.SubjectID <= 0 {
			return apperr.BadRequest("subject_id is required")
		}
	default:
		return apperr.BadRequest("subject_type must be user, group, role, guest or authenticated")
	}
	if in.SubjectType == "guest" && (in.Permissions != acl.View || !perm.ForGuests(in.Actions)) {
		return apperr.BadRequest("guests can only be granted view and the permissions marked for guests")
	}
	return nil
}

func subjectKey(typ string, id *int64) string {
	if id == nil {
		return typ
	}
	return typ + ":" + strconv.FormatInt(*id, 10)
}

// storeFirstRules stores the checked first rules of element id, given by
// the creator (they never give more than they have, see package acl).
func storeFirstRules(ctx context.Context, tx pgx.Tx, id int64, f *firstRules) error {
	for _, r := range f.element {
		if _, err := tx.Exec(ctx, `INSERT INTO element_rules(element_id, subject_type, subject_id, permissions, actions, created_by)
			VALUES ($1,$2,$3,$4,$5,$6)`, id, r.SubjectType, r.SubjectID, r.Permissions, r.Actions, grantor(ctx)); err != nil {
			return err
		}
	}
	if len(f.element) > 0 {
		// external search indexes keep who may view a page
		if err := queueSearch(ctx, tx, id); err != nil {
			return err
		}
	}
	for _, r := range f.instance {
		if _, err := tx.Exec(ctx, `INSERT INTO instance_rules(element_id, subject_type, subject_id, actions, created_by) VALUES ($1,$2,$3,$4,$5)`,
			id, r.SubjectType, r.SubjectID, r.Actions, grantor(ctx)); err != nil {
			return err
		}
	}
	return nil
}
