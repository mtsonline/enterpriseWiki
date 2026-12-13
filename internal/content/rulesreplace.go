package content

import (
	"context"
	"net/http"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// MaxCategoryRules limits the own rules of one category saved at once.
const MaxCategoryRules = 500

// RuleItem is one rule of the list that replaces the own rules of a
// category: an own rule (ID), a rule taken over from above (From, only
// while the category has no rules of its own) or a new one (neither).
type RuleItem struct {
	RuleInput
	ID   *int64 `json:"id,omitempty"`
	From *int64 `json:"from,omitempty"`
}

// ReplaceRules saves the own rules of a category as one unit (the tab
// Permissions of the settings, decision of the project owner, 03.12.2026):
// own rules missing from items are removed, changed ones updated, new ones
// added, all in one transaction, so there is never a half-saved state of
// permissions. Every rule is checked as by AddRule and UpdateRule; a rule
// that stays as it is keeps its grantor, a changed or new one is given by
// the caller. A rule taken over from above unchanged keeps its grantor too
// (as AdoptRules). If the own rules changed meanwhile, nothing is saved
// (409): the caller saw an older state. The answer is the rules as saved;
// empty if the caller took away their own access with it.
func (s *Service) ReplaceRules(ctx context.Context, categoryID int64, items []RuleItem) (*ACLView, error) {
	if err := s.require(ctx, categoryID, acl.Manage); err != nil {
		return nil, err
	}
	if len(items) > MaxCategoryRules {
		return nil, apperr.BadRequest("at most %d rules", MaxCategoryRules)
	}
	own, inh, err := s.acl.Rules(ctx, categoryID)
	if err != nil {
		return nil, err
	}
	ownByID := map[int64]acl.Rule{}
	for _, r := range own {
		ownByID[r.ID] = r
	}
	// the rules that can be taken over: those of the nearest category above
	// with rules (never those of the category Website, as AdoptRules)
	src := int64(-1)
	for _, r := range inh {
		if r.CategoryID != SiteCategory {
			src = r.CategoryID
			break
		}
	}
	inhByID := map[int64]acl.Rule{}
	for _, r := range inh {
		if r.CategoryID == src {
			inhByID[r.ID] = r
		}
	}
	type change struct {
		kind   string // keep, update, add, adopt
		before acl.Rule
		rule   acl.Rule
	}
	changes := make([]change, 0, len(items))
	seen := map[string]bool{}
	kept := map[int64]bool{}
	for i := range items {
		in := &items[i]
		if in.ID != nil && in.From != nil {
			return nil, apperr.BadRequest("a rule has an id or comes from above, not both")
		}
		var c change
		switch {
		case in.ID != nil:
			r, ok := ownByID[*in.ID]
			if !ok || kept[r.ID] {
				return nil, apperr.Conflict("the rules changed meanwhile; load them again")
			}
			kept[r.ID] = true
			c.before, c.rule = r, r
			if in.Preset == "" && in.Permissions == r.Permissions && sameActions(in.Actions, r.Actions) {
				c.kind = "keep"
				break
			}
			if err := s.checkGrant(ctx, categoryID, &in.RuleInput); err != nil {
				return nil, err
			}
			if r.SubjectType == "guest" && (in.Permissions&^acl.View != 0 || !perm.ForGuests(in.Actions)) {
				return nil, apperr.BadRequest("guests can only be granted view and the permissions marked for guests")
			}
			c.kind = "update"
			c.rule.Permissions, c.rule.Actions, c.rule.GrantedBy, c.rule.GrantorGone = in.Permissions, in.Actions, grantor(ctx), false
		case in.From != nil:
			if len(own) > 0 {
				return nil, apperr.BadRequest("the category has rules of its own already")
			}
			r, ok := inhByID[*in.From]
			if !ok {
				return nil, apperr.Conflict("the rules changed meanwhile; load them again")
			}
			c.rule = acl.Rule{CategoryID: categoryID, SubjectType: r.SubjectType, SubjectID: r.SubjectID, Permissions: r.Permissions, Actions: r.Actions, GrantedBy: r.GrantedBy, GrantorGone: r.GrantorGone}
			c.kind = "adopt"
			if in.Preset != "" || in.Permissions != r.Permissions || !sameActions(in.Actions, r.Actions) {
				// changed while taking it over: given by the caller
				if err := s.checkGrant(ctx, categoryID, &in.RuleInput); err != nil {
					return nil, err
				}
				if r.SubjectType == "guest" && (in.Permissions&^acl.View != 0 || !perm.ForGuests(in.Actions)) {
					return nil, apperr.BadRequest("guests can only be granted view and the permissions marked for guests")
				}
				c.kind = "add"
				c.rule.Permissions, c.rule.Actions, c.rule.GrantedBy, c.rule.GrantorGone = in.Permissions, in.Actions, grantor(ctx), false
			}
		default:
			if err := s.checkGrant(ctx, categoryID, &in.RuleInput); err != nil {
				return nil, err
			}
			if err := s.checkSubject(ctx, place{cat: categoryID}, &in.RuleInput); err != nil {
				return nil, err
			}
			if err := checkSiteSubject(categoryID, in.SubjectType); err != nil {
				return nil, err
			}
			c.kind = "add"
			c.rule = acl.Rule{CategoryID: categoryID, SubjectType: in.SubjectType, SubjectID: in.SubjectID, Permissions: in.Permissions, Actions: in.Actions, GrantedBy: grantor(ctx)}
		}
		key := ruleSubjectKey(c.rule.SubjectType, c.rule.SubjectID)
		if seen[key] {
			return nil, apperr.BadRequest("two rules for the same subject")
		}
		seen[key] = true
		changes = append(changes, c)
	}
	var removed []acl.Rule
	for _, r := range own {
		if !kept[r.ID] {
			removed = append(removed, r)
		}
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		// acl: internal – row lock of the category after require
		if _, err := tx.Exec(ctx, `SELECT 1 FROM categories WHERE id=$1 FOR UPDATE`, categoryID); err != nil {
			return err
		}
		// the own rules must be those the checks above saw
		var ids []int64
		if err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(id ORDER BY id), '{}') FROM acl_rules WHERE category_id=$1`, categoryID).Scan(&ids); err != nil {
			return err
		}
		want := make([]int64, 0, len(own))
		for _, r := range own {
			want = append(want, r.ID)
		}
		slices.Sort(want)
		if !slices.Equal(ids, want) {
			return apperr.Conflict("the rules changed meanwhile; load them again")
		}
		for _, r := range removed {
			if _, err := tx.Exec(ctx, `DELETE FROM acl_rules WHERE id=$1`, r.ID); err != nil {
				return err
			}
			if err := audit.Log(ctx, tx, "acl.delete", "category", categoryID, r, nil); err != nil {
				return err
			}
		}
		for i := range changes {
			c := &changes[i]
			switch c.kind {
			case "update":
				if _, err := tx.Exec(ctx, `UPDATE acl_rules SET permissions=$2, actions=$3, created_by=$4, grantor_gone=false WHERE id=$1`,
					c.rule.ID, c.rule.Permissions, c.rule.Actions, c.rule.GrantedBy); err != nil {
					return err
				}
				if err := audit.Log(ctx, tx, "acl.update", "category", categoryID, c.before, c.rule); err != nil {
					return err
				}
			case "add", "adopt":
				if err := tx.QueryRow(ctx, `INSERT INTO acl_rules(category_id, subject_type, subject_id, permissions, actions, created_by, grantor_gone)
					VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, categoryID, c.rule.SubjectType, c.rule.SubjectID, c.rule.Permissions, c.rule.Actions,
					c.rule.GrantedBy, c.rule.GrantorGone).Scan(&c.rule.ID); err != nil {
					return err
				}
				action := "acl.add"
				if c.kind == "adopt" {
					action = "acl.adopt"
				}
				if err := audit.Log(ctx, tx, action, "category", categoryID, nil, c.rule); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	v, err := s.GetACL(ctx, categoryID)
	if st, _, _ := apperr.Status(err); st == http.StatusNotFound || st == http.StatusForbidden {
		// saved, but the caller took their own access: they see no rules
		// any more (nothing beyond what they sent)
		return &ACLView{Own: []acl.Rule{}, Inherited: []acl.Rule{}, Users: map[int64]RuleUser{}}, nil
	}
	return v, err
}

// sameActions reports whether two lists of named permissions are equal,
// order aside (nil and empty are the same).
func sameActions(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// ruleSubjectKey names whom a rule is for (one rule per subject).
func ruleSubjectKey(typ string, id *int64) string {
	if id == nil {
		return typ
	}
	return typ + ":" + strconv.FormatInt(*id, 10)
}
