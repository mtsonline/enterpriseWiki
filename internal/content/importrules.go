package content

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// The rights of the source carried over by the full import (answer
// "permissions: source", decisions of the project owner of 21.12.2026):
// never more than the source gave, only what the importing person may give
// themselves, with the same checks as the dialog of rights. A category or
// page of the import without rights of the source keeps those of the
// category above, as always.
//
// The source names rights as restrictions: only the subjects named keep
// the right. A category gets the rules of the source (its own rules replace
// those from above; the importing person keeps managing it through the
// category the import went into, or on the top level through the rule the
// wiki gives the creator of every new top-level category). The rules are
// written once per run (import_refs), so nothing is given twice. A page
// gets rules only when the source restricted it:
//   - restricted for viewing: the subjects named may view it; they may also
//     edit it when the source named them for editing, or, without a
//     restriction for editing, when their own rule on the category lets
//     them;
//   - restricted for editing only: everybody keeps viewing it as the
//     category allows, editing keeps only who the source named and has a
//     rule of their own on the category.
// Subjects the source named but the wiki cannot give the right to are left
// out (reported by the caller); nobody gets more than the source gave.

// ImportedRules are the rules of one category or page from the source, with
// the subjects already matched to the wiki.
type ImportedRules struct {
	Run int64
	// Category: the category (for a page: its category); Element: the page
	// (0 for the rules of a category, and in the test run).
	Category, Element int64
	// View and Edit: the subjects the source named for viewing and for
	// editing (a page), or the rules of a category (Edit unused).
	View, Edit []ImportedSubject
	// Test: check only (the category or page does not exist yet: the checks
	// run on Category, where the import goes).
	Test bool
	// CategoryRules: in the test run, the rules the category of the page
	// will get from the source (nil: those that apply on Category).
	CategoryRules []acl.Rule
	// InTx runs in the transaction of the rules (import_refs).
	InTx func(ctx context.Context, tx pgx.Tx) error
}

// ImportedSubject is a subject with the rights the source gave it: the
// six rights of a category and named permissions of a category (Actions,
// for example core.comments.write).
type ImportedSubject struct {
	Type    string // user, group, authenticated, guest
	ID      *int64
	Rights  acl.Perm
	Actions []string
}

// ImportCategoryRules gives a category of the import the rules of the
// source (requires manage, as the dialog of rights).
func (s *Service) ImportCategoryRules(ctx context.Context, in ImportedRules) error {
	if in.Run == 0 {
		return apperr.BadRequest("imported rules need their run")
	}
	ctx = WithImporting(ctx, in.Run)
	if err := s.require(ctx, in.Category, acl.Manage); err != nil {
		return err
	}
	rules := make([]RuleInput, 0, len(in.View))
	for _, sub := range in.View {
		r := RuleInput{SubjectType: sub.Type, SubjectID: sub.ID, Permissions: sub.Rights, Actions: slices.Clone(sub.Actions)}
		if err := s.checkGrant(ctx, in.Category, &r); err != nil {
			return err
		}
		if err := s.checkSubject(ctx, place{cat: in.Category}, &r); err != nil {
			return err
		}
		// the test run checks on the category the import goes into, which
		// may be the Website; the new category is never the Website
		if !in.Test {
			if err := checkSiteSubject(in.Category, r.SubjectType); err != nil {
				return err
			}
		}
		rules = append(rules, r)
	}
	if in.Test || len(rules) == 0 {
		return nil
	}
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		// acl: internal – row lock of the category after the permission check
		if _, err := tx.Exec(ctx, `SELECT 1 FROM categories WHERE id=$1 FOR UPDATE`, in.Category); err != nil {
			return err
		}
		by := grantor(ctx)
		for _, r := range rules {
			if _, err := tx.Exec(ctx, `INSERT INTO acl_rules(category_id, subject_type, subject_id, permissions, actions, created_by)
				VALUES ($1,$2,$3,$4,$5,$6)`, in.Category, r.SubjectType, r.SubjectID, r.Permissions, r.Actions, by); err != nil {
				return err
			}
		}
		if err := audit.Log(ctx, tx, "acl.import", "category", in.Category, nil, map[string]any{"rules": rules}); err != nil {
			return err
		}
		if in.InTx != nil {
			return in.InTx(ctx, tx)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.aclChanged(ctx)
	return nil
}

// ImportElementRules gives a page of the import the restrictions of the
// source (requires the permission to give rights on it).
func (s *Service) ImportElementRules(ctx context.Context, in ImportedRules) error {
	if in.Run == 0 {
		return apperr.BadRequest("imported rules need their run")
	}
	ctx = WithImporting(ctx, in.Run)
	e := &Element{ID: in.Element, CategoryID: in.Category}
	if in.Test {
		// the page does not exist yet: who imports needs to give rights in
		// the category it goes into
		if err := s.require(ctx, in.Category, acl.Manage); err != nil {
			return err
		}
	} else {
		var err error
		if e, err = s.requireGrant(ctx, in.Element); err != nil {
			return err
		}
	}
	category := in.CategoryRules
	if !in.Test || category == nil {
		var err error
		if category, err = s.categoryRulesFor(ctx, e); err != nil {
			return err
		}
	}
	rules := elementRulesFromSource(in.View, in.Edit, category)
	if len(rules) == 0 {
		return apperr.BadRequest("none of the subjects the source named can be given the page")
	}
	if max := limits.Value(s.cfg.Get(), limits.ElementRules); int64(len(rules)) > max {
		return apperr.BadRequest("at most %d rules per page (expert setting %s)", max, limits.ElementRules)
	}
	given := make([]acl.ElementRule, 0, len(rules))
	for i := range rules {
		if err := s.checkElementGrant(ctx, e, &rules[i]); err != nil {
			return err
		}
		if err := s.newElementSubject(ctx, e.CategoryID, rules[i]); err != nil {
			return err
		}
		given = append(given, acl.ElementRule{ElementID: e.ID, SubjectType: rules[i].SubjectType, SubjectID: rules[i].SubjectID,
			Permissions: rules[i].Permissions, Actions: rules[i].Actions, GrantedBy: grantor(ctx)})
	}
	// the rules replace those of the category: who imports must not lock
	// themselves out of the page
	if !s.keepsGrant(ctx, e, given) {
		return apperr.Forbidden("you would lose the permission to give rights on this page")
	}
	if in.Test {
		return nil
	}
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockElementRules(ctx, tx, e.ID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM element_rules WHERE element_id=$1`, e.ID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return apperr.Conflict("the page has rules of its own already")
		}
		for _, r := range given {
			if _, err := tx.Exec(ctx, `INSERT INTO element_rules(element_id, subject_type, subject_id, permissions, actions, created_by)
				VALUES ($1,$2,$3,$4,$5,$6)`, e.ID, r.SubjectType, r.SubjectID, r.Permissions, r.Actions, r.GrantedBy); err != nil {
				return err
			}
		}
		if err := queueSearch(ctx, tx, e.ID); err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, "element.acl.import", "element", e.ID, nil, map[string]any{"rules": given}); err != nil {
			return err
		}
		if in.InTx != nil {
			return in.InTx(ctx, tx)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.aclChanged(ctx)
	return nil
}

// elementRulesFromSource turns the restrictions of a page in the source into
// rules of the page (see the comment at the top): never more than the
// source gave, never more than the subject has by its own rule on the
// category where the source did not restrict editing.
func elementRulesFromSource(view, edit []ImportedSubject, category []acl.Rule) []ElementRuleInput {
	same := func(a ImportedSubject, typ string, id *int64) bool {
		return a.Type == typ && (a.ID == nil) == (id == nil) && (a.ID == nil || *a.ID == *id)
	}
	inEdit := func(typ string, id *int64) bool {
		return slices.ContainsFunc(edit, func(x ImportedSubject) bool { return same(x, typ, id) })
	}
	// ownRule is the rule of the subject on the category (none: nothing)
	ownRule := func(typ string, id *int64) acl.Rule {
		for _, r := range category {
			if r.SubjectType == typ && (r.SubjectID == nil) == (id == nil) && (id == nil || *r.SubjectID == *id) {
				return r
			}
		}
		return acl.Rule{}
	}
	// the named permissions of a page (reading comments …) are those the
	// subject has by the rules of the category, its own or that of everybody
	// signed in: the rules of a page replace those of the category, and the
	// source restricts only viewing and editing
	pageActions := func(rules ...acl.Rule) []string {
		out := []string{}
		for _, r := range rules {
			for _, a := range r.Actions {
				if !slices.Contains(out, a) && perm.ValidateElement([]string{a}) == nil {
					out = append(out, a)
				}
			}
		}
		return out
	}
	var out []ElementRuleInput
	if len(view) > 0 {
		for _, v := range view {
			bits := acl.View
			own := ownRule(v.Type, v.ID)
			switch {
			case inEdit(v.Type, v.ID):
				bits |= acl.Edit
			case len(edit) == 0:
				bits |= own.Permissions & (acl.Edit | acl.Delete)
			}
			acts := pageActions(own)
			if v.Type == "user" || v.Type == "group" {
				acts = pageActions(own, ownRule("authenticated", nil))
			}
			out = append(out, ElementRuleInput{SubjectType: v.Type, SubjectID: v.ID, Permissions: bits, Actions: acts})
		}
		return out
	}
	// restricted for editing only: viewing stays as the category allows
	for _, r := range category {
		if r.Permissions&acl.View == 0 {
			continue
		}
		bits := acl.View
		if inEdit(r.SubjectType, r.SubjectID) {
			bits |= r.Permissions & (acl.Edit | acl.Delete)
		}
		out = append(out, ElementRuleInput{SubjectType: r.SubjectType, SubjectID: r.SubjectID, Permissions: bits, Actions: pageActions(r)})
	}
	return out
}
