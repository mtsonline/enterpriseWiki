package content

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// Rights of one element (see acl.Service.ElementPerms): rules that replace
// those of its category as soon as there is one, and an own classification.
// Who may give rights on the element (acl.Grant: managers of the category
// by a rule, administrators, or a rule on the element) changes them; nobody
// gives more than they have, also later (a rule shrinks with its grantor).

// ElementACL is the rights configuration of an element.
type ElementACL struct {
	ElementID  int64 `json:"element_id"`
	CategoryID int64 `json:"category_id"`
	// Classification set on the element; Effective is the strictest of the
	// element and its categories.
	Classification          int                `json:"classification"`
	EffectiveClassification int                `json:"effective_classification"`
	Hidden                  bool               `json:"hidden"`
	Rules                   []acl.ElementRule  `json:"rules"`
	Users                   map[int64]RuleUser `json:"users"`
	// Mine are the caller's permissions on the element.
	Mine []string `json:"mine"`
	// FromCategory: while the element has no rules, the rules of its
	// category that apply to it (to take over, see ElementRuleItem.From)
	FromCategory []acl.Rule `json:"from_category"`
}

// ElementRuleInput adds or changes a rule of an element.
type ElementRuleInput struct {
	SubjectType string `json:"subject_type"`
	SubjectID   *int64 `json:"subject_id"`
	// SubjectName names the user, group or role instead of SubjectID
	// (resolved by the route, see auth.ResolveSubject).
	SubjectName string   `json:"subject_name,omitempty"`
	Permissions acl.Perm `json:"permissions"`
	// Actions are named category permissions of plugins (comments …).
	Actions []string `json:"actions"`
	// Preset (reader, editor) sets permissions and actions.
	Preset string `json:"preset"`
}

// ElementRightsInput changes the classification of an element.
type ElementRightsInput struct {
	Classification *int `json:"classification"`
	// Rules, when given, replace the rules of the element in the same
	// transaction (the dialog Rights saves as one unit; elementrulesreplace.go).
	Rules *[]ElementRuleItem `json:"rules,omitempty"`
}

// requireGrant loads element id and checks that the caller may give rights
// on it.
func (s *Service) requireGrant(ctx context.Context, id int64) (*Element, error) {
	e, err := s.loadElement(ctx, s.pool, id, false)
	if err != nil {
		if identity.From(ctx) == nil {
			return nil, apperr.ErrUnauthorized
		}
		return nil, err
	}
	if err := s.requireElement(ctx, e, acl.Grant); err != nil {
		if errors.Is(err, apperr.ErrForbidden) {
			return nil, apperr.Forbidden("changing the rights of this page needs the permission to give rights on it")
		}
		return nil, err
	}
	return e, nil
}

// GetElementACL returns the rights of an element (needs the permission to
// give rights on it).
func (s *Service) GetElementACL(ctx context.Context, id int64) (*ElementACL, error) {
	e, err := s.requireGrant(ctx, id)
	if err != nil {
		return nil, err
	}
	rules, class, err := s.acl.ElementRules(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &ElementACL{ElementID: id, CategoryID: e.CategoryID, Classification: class, Hidden: e.Hidden, Rules: rules,
		EffectiveClassification: s.acl.ElementClassification(ctx, id, e.CategoryID), Mine: s.elementPerms(ctx, e).Strings()}
	var ids []int64
	for _, r := range rules {
		if r.SubjectType == "user" && r.SubjectID != nil {
			ids = append(ids, *r.SubjectID)
		}
		if r.GrantedBy != nil {
			ids = append(ids, *r.GrantedBy)
		}
	}
	out.FromCategory = []acl.Rule{}
	if len(rules) == 0 {
		if out.FromCategory, err = s.categoryRulesFor(ctx, e); err != nil {
			return nil, err
		}
		for _, r := range out.FromCategory {
			if r.SubjectType == "user" && r.SubjectID != nil {
				ids = append(ids, *r.SubjectID)
			}
			if r.GrantedBy != nil {
				ids = append(ids, *r.GrantedBy)
			}
		}
	}
	if out.Users, err = s.ruleUsers(ctx, ids); err != nil {
		return nil, err
	}
	return out, nil
}

// ruleUsers names the people of rules.
func (s *Service) ruleUsers(ctx context.Context, ids []int64) (map[int64]RuleUser, error) {
	users := map[int64]RuleUser{}
	if len(ids) == 0 {
		return users, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id, username || '@' || provider, display_name FROM users WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var uid int64
		var u RuleUser
		if err := rows.Scan(&uid, &u.Handle, &u.DisplayName); err != nil {
			return nil, err
		}
		users[uid] = u
	}
	return users, rows.Err()
}

// checkElementGrant validates a rule the caller wants to give on element e:
// only element bits, only what the caller has (administrators: anything),
// guests only view.
func (s *Service) checkElementGrant(ctx context.Context, e *Element, in *ElementRuleInput) error {
	if in.Preset != "" {
		switch in.Preset {
		case perm.Reader:
			in.Permissions, in.Actions = acl.View, perm.Preset(perm.Reader)
		case perm.Editor:
			in.Permissions, in.Actions = acl.View|acl.Edit|acl.Delete, perm.Preset(perm.Editor)
		default:
			return apperr.BadRequest("preset must be reader or editor")
		}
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
	if err := perm.Validate(perm.Category, in.Actions); err != nil {
		return err
	}
	switch in.SubjectType {
	case "guest", "authenticated":
		in.SubjectID = nil
	case "user", "group", "role":
		if in.SubjectID == nil || *in.SubjectID <= 0 {
			return apperr.BadRequest("subject_id is required")
		}
		if err := s.subjectExists(ctx, in.SubjectType, *in.SubjectID); err != nil {
			return err
		}
	default:
		return apperr.BadRequest("subject_type must be user, group, role, guest or authenticated")
	}
	if in.SubjectType == "guest" && (in.Permissions != acl.View || len(in.Actions) > 0) {
		return apperr.BadRequest("guests can only be granted view permission")
	}
	p := identity.From(ctx)
	if p.Admin() {
		return nil
	}
	mine := s.elementPerms(ctx, e)
	if in.Permissions&^mine != 0 {
		return apperr.BadRequest("you cannot grant permissions you do not have")
	}
	acts, err := s.acl.ElementActions(ctx, p, e.ID, e.CategoryID)
	if err != nil {
		return err
	}
	if in.Preset != "" {
		// a template gives the permissions of plugins in it that the
		// caller has (a new plugin permission does not block templates)
		in.Actions = slices.DeleteFunc(in.Actions, func(a string) bool { return !slices.Contains(acts, a) })
	}
	for _, a := range in.Actions {
		if !slices.Contains(acts, a) {
			return apperr.BadRequest("you cannot grant the permission %s, which you do not have", a)
		}
	}
	return nil
}

// newElementSubject checks that a new rule of a page may be for its person,
// group or role (subjectChoosable); all signed-in people and guests need no
// check. Changing a rule does not ask it again (the subject stays).
func (s *Service) newElementSubject(ctx context.Context, in ElementRuleInput) error {
	if in.SubjectID == nil {
		return nil
	}
	return s.subjectChoosable(ctx, in.SubjectType, *in.SubjectID)
}

// keepsGrant reports whether the caller still may give rights on e with the
// rules rules: administrators and managers of the category by a rule always,
// others only by a rule of the element with grant (the category gives grant
// to nobody else).
func (s *Service) keepsGrant(ctx context.Context, e *Element, rules []acl.ElementRule) bool {
	p := identity.From(ctx)
	cat, _ := s.acl.Perms(ctx, p, e.CategoryID)
	if p.Admin() || (cat&acl.Manage != 0 && s.acl.ManagesByRule(ctx, p, e.CategoryID)) {
		return true
	}
	for _, r := range rules {
		if r.Permissions&acl.Grant != 0 && acl.MatchesAny([]acl.Subject{{Type: r.SubjectType, ID: r.SubjectID}}, p) {
			return true
		}
	}
	return false
}

// AddElementRule gives permissions on an element.
func (s *Service) AddElementRule(ctx context.Context, id int64, in ElementRuleInput) (*acl.ElementRule, error) {
	e, err := s.requireGrant(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.checkElementGrant(ctx, e, &in); err != nil {
		return nil, err
	}
	if err := s.newElementSubject(ctx, in); err != nil {
		return nil, err
	}
	r := &acl.ElementRule{ElementID: id, SubjectType: in.SubjectType, SubjectID: in.SubjectID, Permissions: in.Permissions, Actions: in.Actions, GrantedBy: grantor(ctx)}
	// the first rule of an element replaces those of its category: the
	// caller must not lock themselves out
	rules, _, err := s.acl.ElementRules(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.keepsGrant(ctx, e, append(rules, *r)) {
		return nil, apperr.BadRequest("you would lose the permission to give rights on this page: give yourself a rule with it first")
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockElementRules(ctx, tx, id); err != nil {
			return err
		}
		var n int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM element_rules WHERE element_id=$1`, id).Scan(&n); err != nil {
			return err
		}
		if max := limits.Value(s.cfg.Get(), limits.ElementRules); n >= max {
			return apperr.BadRequest("at most %d rules per page (expert setting %s)", max, limits.ElementRules)
		}
		if err := tx.QueryRow(ctx, `INSERT INTO element_rules(element_id, subject_type, subject_id, permissions, actions, created_by)
			VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, id, r.SubjectType, r.SubjectID, r.Permissions, r.Actions, r.GrantedBy).Scan(&r.ID); err != nil {
			return err
		}
		if err := queueSearch(ctx, tx, id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "element.acl.add", "element", id, nil, r)
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return r, nil
}

// elementRule loads a rule and checks the permission to give rights on its
// element.
func (s *Service) elementRule(ctx context.Context, ruleID int64) (*acl.ElementRule, *Element, error) {
	var r acl.ElementRule
	err := s.pool.QueryRow(ctx, `SELECT id, element_id, subject_type, subject_id, permissions, actions, created_by, grantor_gone FROM element_rules WHERE id=$1`, ruleID).
		Scan(&r.ID, &r.ElementID, &r.SubjectType, &r.SubjectID, &r.Permissions, &r.Actions, &r.GrantedBy, &r.GrantorGone)
	if err != nil {
		if identity.From(ctx) == nil {
			return nil, nil, apperr.ErrUnauthorized
		}
		return nil, nil, apperr.NotFound("rule")
	}
	e, err := s.requireGrant(ctx, r.ElementID)
	if err != nil {
		if isNotFound(err) {
			return nil, nil, apperr.NotFound("rule")
		}
		return nil, nil, err
	}
	return &r, e, nil
}

// otherRules returns the rules of e without rule id.
func (s *Service) otherRules(ctx context.Context, e *Element, id int64) ([]acl.ElementRule, error) {
	rules, _, err := s.acl.ElementRules(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rules, func(r acl.ElementRule) bool { return r.ID == id }), nil
}

// UpdateElementRule changes the permissions of a rule of an element.
func (s *Service) UpdateElementRule(ctx context.Context, ruleID int64, in ElementRuleInput) (*acl.ElementRule, error) {
	r, e, err := s.elementRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}
	in.SubjectType, in.SubjectID = r.SubjectType, r.SubjectID // the subject stays
	if err := s.checkElementGrant(ctx, e, &in); err != nil {
		return nil, err
	}
	rest, err := s.otherRules(ctx, e, r.ID)
	if err != nil {
		return nil, err
	}
	before := *r
	// whoever changes a rule gives it from now on (and limits it)
	r.Permissions, r.Actions, r.GrantedBy, r.GrantorGone = in.Permissions, in.Actions, grantor(ctx), false
	if !s.keepsGrant(ctx, e, append(rest, *r)) {
		return nil, apperr.BadRequest("you would lose the permission to give rights on this page")
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockElementRules(ctx, tx, e.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE element_rules SET permissions=$2, actions=$3, created_by=$4, grantor_gone=false WHERE id=$1`, r.ID, r.Permissions, r.Actions, r.GrantedBy); err != nil {
			return err
		}
		if err := queueSearch(ctx, tx, e.ID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "element.acl.update", "element", e.ID, before, r)
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return r, nil
}

// DeleteElementRule removes a rule of an element.
func (s *Service) DeleteElementRule(ctx context.Context, ruleID int64) error {
	r, e, err := s.elementRule(ctx, ruleID)
	if err != nil {
		return err
	}
	rest, err := s.otherRules(ctx, e, r.ID)
	if err != nil {
		return err
	}
	if !s.keepsGrant(ctx, e, rest) {
		return apperr.BadRequest("you would lose the permission to give rights on this page")
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockElementRules(ctx, tx, e.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM element_rules WHERE id=$1`, r.ID); err != nil {
			return err
		}
		if err := queueSearch(ctx, tx, e.ID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "element.acl.delete", "element", e.ID, r, nil)
	})
	if err != nil {
		return err
	}
	s.aclChanged(ctx)
	return nil
}

// SetElementRights changes the classification of an element and, when
// given, replaces its rules, in one transaction (needs the permission to
// give rights on it).
func (s *Service) SetElementRights(ctx context.Context, id int64, in ElementRightsInput) (*ElementACL, error) {
	e, err := s.requireGrant(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Classification != nil && (*in.Classification < acl.Public || *in.Classification > acl.StrictConfidential) {
		return nil, apperr.BadRequest("classification: 0–3")
	}
	var plan *elementRulesPlan
	if in.Rules != nil {
		if plan, err = s.planElementRules(ctx, e, *in.Rules); err != nil {
			return nil, err
		}
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockElementRules(ctx, tx, id); err != nil {
			return err
		}
		if plan != nil {
			if err := plan.apply(ctx, tx); err != nil {
				return err
			}
		}
		before := map[string]any{"classification": e.Classification}
		after := map[string]any{"classification": e.Classification}
		if in.Classification != nil {
			if _, err := tx.Exec(ctx, `UPDATE elements SET classification=$2 WHERE id=$1`, id, *in.Classification); err != nil {
				return err
			}
			after["classification"] = *in.Classification
		}
		if err := queueSearch(ctx, tx, id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "element.rights", "element", id, before, after)
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return s.GetElementACL(ctx, id)
}

// AdoptElementRules copies the rules of its category that apply to an
// element into rules of the element (only while it has none), so that they
// can be restricted there. Only the bits of an element are kept; the copies
// keep their grantors, so nothing changes until one is changed or removed.
func (s *Service) AdoptElementRules(ctx context.Context, id int64) (*ElementACL, error) {
	e, err := s.requireGrant(ctx, id)
	if err != nil {
		return nil, err
	}
	applying, err := s.categoryRulesFor(ctx, e)
	if err != nil {
		return nil, err
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockElementRules(ctx, tx, id); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM element_rules WHERE element_id=$1`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return apperr.BadRequest("the page has rules of its own already")
		}
		if max := limits.Value(s.cfg.Get(), limits.ElementRules); int64(len(applying)) > max {
			return apperr.BadRequest("at most %d rules per page (expert setting %s)", max, limits.ElementRules)
		}
		if err := insertAdopted(ctx, tx, id, adoptedElementRules(id, applying)); err != nil {
			return err
		}
		if err := queueSearch(ctx, tx, id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "element.acl.adopt", "element", id, nil, map[string]any{"rules": len(applying)})
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return s.GetElementACL(ctx, id)
}

// adoptedElementRules are the rules of the category that applies to element
// id (categoryRulesFor), as rules of the element: viewing, editing and
// deleting, only for those who may view.
func adoptedElementRules(id int64, applying []acl.Rule) []acl.ElementRule {
	out := []acl.ElementRule{}
	for _, r := range applying {
		bits := r.Permissions & (acl.View | acl.Edit | acl.Delete)
		if bits&acl.View == 0 {
			continue
		}
		out = append(out, acl.ElementRule{ElementID: id, SubjectType: r.SubjectType, SubjectID: r.SubjectID, Permissions: bits,
			Actions: r.Actions, GrantedBy: r.GrantedBy, GrantorGone: r.GrantorGone})
	}
	return out
}

// insertAdopted stores adopted rules of an element (adoptedElementRules).
func insertAdopted(ctx context.Context, tx pgx.Tx, id int64, rules []acl.ElementRule) error {
	for _, r := range rules {
		if _, err := tx.Exec(ctx, `INSERT INTO element_rules(element_id, subject_type, subject_id, permissions, actions, created_by, grantor_gone)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, r.SubjectType, r.SubjectID, r.Permissions, r.Actions, r.GrantedBy, r.GrantorGone); err != nil {
			return err
		}
	}
	return nil
}

// GrantElementAccess answers a request for access to a page with a rule for
// one user (preset reader or editor), with the permission to give rights on
// it. A page without rules of its own takes over the rules of its category
// first, in the same transaction: its first rule would replace them and cut
// everybody else off.
func (s *Service) GrantElementAccess(ctx context.Context, id, userID int64, preset string) (*acl.ElementRule, error) {
	if preset != "reader" && preset != "editor" {
		return nil, apperr.BadRequest("preset must be reader or editor")
	}
	e, err := s.requireGrant(ctx, id)
	if err != nil {
		return nil, err
	}
	in := ElementRuleInput{SubjectType: "user", SubjectID: &userID, Preset: preset}
	if err := s.checkElementGrant(ctx, e, &in); err != nil {
		return nil, err
	}
	if err := s.newElementSubject(ctx, in); err != nil {
		return nil, err
	}
	r := &acl.ElementRule{ElementID: id, SubjectType: in.SubjectType, SubjectID: in.SubjectID, Permissions: in.Permissions, Actions: in.Actions, GrantedBy: grantor(ctx)}
	own, _, err := s.acl.ElementRules(ctx, id)
	if err != nil {
		return nil, err
	}
	var adopt []acl.ElementRule
	if len(own) == 0 {
		applying, err := s.categoryRulesFor(ctx, e)
		if err != nil {
			return nil, err
		}
		adopt = adoptedElementRules(id, applying)
		own = adopt
	}
	if !s.keepsGrant(ctx, e, append(slices.Clone(own), *r)) {
		return nil, apperr.BadRequest("you would lose the permission to give rights on this page: give yourself a rule with it first")
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.lockElementRules(ctx, tx, id); err != nil {
			return err
		}
		var n int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM element_rules WHERE element_id=$1`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			adopt = nil // rules of its own came in the meantime: they stay as they are
		}
		if max := limits.Value(s.cfg.Get(), limits.ElementRules); n+int64(len(adopt)) >= max {
			return apperr.BadRequest("at most %d rules per page (expert setting %s)", max, limits.ElementRules)
		}
		if len(adopt) > 0 {
			if err := insertAdopted(ctx, tx, id, adopt); err != nil {
				return err
			}
			if err := audit.Log(ctx, tx, "element.acl.adopt", "element", id, nil, map[string]any{"rules": len(adopt)}); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `INSERT INTO element_rules(element_id, subject_type, subject_id, permissions, actions, created_by)
			VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, id, r.SubjectType, r.SubjectID, r.Permissions, r.Actions, r.GrantedBy).Scan(&r.ID); err != nil {
			return err
		}
		if err := queueSearch(ctx, tx, id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "element.acl.add", "element", id, nil, r)
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return r, nil
}

// lockElementRules serializes changes of the rights of one element.
func (s *Service) lockElementRules(ctx context.Context, tx pgx.Tx, id int64) error {
	// acl: internal – row lock after requireGrant
	_, err := tx.Exec(ctx, `SELECT 1 FROM elements WHERE id=$1 FOR UPDATE`, id)
	return err
}

// queueSearch lets external search indexes take the element again (its
// viewers changed).
func queueSearch(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO search_changes(element_id) VALUES ($1)`, id)
	return err
}

// categoryRulesFor returns the rules of its category that apply to element
// e: the own rules of the category, else those of the nearest category
// above with rules.
func (s *Service) categoryRulesFor(ctx context.Context, e *Element) ([]acl.Rule, error) {
	own, inh, err := s.acl.Rules(ctx, e.CategoryID)
	if err != nil {
		return nil, err
	}
	if len(own) == 0 && len(inh) > 0 {
		return slices.DeleteFunc(slices.Clone(inh), func(r acl.Rule) bool { return r.CategoryID != inh[0].CategoryID }), nil
	}
	return own, nil
}
