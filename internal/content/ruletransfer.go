package content

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// Transferring management (decision of the project owner, 01.12.2026): a
// rule of a category or a page – usually the one that lets someone manage
// it – goes with the same permissions to another person, group or role.
// Only someone who may change the rule transfers it, with the checks of
// giving it (never more than one has, guests only view, nobody locks
// themselves out of a page), only to a subject the caller may choose
// (subjectChoosable: one they may list) and not to one that has a rule
// there already (that one is changed instead). The grantor of the rule
// stays: it is the same rule, given by the same person, now for someone
// else.

// Subject is whom a rule is for.
type Subject struct {
	SubjectType string `json:"subject_type"`
	SubjectID   *int64 `json:"subject_id"`
	// SubjectName names the user, group or role instead of SubjectID
	// (resolved by the route, see auth.ResolveSubject).
	SubjectName string `json:"subject_name,omitempty"`
}

// sameSubject reports whether a rule for typ/id is already for to.
func sameSubject(typ string, id *int64, to Subject) bool {
	if typ != to.SubjectType {
		return false
	}
	if id == nil || to.SubjectID == nil {
		return id == nil && to.SubjectID == nil
	}
	return *id == *to.SubjectID
}

// TransferRule gives a rule of a category to another subject (requires
// manage on the category).
func (s *Service) TransferRule(ctx context.Context, ruleID int64, to Subject) (*acl.Rule, error) {
	var r acl.Rule
	err := s.pool.QueryRow(ctx, `SELECT id, category_id, subject_type, subject_id, permissions, actions, created_by, grantor_gone FROM acl_rules WHERE id=$1`, ruleID).
		Scan(&r.ID, &r.CategoryID, &r.SubjectType, &r.SubjectID, &r.Permissions, &r.Actions, &r.GrantedBy, &r.GrantorGone)
	if err != nil {
		return nil, apperr.NotFound("rule")
	}
	if err := s.require(ctx, r.CategoryID, acl.Manage); err != nil {
		return nil, err
	}
	if sameSubject(r.SubjectType, r.SubjectID, to) {
		return nil, apperr.BadRequest("the rule is already for them")
	}
	in := RuleInput{SubjectType: to.SubjectType, SubjectID: to.SubjectID, Permissions: r.Permissions, Actions: r.Actions}
	if in.Permissions == 0 {
		return nil, apperr.BadRequest("a rule that gives nothing cannot be transferred: change it first")
	}
	if err := s.checkGrant(ctx, r.CategoryID, &in); err != nil {
		return nil, err
	}
	if err := s.checkSubject(ctx, place{cat: r.CategoryID}, &in); err != nil {
		return nil, err
	}
	if err := checkSiteSubject(r.CategoryID, in.SubjectType); err != nil {
		return nil, err
	}
	before := r
	r.SubjectType, r.SubjectID = in.SubjectType, in.SubjectID
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		// acl: internal – row lock of the category after require
		if _, err := tx.Exec(ctx, `SELECT 1 FROM categories WHERE id=$1 FOR UPDATE`, r.CategoryID); err != nil {
			return err
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM acl_rules WHERE category_id=$1 AND subject_type=$2 AND subject_id IS NOT DISTINCT FROM $3)`,
			r.CategoryID, r.SubjectType, r.SubjectID).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return apperr.Conflict("they have a rule here already: change that one instead")
		}
		if _, err := tx.Exec(ctx, `UPDATE acl_rules SET subject_type=$2, subject_id=$3 WHERE id=$1`, r.ID, r.SubjectType, r.SubjectID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "acl.transfer", "category", r.CategoryID, before, r)
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return &r, nil
}

// TransferElementRule gives a rule of a page to another subject (requires
// the permission to give rights on the page).
func (s *Service) TransferElementRule(ctx context.Context, ruleID int64, to Subject) (*acl.ElementRule, error) {
	r, e, err := s.elementRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}
	if sameSubject(r.SubjectType, r.SubjectID, to) {
		return nil, apperr.BadRequest("the rule is already for them")
	}
	in := ElementRuleInput{SubjectType: to.SubjectType, SubjectID: to.SubjectID, Permissions: r.Permissions, Actions: r.Actions}
	if err := s.checkElementGrant(ctx, e, &in); err != nil {
		return nil, err
	}
	if err := s.newElementSubject(ctx, e.CategoryID, in); err != nil {
		return nil, err
	}
	rest, err := s.otherRules(ctx, e, r.ID)
	if err != nil {
		return nil, err
	}
	before := *r
	r.SubjectType, r.SubjectID = in.SubjectType, in.SubjectID
	if !s.keepsGrant(ctx, e, append(rest, *r)) {
		return nil, apperr.BadRequest("you would lose the permission to give rights on this page")
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockElementRules(ctx, tx, e.ID); err != nil {
			return err
		}
		var taken bool
		// acl: internal – the rules of the page after requireGrant
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM element_rules WHERE element_id=$1 AND subject_type=$2 AND subject_id IS NOT DISTINCT FROM $3)`,
			e.ID, r.SubjectType, r.SubjectID).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return apperr.Conflict("they have a rule here already: change that one instead")
		}
		// acl: internal – the rule checked above
		if _, err := tx.Exec(ctx, `UPDATE element_rules SET subject_type=$2, subject_id=$3 WHERE id=$1`, r.ID, r.SubjectType, r.SubjectID); err != nil {
			return err
		}
		if err := queueSearch(ctx, tx, e.ID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "element.acl.transfer", "element", e.ID, before, r)
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return r, nil
}
