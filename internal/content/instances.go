package content

import (
	"context"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// Instance loads an instance of a plugin (an element of a type with instance
// permissions) that the caller may view.
func (s *Service) Instance(ctx context.Context, elementID int64) (acl.Instance, error) {
	cat, typ, err := s.viewableType(ctx, elementID)
	if err != nil {
		return acl.Instance{}, err
	}
	if len(perm.InstanceKeys(typ)) == 0 {
		return acl.Instance{}, apperr.BadRequest("elements of type %q have no permissions of their own", typ)
	}
	return acl.Instance{ID: elementID, Type: typ, CategoryID: cat}, nil
}

// viewableType returns the category and the type of an element the caller
// may view.
func (s *Service) viewableType(ctx context.Context, elementID int64) (int64, string, error) {
	cat, err := s.ElementCategory(ctx, elementID, acl.View)
	if err != nil {
		return 0, "", err
	}
	var typ string
	// acl: checked above (ElementCategory)
	if err := s.pool.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, elementID).Scan(&typ); err != nil {
		return 0, "", apperr.NotFound("element")
	}
	return cat, typ, nil
}

// InstanceRightsView is what GET /elements/{id}/rights returns.
type InstanceRightsView struct {
	Type string `json:"type"`
	// CategoryID is the category of the instance (its groups apply there).
	CategoryID int64 `json:"category_id"`
	// Available are the permissions of the type (key, label, description).
	Available []perm.Def `json:"available"`
	// Mine are the caller's own permissions on the instance.
	Mine []string `json:"mine"`
	// Rules of the instance, only for those who may manage it.
	Rules []InstanceRuleView `json:"rules,omitempty"`
	// Manage: the caller may change the rules.
	Manage bool `json:"manage"`
}

// InstanceRuleView is a rule with the name of its subject.
type InstanceRuleView struct {
	acl.InstanceRule
	Name string `json:"name"`
}

// manageKey is the permission that manages instances of typ (the one whose
// key ends in ".manage"); empty if the type has none.
func manageKey(typ string) string {
	for _, k := range perm.InstanceKeys(typ) {
		if d, _ := perm.Lookup(k); d.Instance == typ && len(k) > 7 && k[len(k)-7:] == ".manage" {
			return k
		}
	}
	return ""
}

// InstanceRights returns the permissions of an instance for the caller.
func (s *Service) InstanceRights(ctx context.Context, elementID int64) (*InstanceRightsView, error) {
	// a type without permissions of its own: nothing available (the tab
	// "Additional permissions" says so)
	if _, typ, err := s.viewableType(ctx, elementID); err != nil {
		return nil, err
	} else if len(perm.InstanceKeys(typ)) == 0 {
		return &InstanceRightsView{Type: typ, Available: []perm.Def{}, Mine: []string{}}, nil
	}
	inst, err := s.Instance(ctx, elementID)
	if err != nil {
		return nil, err
	}
	p := identity.From(ctx)
	mine, err := s.acl.InstanceActions(ctx, p, inst)
	if err != nil {
		return nil, err
	}
	v := &InstanceRightsView{Type: inst.Type, CategoryID: inst.CategoryID, Available: []perm.Def{}, Mine: mine}
	for _, k := range perm.InstanceKeys(inst.Type) {
		d, _ := perm.Lookup(k)
		v.Available = append(v.Available, d)
	}
	mk := manageKey(inst.Type)
	v.Manage = mk != "" && slices.Contains(mine, mk)
	if !v.Manage {
		return v, nil
	}
	rules, err := s.acl.InstanceRules(ctx, elementID)
	if err != nil {
		return nil, err
	}
	v.Rules = []InstanceRuleView{}
	for _, r := range rules {
		v.Rules = append(v.Rules, InstanceRuleView{InstanceRule: r, Name: s.subjectName(ctx, r.SubjectType, r.SubjectID)})
	}
	return v, nil
}

// subjectName is the display name of a user, group or role ("" for
// authenticated).
func (s *Service) subjectName(ctx context.Context, typ string, id *int64) string {
	if id == nil {
		return ""
	}
	var q string
	switch typ {
	case "user":
		q = `SELECT COALESCE(NULLIF(display_name, ''), username) FROM users WHERE id=$1`
	case "group":
		q = `SELECT name FROM groups WHERE id=$1`
	case "role":
		q = `SELECT name FROM roles WHERE id=$1`
	default:
		return ""
	}
	var name string
	_ = s.pool.QueryRow(ctx, q, *id).Scan(&name)
	return name
}

// InstanceRuleInput is one rule to set.
type InstanceRuleInput struct {
	SubjectType string `json:"subject_type"`
	SubjectID   *int64 `json:"subject_id"`
	// SubjectName names the user, group or role instead of SubjectID
	// (resolved by the route, see auth.ResolveSubject).
	SubjectName string   `json:"subject_name,omitempty"`
	Actions     []string `json:"actions"`
}

// MaxInstanceRules limits the rules of one instance.
const MaxInstanceRules = 500

// SetInstanceRights replaces the rules of an instance. It needs the manage
// permission of the instance, and nobody grants a permission they do not
// have themselves (administrators and managers of the category have all).
func (s *Service) SetInstanceRights(ctx context.Context, elementID int64, in []InstanceRuleInput) (*InstanceRightsView, error) {
	inst, err := s.Instance(ctx, elementID)
	if err != nil {
		return nil, err
	}
	p := identity.From(ctx)
	mine, err := s.acl.InstanceActions(ctx, p, inst)
	if err != nil {
		return nil, err
	}
	mk := manageKey(inst.Type)
	if mk == "" || !slices.Contains(mine, mk) {
		return nil, apperr.Forbidden("changing the permissions of this %s needs the permission %q", inst.Type, mk)
	}
	if len(in) > MaxInstanceRules {
		return nil, apperr.BadRequest("at most %d rules per instance", MaxInstanceRules)
	}
	allowed := perm.InstanceKeys(inst.Type)
	before, err := s.acl.InstanceRules(ctx, elementID)
	if err != nil {
		return nil, err
	}
	// the list is saved as a whole: whoever has a rule here already stays,
	// even if the caller may not list them; new ones must be choosable
	had := map[string]bool{}
	for _, r := range before {
		if r.SubjectID != nil {
			had[r.SubjectType+":"+strconv.FormatInt(*r.SubjectID, 10)] = true
		}
	}
	seen := map[string]bool{}
	for i, r := range in {
		switch r.SubjectType {
		case "user", "group", "role":
			if r.SubjectID == nil || *r.SubjectID <= 0 {
				return nil, apperr.BadRequest("rule %d: subject_id is required", i+1)
			}
			check := func(ctx context.Context, kind string, id int64) error {
				return s.subjectChoosable(ctx, place{cat: inst.CategoryID}, kind, id)
			}
			if had[r.SubjectType+":"+strconv.FormatInt(*r.SubjectID, 10)] {
				check = s.subjectExists
			}
			if err := check(ctx, r.SubjectType, *r.SubjectID); err != nil {
				return nil, err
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
				return nil, apperr.BadRequest("rule %d: %q is not a permission of %s", i+1, a, inst.Type)
			}
			if !slices.Contains(mine, a) {
				return nil, apperr.Forbidden("you cannot grant %q: you do not have it yourself", a)
			}
		}
		key := r.SubjectType
		if r.SubjectID != nil {
			key += ":" + strconv.FormatInt(*r.SubjectID, 10)
		}
		if seen[key] {
			return nil, apperr.BadRequest("rule %d: one rule per person, group or role", i+1)
		}
		seen[key] = true
		slices.Sort(in[i].Actions)
		in[i].Actions = slices.Compact(in[i].Actions)
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// lock the instance: concurrent changes of its rules apply one after another
		// acl: internal – row lock after the check
		if _, err := tx.Exec(ctx, `SELECT 1 FROM elements WHERE id=$1 FOR UPDATE`, elementID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM instance_rules WHERE element_id=$1`, elementID); err != nil {
			return err
		}
		for _, r := range in {
			if _, err := tx.Exec(ctx, `INSERT INTO instance_rules(element_id, subject_type, subject_id, actions, created_by) VALUES ($1,$2,$3,$4,$5)`,
				elementID, r.SubjectType, r.SubjectID, r.Actions, nullID(ctx)); err != nil {
				return err
			}
		}
		return audit.Log(ctx, tx, "instance.rights", "element", elementID, before, in)
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return s.InstanceRights(ctx, elementID)
}

// InstanceLabelsOf returns what the labels of an instance need: its
// plugin (owner of the texts) and whether the caller may change them
// (manage of the instance). The caller must be able to view it.
func (s *Service) InstanceLabelsOf(ctx context.Context, elementID int64) (plugin string, manage bool, err error) {
	inst, err := s.Instance(ctx, elementID)
	if err != nil {
		return "", false, err
	}
	s.types.mu.RLock()
	r, ok := s.types.types[inst.Type]
	s.types.mu.RUnlock()
	if !ok || !s.enabled(r.pluginID) {
		return "", false, apperr.NotFound("element type")
	}
	mine, err := s.acl.InstanceActions(ctx, identity.From(ctx), inst)
	if err != nil {
		return "", false, err
	}
	mk := manageKey(inst.Type)
	return r.pluginID, mk != "" && slices.Contains(mine, mk), nil
}

// maxInstanceScan bounds the pages of a type looked at for one list of
// instances: a person may see more pages of the type than they may use,
// and the list checks each one in memory; whoever has more finds theirs
// with the search (q).
const maxInstanceScan = 2000

// FindInstances lists the pages of the element type typ on which the
// caller has the instance permission key (for the choice of an instance in
// the settings of a block), by title, at most limit of them (default 50,
// at most 200). q filters by the title. key must be an instance
// permission of typ.
func (s *Service) FindInstances(ctx context.Context, typ, key, q, lang string, limit int) ([]FoundElement, error) {
	if d, ok := perm.Lookup(key); !ok || d.Instance == "" || d.Instance != typ {
		return nil, apperr.BadRequest("%s is not a permission of instances of %s", key, typ)
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	p := identity.From(ctx)
	out := []FoundElement{}
	const page = 500
	for offset := 0; offset < maxInstanceScan && len(out) < limit; offset += page {
		list, _, _, err := s.FindElements(ctx, FindOptions{Q: q, Type: typ, Sort: "title", Lang: lang, Limit: page, Offset: offset})
		if err != nil {
			return nil, err
		}
		for _, e := range list {
			// the rules of instances are in memory (acl snapshot): no query per page
			if s.acl.CanInstance(ctx, p, acl.Instance{ID: e.ID, Type: e.Type, CategoryID: e.CategoryID}, key) {
				out = append(out, e)
				if len(out) == limit {
					break
				}
			}
		}
		if len(list) < page {
			break
		}
	}
	return out, nil
}
