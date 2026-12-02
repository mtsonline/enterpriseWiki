package acl

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// The rules of the permission model (decided by the project owner on
// 01.12.2026):
//
//   - A category with own rules uses only them: they replace the rules of
//     the categories above, for everybody (also people who have no access
//     above). A category without rules takes those of the nearest category
//     above with rules. The same holds for an element with rules and its
//     category.
//   - Whoever manages a category manages everything below it, also where
//     own rules restrict the others.
//   - The rules of the category Website (0) are administrative rights: they
//     always apply and cannot be restricted below (02.12.2026, SiteCategory).
//   - Nobody gives more than they have: a rule never gives more than its
//     grantor has at its place, now. When the grantor loses permissions,
//     the rules they gave shrink with them, and so do the rules given from
//     there on. Rules given by administrators or by the system (setup, demo;
//     no grantor) apply in full. Deleting or disabling a person changes
//     nobody's access: a disabled grantor still limits their rules as
//     before, and before a person is deleted, the rules they gave are fixed
//     at what they give at that moment (FreezeGrants; grantor_gone).
//
// The effect of every rule is worked out once per snapshot (resolve):
// starting from the rules that apply in full, a rule gets what its grantor
// has, until nothing changes any more. Every step only adds, so the result
// is the smallest consistent one; cycles ("A gives B, B gives A") give
// nothing by themselves.

// PrincipalLoader reads the grantors of rules with their groups, roles and
// global permissions, within the transaction of the snapshot. Disabled
// users are read as well: disabling a person does not change the access of
// others (decision of the project owner, 01.12.2026).
type PrincipalLoader func(ctx context.Context, tx pgx.Tx, ids []int64) ([]*identity.Principal, error)

// SetGrantorLoader sets how grantors are read (the user accounts belong to
// package auth). Without it, only rules of the system apply.
func (s *Service) SetGrantorLoader(f PrincipalLoader) {
	s.grantorLoader = f
	s.Invalidate()
}

// SiteCategory is the category "Website" (category 0, decisions of the
// project owner, 01.12. and 02.12.2026): a real category beside the tree
// that holds what belongs to the whole website. For permissions it is the
// administrative level above every top-level category: its rules always
// apply, on every category, element and instance, and nothing below can
// restrict them – not the rules of a category, of a personal space or of an
// element. So they are for administrators, auditors and the like; access
// for everybody is given on the top-level categories and inherited from
// there. Rules for all signed-in people or for guests never apply on it
// (they would open every personal space), see siteWide.
const SiteCategory int64 = 0

// siteWide reports whether r is a rule of the category Website for all
// signed-in people or for guests. Such rules cannot be added (package
// content refuses them) and, where one exists from before, give nothing.
func siteWide(r Rule) bool {
	return r.CategoryID == SiteCategory && (r.SubjectType == "guest" || r.SubjectType == "authenticated")
}

// rulePath is the path with the category Website in front (it is the root
// above the tree): the categories whose rules can count for its last one.
func (sn *snapshot) rulePath(anc []int64) []int64 {
	if len(anc) == 0 || anc[0] == SiteCategory {
		return anc
	}
	if _, ok := sn.ancestors[SiteCategory]; !ok {
		return anc
	}
	return append([]int64{SiteCategory}, anc...)
}

// treePath is the path without the category Website.
func treePath(anc []int64) []int64 {
	if len(anc) > 0 && anc[0] == SiteCategory {
		return anc[1:]
	}
	return anc
}

// siteGrant are the permissions and named permissions the rules of the
// category Website give p; they apply everywhere. Whoever manages it has
// all permissions everywhere.
func (sn *snapshot) siteGrant(p *identity.Principal) (Perm, map[string]bool) {
	var out Perm
	acts := map[string]bool{}
	for _, r := range sn.rules[SiteCategory] {
		if matches(r, p) {
			out |= r.Effective
			for _, a := range r.EffectiveActions {
				acts[a] = true
			}
		}
	}
	if out&Manage != 0 {
		out = All
	}
	return out, acts
}

// grantedPerms are the permissions the rules give p on the last category of
// a path (without administrators, global permissions, archive and API
// keys): those of the nearest category with rules, all of them for whoever
// manages a category above, and always those of the category Website.
func (sn *snapshot) grantedPerms(p *identity.Principal, anc []int64) Perm {
	site, _ := sn.siteGrant(p)
	tp := treePath(anc)
	var out Perm
	ruled := -1
	for i, cid := range tp {
		if len(sn.rules[cid]) > 0 {
			ruled = i
		}
		if i > 0 && out&Manage != 0 {
			out = All // manages the category above: everything below
			continue
		}
		out = None
		if ruled >= 0 {
			for _, r := range sn.rules[tp[ruled]] {
				if matches(r, p) {
					out |= r.Effective
				}
			}
		}
	}
	return site | out
}

// grantedActions are the named permissions the rules give p on the last
// category of a path: those of the nearest category with rules (whoever
// manages a category above keeps those they have there), and always those
// of the category Website.
func (sn *snapshot) grantedActions(p *identity.Principal, anc []int64) map[string]bool {
	_, site := sn.siteGrant(p)
	tp := treePath(anc)
	acts := map[string]bool{}
	var out Perm
	ruled := -1
	for i, cid := range tp {
		if len(sn.rules[cid]) > 0 {
			ruled = i
		}
		if i > 0 && out&Manage != 0 {
			out = All
			if ruled == i {
				for _, r := range sn.rules[cid] {
					if matches(r, p) {
						for _, a := range r.EffectiveActions {
							acts[a] = true
						}
					}
				}
			}
			continue
		}
		out = None
		acts = map[string]bool{}
		if ruled >= 0 {
			for _, r := range sn.rules[tp[ruled]] {
				if matches(r, p) {
					out |= r.Effective
					for _, a := range r.EffectiveActions {
						acts[a] = true
					}
				}
			}
		}
	}
	for a := range site {
		acts[a] = true
	}
	return acts
}

// managers are the rules that make someone manage the last category of a
// path or one above it (they keep everything below). anc is a rule path
// (rulePath) or a part of one.
func (sn *snapshot) managers(anc []int64) []Rule {
	var out []Rule
	ruled := -1
	for i, cid := range anc {
		if len(sn.rules[cid]) > 0 {
			ruled = i
		}
		if ruled == i || (ruled >= 0 && i == len(anc)-1) {
			for _, r := range sn.rules[anc[ruled]] {
				if r.Effective&Manage != 0 && !slices.ContainsFunc(out, func(x Rule) bool { return x.ID == r.ID }) {
					out = append(out, r)
				}
			}
		}
	}
	return out
}

// managesAbove reports whether r makes its subjects manage a category above
// the last one of the path.
func (sn *snapshot) managesAbove(r Rule, anc []int64) bool {
	anc = sn.rulePath(anc)
	if len(anc) < 2 {
		return false
	}
	return slices.ContainsFunc(sn.managers(anc[:len(anc)-1]), func(x Rule) bool { return x.ID == r.ID })
}

// deletedPath reports whether a category on the path is in the trash.
func (sn *snapshot) deletedPath(anc []int64) bool {
	for _, cid := range anc {
		if sn.deleted[cid] {
			return true
		}
	}
	return false
}

// grantorPerms are the permissions of a grantor on a category, as they
// limit the rules the grantor gave there: what the rules give them, Manage
// with the global category administration; nothing in the trash.
func (sn *snapshot) grantorPerms(g *identity.Principal, anc []int64) Perm {
	if g.IsAdmin {
		return All
	}
	if sn.deletedPath(anc) {
		return None
	}
	out := sn.grantedPerms(g, anc)
	if perm.HasP(g, "core.categories.admin") {
		out |= Manage
	}
	return out
}

// grantorElemPerms are the permissions of a grantor on an element.
func (sn *snapshot) grantorElemPerms(g *identity.Principal, elementID int64, anc []int64) Perm {
	if g.IsAdmin {
		return All | Grant
	}
	out := sn.grantorPerms(g, anc)
	manager := sn.grantedPerms(g, anc)&Manage != 0
	if ei := sn.elems[elementID]; ei != nil && len(ei.rules) > 0 && !manager {
		out = None
		for _, r := range ei.rules {
			if matches(Rule{SubjectType: r.SubjectType, SubjectID: r.SubjectID}, g) {
				out |= r.Effective & ElementBits
			}
		}
		site, _ := sn.siteGrant(g) // cannot be restricted by element rules
		out |= site & ElementBits
	}
	if manager {
		out |= Grant
	}
	return out
}

// anchored reports whether a rule applies in full: given by the system, by
// an administrator, or fixed when its grantor was deleted (gone).
func (sn *snapshot) anchored(grantedBy *int64) bool {
	if grantedBy == nil {
		return true
	}
	g := sn.grantors[*grantedBy]
	return g != nil && g.IsAdmin
}

// limitActions keeps the named permissions the grantor has.
func limitActions(want []string, has map[string]bool) []string {
	out := []string{}
	for _, a := range want {
		if has[a] {
			out = append(out, a)
		}
	}
	return out
}

// resolve works out the effect of every rule (see the top of this file).
func (sn *snapshot) resolve() {
	type ref struct {
		cat  int64
		i    int
		elem int64 // element rules: the element (cat is its category)
	}
	var open []ref
	for cid, rules := range sn.rules {
		for i := range rules {
			r := &rules[i]
			if siteWide(*r) {
				r.Effective, r.EffectiveActions = None, []string{}
				continue
			}
			if sn.anchored(r.GrantedBy) {
				r.Effective, r.EffectiveActions = r.Permissions, slices.Clone(r.Actions)
			} else {
				r.Effective, r.EffectiveActions = None, []string{}
				open = append(open, ref{cat: cid, i: i})
			}
		}
	}
	for id, ei := range sn.elems {
		for i := range ei.rules {
			r := &ei.rules[i]
			if sn.anchored(r.GrantedBy) {
				r.Effective, r.EffectiveActions = r.Permissions, slices.Clone(r.Actions)
			} else {
				r.Effective, r.EffectiveActions = None, []string{}
				open = append(open, ref{cat: ei.cat, i: i, elem: id})
			}
		}
	}
	// every round only adds; at most one round per rule (plus the last
	// one without change)
	for range len(open) + 1 {
		changed := false
		for _, o := range open {
			anc, ok := sn.ancestors[o.cat]
			if !ok {
				continue
			}
			var gb *int64
			if o.elem == 0 {
				gb = sn.rules[o.cat][o.i].GrantedBy
			} else {
				gb = sn.elems[o.elem].rules[o.i].GrantedBy
			}
			if gb == nil {
				continue // grantor deleted
			}
			g := sn.grantors[*gb]
			if g == nil {
				continue // unknown (cannot happen with the foreign key): the rule gives nothing
			}
			has := perm.Expand(keysOf(sn.grantedActions(g, anc)))
			hasSet := map[string]bool{}
			for _, a := range has {
				hasSet[a] = true
			}
			if g.IsAdmin {
				for _, a := range perm.Keys(perm.Category) {
					hasSet[a] = true
				}
			}
			if o.elem == 0 {
				r := &sn.rules[o.cat][o.i]
				eff := r.Permissions & sn.grantorPerms(g, anc)
				acts := limitActions(r.Actions, hasSet)
				if eff != r.Effective || len(acts) != len(r.EffectiveActions) {
					r.Effective, r.EffectiveActions, changed = eff, acts, true
				}
			} else {
				r := &sn.elems[o.elem].rules[o.i]
				eff := r.Permissions & sn.grantorElemPerms(g, o.elem, anc)
				acts := limitActions(r.Actions, hasSet)
				if eff != r.Effective || len(acts) != len(r.EffectiveActions) {
					r.Effective, r.EffectiveActions, changed = eff, acts, true
				}
			}
		}
		if !changed {
			break
		}
	}
	for _, rules := range sn.rules {
		for i := range rules {
			rules[i].Limited = rules[i].Effective != rules[i].Permissions || len(rules[i].EffectiveActions) != len(rules[i].Actions)
		}
	}
	for _, ei := range sn.elems {
		for i := range ei.rules {
			ei.rules[i].Limited = ei.rules[i].Effective != ei.rules[i].Permissions || len(ei.rules[i].EffectiveActions) != len(ei.rules[i].Actions)
		}
	}
}

// FreezeGrants fixes the rules a person gave at what they give now, before
// the person is deleted (decision of the project owner, 01.12.2026: deleting
// a person changes nobody's access; nobody gets permissions by it). Each
// rule keeps its effect, never more: its permissions become those it gives
// at this moment, it has no grantor any more (grantor_gone) and from then
// on applies like a rule of the system. Whoever manages the place can
// change it as before. Runs in the transaction that deletes the person,
// with a snapshot built anew.
func (s *Service) FreezeGrants(ctx context.Context, tx pgx.Tx, userID int64) error {
	s.Invalidate()
	sn, err := s.load(ctx)
	if err != nil {
		return err
	}
	by := func(g *int64) bool { return g != nil && *g == userID }
	for _, rules := range sn.rules {
		for _, r := range rules {
			if !by(r.GrantedBy) {
				continue
			}
			// acl: internal – the rules of a person who is deleted
			if _, err := tx.Exec(ctx, `UPDATE acl_rules SET permissions=$2, actions=$3, created_by=NULL, grantor_gone=true WHERE id=$1 AND created_by=$4`,
				r.ID, r.Effective, r.EffectiveActions, userID); err != nil {
				return err
			}
		}
	}
	for _, ei := range sn.elems {
		for _, r := range ei.rules {
			if !by(r.GrantedBy) {
				continue
			}
			// acl: internal – the rules of a person who is deleted
			if _, err := tx.Exec(ctx, `UPDATE element_rules SET permissions=$2, actions=$3, created_by=NULL, grantor_gone=true WHERE id=$1 AND created_by=$4`,
				r.ID, r.Effective, r.EffectiveActions, userID); err != nil {
				return err
			}
		}
	}
	// a rule given meanwhile (after the snapshot) gives nothing rather than
	// more than its grantor had
	for _, t := range []string{"acl_rules", "element_rules"} {
		if _, err := tx.Exec(ctx, `UPDATE `+t+` SET permissions=0, actions='{}', created_by=NULL, grantor_gone=true WHERE created_by=$1`, userID); err != nil {
			return err
		}
	}
	return nil
}
