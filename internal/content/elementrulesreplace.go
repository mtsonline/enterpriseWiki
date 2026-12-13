package content

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/limits"
)

// ElementRuleItem is one rule of the list that replaces the rules of an
// element: a rule of the element (ID), a rule of its category taken over
// (From, only while the element has no rules) or a new one (neither).
type ElementRuleItem struct {
	ElementRuleInput
	ID   *int64 `json:"id,omitempty"`
	From *int64 `json:"from,omitempty"`
}

// elementRulesPlan is a checked list of changes to the rules of an element.
type elementRulesPlan struct {
	element int64
	ids     []int64 // the rules the checks saw
	removed []acl.ElementRule
	changes []elementRuleChange
}

type elementRuleChange struct {
	kind   string // keep, update, add, adopt
	before acl.ElementRule
	rule   acl.ElementRule
}

// planElementRules checks the rules items for element e as AddElementRule,
// UpdateElementRule, DeleteElementRule and AdoptElementRules do one by one
// (decision of the project owner, 03.12.2026: the dialog Rights is saved as
// one unit): only bits of a page, view always, guests only view, nothing
// the caller does not have, a new subject only if the caller may choose it,
// one rule per subject, the limit of rules, and the caller never takes away
// their own permission to give rights. A rule left as it is keeps its
// grantor; a rule of the category taken over unchanged keeps its grantor.
func (s *Service) planElementRules(ctx context.Context, e *Element, items []ElementRuleItem) (*elementRulesPlan, error) {
	if max := limits.Value(s.cfg.Get(), limits.ElementRules); int64(len(items)) > max {
		return nil, apperr.BadRequest("at most %d rules per page (expert setting %s)", max, limits.ElementRules)
	}
	own, _, err := s.acl.ElementRules(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	byID := map[int64]acl.ElementRule{}
	plan := &elementRulesPlan{element: e.ID}
	for _, r := range own {
		byID[r.ID] = r
		plan.ids = append(plan.ids, r.ID)
	}
	slices.Sort(plan.ids)
	// what can be taken over: the rules of the category that apply to it
	applying, err := s.categoryRulesFor(ctx, e)
	if err != nil {
		return nil, err
	}
	fromCat := map[int64]acl.Rule{}
	for _, r := range applying {
		fromCat[r.ID] = r
	}
	kept := map[int64]bool{}
	seen := map[string]bool{}
	var result []acl.ElementRule
	for i := range items {
		in := &items[i]
		if in.ID != nil && in.From != nil {
			return nil, apperr.BadRequest("a rule has an id or comes from above, not both")
		}
		var c elementRuleChange
		switch {
		case in.ID != nil:
			r, ok := byID[*in.ID]
			if !ok || kept[r.ID] {
				return nil, apperr.Conflict("the rules changed meanwhile; load them again")
			}
			kept[r.ID] = true
			c.before, c.rule = r, r
			if in.Preset == "" && in.Permissions == r.Permissions && sameActions(in.Actions, r.Actions) {
				c.kind = "keep"
				break
			}
			in.SubjectType, in.SubjectID = r.SubjectType, r.SubjectID // the subject stays
			if err := s.checkElementGrant(ctx, e, &in.ElementRuleInput); err != nil {
				return nil, err
			}
			c.kind = "update"
			c.rule.Permissions, c.rule.Actions, c.rule.GrantedBy, c.rule.GrantorGone = in.Permissions, in.Actions, grantor(ctx), false
		case in.From != nil:
			if len(own) > 0 {
				return nil, apperr.BadRequest("the page has rules of its own already")
			}
			r, ok := fromCat[*in.From]
			if !ok {
				return nil, apperr.Conflict("the rules changed meanwhile; load them again")
			}
			bits := r.Permissions & (acl.View | acl.Edit | acl.Delete)
			c.kind = "adopt"
			c.rule = acl.ElementRule{ElementID: e.ID, SubjectType: r.SubjectType, SubjectID: r.SubjectID, Permissions: bits, Actions: r.Actions, GrantedBy: r.GrantedBy, GrantorGone: r.GrantorGone}
			if in.Preset != "" || in.Permissions != bits || !sameActions(in.Actions, r.Actions) {
				// changed while taking it over: given by the caller
				in.SubjectType, in.SubjectID = r.SubjectType, r.SubjectID
				if err := s.checkElementGrant(ctx, e, &in.ElementRuleInput); err != nil {
					return nil, err
				}
				c.kind = "add"
				c.rule.Permissions, c.rule.Actions, c.rule.GrantedBy, c.rule.GrantorGone = in.Permissions, in.Actions, grantor(ctx), false
			} else if bits&acl.View == 0 {
				continue // gives nothing on a page (as AdoptElementRules)
			}
		default:
			if err := s.checkElementGrant(ctx, e, &in.ElementRuleInput); err != nil {
				return nil, err
			}
			if err := s.newElementSubject(ctx, e.CategoryID, in.ElementRuleInput); err != nil {
				return nil, err
			}
			c.kind = "add"
			c.rule = acl.ElementRule{ElementID: e.ID, SubjectType: in.SubjectType, SubjectID: in.SubjectID, Permissions: in.Permissions, Actions: in.Actions, GrantedBy: grantor(ctx)}
		}
		key := ruleSubjectKey(c.rule.SubjectType, c.rule.SubjectID)
		if seen[key] {
			return nil, apperr.BadRequest("two rules for the same subject")
		}
		seen[key] = true
		plan.changes = append(plan.changes, c)
		result = append(result, c.rule)
	}
	for _, r := range own {
		if !kept[r.ID] {
			plan.removed = append(plan.removed, r)
		}
	}
	if !s.keepsGrant(ctx, e, result) {
		return nil, apperr.BadRequest("you would lose the permission to give rights on this page: give yourself a rule with it first")
	}
	return plan, nil
}

// apply writes the plan in tx (the rules of the element are locked); if
// they changed since the checks, nothing is written (409).
func (p *elementRulesPlan) apply(ctx context.Context, tx pgx.Tx) error {
	var ids []int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(id ORDER BY id), '{}') FROM element_rules WHERE element_id=$1`, p.element).Scan(&ids); err != nil {
		return err
	}
	if !slices.Equal(ids, p.ids) {
		return apperr.Conflict("the rules changed meanwhile; load them again")
	}
	for _, r := range p.removed {
		if _, err := tx.Exec(ctx, `DELETE FROM element_rules WHERE id=$1`, r.ID); err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, "element.acl.delete", "element", p.element, r, nil); err != nil {
			return err
		}
	}
	for i := range p.changes {
		c := &p.changes[i]
		switch c.kind {
		case "update":
			if _, err := tx.Exec(ctx, `UPDATE element_rules SET permissions=$2, actions=$3, created_by=$4, grantor_gone=false WHERE id=$1`,
				c.rule.ID, c.rule.Permissions, c.rule.Actions, c.rule.GrantedBy); err != nil {
				return err
			}
			if err := audit.Log(ctx, tx, "element.acl.update", "element", p.element, c.before, c.rule); err != nil {
				return err
			}
		case "add", "adopt":
			if err := tx.QueryRow(ctx, `INSERT INTO element_rules(element_id, subject_type, subject_id, permissions, actions, created_by, grantor_gone)
				VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, p.element, c.rule.SubjectType, c.rule.SubjectID, c.rule.Permissions, c.rule.Actions,
				c.rule.GrantedBy, c.rule.GrantorGone).Scan(&c.rule.ID); err != nil {
				return err
			}
			action := "element.acl.add"
			if c.kind == "adopt" {
				action = "element.acl.adopt"
			}
			if err := audit.Log(ctx, tx, action, "element", p.element, nil, c.rule); err != nil {
				return err
			}
		}
	}
	return nil
}
