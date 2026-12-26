package acl

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// RestrictPages is the category permission to give rights on single pages
// (core.elements.restrict).
const RestrictPages = "core.elements.restrict"

// ElementRule gives permissions on one element; as soon as an element has
// rules, they replace those of its category (managers of the category keep
// theirs).
type ElementRule struct {
	ID          int64  `json:"id"`
	ElementID   int64  `json:"element_id"`
	SubjectType string `json:"subject_type"`
	SubjectID   *int64 `json:"subject_id"`
	Permissions Perm   `json:"permissions"`
	// Actions are named category permissions of plugins (comments …) for
	// this element.
	Actions []string `json:"actions"`
	// GrantedBy, Effective …: as for Rule (a rule never gives more than its
	// grantor has on the element)
	GrantedBy        *int64   `json:"granted_by"`
	GrantorGone      bool     `json:"grantor_gone"`
	Effective        Perm     `json:"effective"`
	EffectiveActions []string `json:"effective_actions"`
	Limited          bool     `json:"limited"`
}

// ElementPerms returns the effective permissions of p on an element in
// categoryID (the element's category as stored). Every check of an element
// goes through it (or through ElementFilter for lists):
//   - without rules of the element: the permissions on the category;
//   - with rules: only they apply, except for administrators and managers
//     of the category (by a rule here or above);
//   - the strictest classification of the category and the element applies;
//   - archived, trashed categories and API keys narrow as for categories.
func (s *Service) ElementPerms(ctx context.Context, p *identity.Principal, elementID, categoryID int64) (Perm, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return None, err
	}
	return s.elemPerms(sn, p, elementID, categoryID), nil
}

// CanElement reports whether p has all bits of want on an element.
func (s *Service) CanElement(ctx context.Context, p *identity.Principal, elementID, categoryID int64, want Perm) bool {
	got, err := s.ElementPerms(ctx, p, elementID, categoryID)
	if err != nil {
		s.log.Error("acl check failed", "err", err)
		return false
	}
	return got&want == want
}

func (s *Service) elemPerms(sn *snapshot, p *identity.Principal, elementID, categoryID int64) Perm {
	if p != nil && p.Ceiling != nil {
		return s.elemPerms(sn, own(p), elementID, categoryID) & s.elemPerms(sn, p.Ceiling, elementID, categoryID)
	}
	out := s.perms(sn, p, categoryID)
	anc, ok := sn.ancestors[categoryID]
	if !ok {
		return None
	}
	admin := p != nil && p.IsAdmin
	manager := admin || s.manageByRule(sn, p, categoryID)
	ei := sn.elems[elementID]
	if ei != nil && !admin {
		for _, cid := range anc {
			if sn.deleted[cid] {
				return None
			}
		}
		if len(ei.rules) > 0 && !manager {
			out = None
			for _, r := range ei.rules {
				if matches(Rule{SubjectType: r.SubjectType, SubjectID: r.SubjectID}, p) {
					out |= r.Effective & ElementBits
				}
			}
			// the rules of the category Website cannot be restricted
			site, _ := sn.siteGrant(p)
			out |= s.perms(sn, p, categoryID) & site & ElementBits
		}
	}
	if manager && out&Manage != 0 {
		out |= Grant
	}
	// core.elements.restrict on the category: giving rights on its pages
	// without managing the category, only on pages one may view (rights are
	// given at most as one has them, and nobody locks themselves out)
	if sn.restrictUsed && out&View != 0 && out&Grant == 0 && p != nil && p.UserID > 0 && slices.Contains(s.actions(sn, p, categoryID), RestrictPages) {
		out |= Grant
	}
	if out == None {
		return None
	}
	if ei != nil {
		level := max(sn.level(anc), ei.class)
		if (p == nil || p.UserID <= 0) && level >= Internal {
			return None
		}
	}
	if sn.isArchived(anc) {
		out &= View | Manage
	}
	if p != nil && p.Via == "apikey" {
		mask := Perm(p.KeyPerms)
		if mask&Manage != 0 {
			mask |= Grant
		}
		out &= mask
		if p.KeyCategory != 0 && !contains(anc, p.KeyCategory) {
			return None
		}
	}
	return out
}

// ElementActions returns the named category permissions of p on an element:
// those of its rules when it has some (managers of the category keep those
// of the category), else those of the category; nothing without View on
// the element.
func (s *Service) ElementActions(ctx context.Context, p *identity.Principal, elementID, categoryID int64) ([]string, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	return s.elemActions(sn, p, elementID, categoryID), nil
}

func (s *Service) elemActions(sn *snapshot, p *identity.Principal, elementID, categoryID int64) []string {
	if p != nil && p.Ceiling != nil {
		return both(s.elemActions(sn, own(p), elementID, categoryID), s.elemActions(sn, p.Ceiling, elementID, categoryID))
	}
	ei := sn.elems[elementID]
	if ei == nil {
		return s.actions(sn, p, categoryID)
	}
	if s.elemPerms(sn, p, elementID, categoryID)&View == 0 {
		return nil
	}
	anc, ok := sn.ancestors[categoryID]
	if !ok || sn.isArchived(anc) {
		return nil
	}
	if p != nil && p.IsAdmin {
		return s.actions(sn, p, categoryID) // includes the API key checks
	}
	if p != nil && p.Via == "apikey" && (Perm(p.KeyPerms)&Edit == 0 || (p.KeyCategory != 0 && !contains(anc, p.KeyCategory))) {
		return nil
	}
	set := map[string]bool{}
	if len(ei.rules) == 0 || s.manageByRule(sn, p, categoryID) {
		for _, a := range s.actions(sn, p, categoryID) {
			set[a] = true
		}
	} else {
		for _, r := range ei.rules {
			if matches(Rule{SubjectType: r.SubjectType, SubjectID: r.SubjectID}, p) {
				for _, a := range r.EffectiveActions {
					set[a] = true
				}
			}
		}
	}
	out := guestsOnly(p, perm.Expand(keysOf(set)))
	slices.Sort(out)
	return out
}

// CanElementAction reports whether p has the named category permission
// action on an element.
func (s *Service) CanElementAction(ctx context.Context, p *identity.Principal, elementID, categoryID int64, action string) bool {
	if d, ok := perm.Lookup(action); !ok || d.Scope != perm.Category {
		s.log.Error("permission check for an undeclared category permission – declare it in plugin.json", "permission", action)
		return false
	}
	acts, err := s.ElementActions(ctx, p, elementID, categoryID)
	if err != nil {
		s.log.Error("acl check failed", "err", err)
		return false
	}
	return slices.Contains(acts, action)
}

// ElementClassification returns the classification of an element: the
// strictest of its category (and above) and its own.
func (s *Service) ElementClassification(ctx context.Context, elementID, categoryID int64) int {
	sn, err := s.load(ctx)
	if err != nil {
		return StrictConfidential // fail closed
	}
	l := sn.level(sn.ancestors[categoryID])
	if ei := sn.elems[elementID]; ei != nil && ei.class > l {
		l = ei.class
	}
	return l
}

// ElementFilter restricts a query on elements to those p has a permission
// on. Build the condition with SQL.
type ElementFilter struct {
	All   bool    // no restriction by category (administrators)
	Cats  []int64 // categories with the permission (for elements without own settings)
	Hide  []int64 // elements in these categories without the permission
	Extra []int64 // elements outside these categories with the permission
}

// ElementFilter returns the filter for elements on which p has want.
func (s *Service) ElementFilter(ctx context.Context, p *identity.Principal, want Perm) (ElementFilter, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return ElementFilter{}, err
	}
	f := ElementFilter{Cats: []int64{}, Hide: []int64{}, Extra: []int64{}}
	if p != nil && p.IsAdmin && p.Via != "apikey" {
		f.All = true
		return f, nil
	}
	ok := map[int64]bool{}
	for id := range sn.ancestors {
		if s.perms(sn, p, id)&want == want {
			ok[id] = true
			f.Cats = append(f.Cats, id)
		}
	}
	for id, ei := range sn.elems {
		has := s.elemPerms(sn, p, id, ei.cat)&want == want
		switch {
		case ok[ei.cat] && !has:
			f.Hide = append(f.Hide, id)
		case !ok[ei.cat] && has:
			f.Extra = append(f.Extra, id)
		}
	}
	slices.Sort(f.Cats)
	slices.Sort(f.Hide)
	slices.Sort(f.Extra)
	return f, nil
}

// SQL returns the condition for the element alias (e.g. "e") and appends
// its arguments to args: elements in Cats that are not hidden, or in Extra.
func (f ElementFilter) SQL(alias string, args *[]any) string {
	return f.SQLWith(alias, func(v any) string {
		*args = append(*args, v)
		return "$" + strconv.Itoa(len(*args))
	})
}

// SQLWith is SQL for query builders: arg adds an argument and returns its
// placeholder.
func (f ElementFilter) SQLWith(alias string, arg func(any) string) string {
	if f.All {
		return "TRUE"
	}
	a, b, c := arg(f.Cats), arg(f.Hide), arg(f.Extra)
	return "((" + InList(alias+".category_id", a, "bigint") + " AND NOT " + InList(alias+".id", b, "bigint") + ") OR " + InList(alias+".id", c, "bigint") + ")"
}

// Planned returns the arguments of a query with lists of InList for
// pgx, asking PostgreSQL for a plan made for these values
// (pgx.QueryExecModeExec) instead of the generic plan of a prepared
// statement. Only then does the planner know how long the lists are: a
// generic plan assumes 10 values and, with 100 000 categories, checks the
// pages one category at a time (5 times slower in the load test of large
// wikis). Planning each time costs well under a millisecond; use it for
// queries over many pages (search, lists, reports), not for single rows.
func Planned(args []any) []any { return append([]any{pgx.QueryExecModeExec}, args...) }

// InList is the condition "col is one of the values of the array ph" (a
// placeholder; typ is the type of the values, for example "bigint"). It is
// written as IN over unnest instead of col = ANY(ph): for an array given as
// a parameter (the generic plan of a prepared statement) PostgreSQL walks
// the whole array for every row, which takes seconds with the tens of
// thousands of categories of a large wiki, while the subquery is hashed
// once (load test of large wikis, 24.12.2026). The array holds no NULL, so
// NOT InList is the plain opposite.
func InList(col, ph, typ string) string {
	return "(" + col + " IN (SELECT unnest(" + ph + "::" + typ + "[])))"
}

// Allows reports whether the filter lets an element through (for results
// that were not filtered in the query).
func (f ElementFilter) Allows(elementID, categoryID int64) bool {
	if f.All {
		return true
	}
	if _, found := slices.BinarySearch(f.Extra, elementID); found {
		return true
	}
	if _, found := slices.BinarySearch(f.Cats, categoryID); !found {
		return false
	}
	_, hidden := slices.BinarySearch(f.Hide, elementID)
	return !hidden
}

// Restricted reports whether an element has own settings (rules or an own
// classification); its moves must invalidate the snapshot.
func (s *Service) Restricted(ctx context.Context, elementID int64) bool {
	sn, err := s.load(ctx)
	if err != nil {
		return true
	}
	return sn.elems[elementID] != nil
}

// ElementRules returns the rules of an element and its own classification.
func (s *Service) ElementRules(ctx context.Context, elementID int64) (rules []ElementRule, class int, err error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, 0, err
	}
	rules = []ElementRule{}
	if ei := sn.elems[elementID]; ei != nil {
		rules = append(rules, ei.rules...)
		class = ei.class
	}
	return rules, class, nil
}

// ElementViewers is Viewers for elements with own settings: the subjects
// that may view the element (for a search index that stores viewers).
func (s *Service) ElementViewers(ctx context.Context, elementID, categoryID int64) ([]string, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	return sn.elemViewers(elementID, categoryID), nil
}

func (sn *snapshot) elemViewers(elementID, categoryID int64) []string {
	ei := sn.elems[elementID]
	if ei == nil {
		return sn.viewers(categoryID)
	}
	anc, ok := sn.ancestors[categoryID]
	if !ok {
		return []string{}
	}
	for _, cid := range anc {
		if sn.deleted[cid] {
			return []string{}
		}
	}
	internal := max(sn.level(anc), ei.class) >= Internal
	seen := map[string]bool{}
	out := []string{}
	add := func(t string) {
		if t == "guest" && internal {
			t = "authenticated"
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	if len(ei.rules) > 0 {
		// managers of the category (here or above) keep access
		for _, r := range sn.managers(sn.rulePath(anc)) {
			add(subjectToken(r.SubjectType, r.SubjectID))
		}
		for _, r := range ei.rules {
			if r.Effective&View != 0 {
				add(subjectToken(r.SubjectType, r.SubjectID))
			}
		}
		// the rules of the category Website cannot be restricted
		for _, r := range sn.rules[SiteCategory] {
			if r.Effective&View != 0 {
				add(subjectToken(r.SubjectType, r.SubjectID))
			}
		}
	} else {
		for _, t := range sn.viewers(categoryID) {
			add(t)
		}
	}
	slices.Sort(out)
	return out
}

func subjectToken(t string, id *int64) string {
	if id != nil {
		return t + ":" + strconv.FormatInt(*id, 10)
	}
	return t
}

// SubjectElementRules are the rules of one subject on one element.
type SubjectElementRules struct {
	ElementID  int64         `json:"id"`
	CategoryID int64         `json:"category_id"`
	Rules      []ElementRule `json:"rules"`
}

// ElementRulesOf returns the element rules of a subject (for the permission
// overview), per element.
func (s *Service) ElementRulesOf(ctx context.Context, subjectType string, subjectID *int64) ([]SubjectElementRules, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	out := []SubjectElementRules{}
	for id, ei := range sn.elems {
		var mine []ElementRule
		for _, r := range ei.rules {
			if r.SubjectType == subjectType && (subjectID == nil || (r.SubjectID != nil && *r.SubjectID == *subjectID)) {
				mine = append(mine, r)
			}
		}
		if len(mine) > 0 {
			out = append(out, SubjectElementRules{ElementID: id, CategoryID: ei.cat, Rules: mine})
		}
	}
	slices.SortFunc(out, func(a, b SubjectElementRules) int { return cmp.Compare(a.ElementID, b.ElementID) })
	return out, nil
}
