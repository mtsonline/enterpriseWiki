package content

import (
	"context"
	"slices"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// Content on behalf of an instance ("via"): a blog, a FAQ … lets people with
// its instance permissions create and change content in its own categories,
// without page permissions there. The core checks everything; plugins only
// say where their content lives (InstanceScoper).

// InstanceScope is where the content of an instance lives.
type InstanceScope struct {
	// Categories that new content may go into (e.g. the category of a blog
	// and its subcategories).
	Categories []int64
	// Types of elements created on behalf of the instance (e.g. core.html).
	Types []string
}

// InstanceScoper is implemented by element types with instance permissions
// whose instances hold content (blog, FAQ …).
type InstanceScoper interface {
	InstanceScope(ctx context.Context, s *Service, instanceID int64) (*InstanceScope, error)
}

// instanceKey returns the instance permission of typ whose key ends in
// "."+name; "" if the type has none. The single permissions of an instance
// with content (decision of the project owner, 04.12.2026): write (new
// content), edit_own and delete_own (one's own), edit and delete (all),
// manage (settings, sections, permissions) and admin.
func instanceKey(typ, name string) string {
	for _, k := range perm.InstanceKeys(typ) {
		if strings.HasSuffix(k, "."+name) {
			return k
		}
	}
	return ""
}

// isInstanceType reports whether elements of typ have instance permissions.
func isInstanceType(typ string) bool { return len(perm.InstanceKeys(typ)) > 0 }

// scopeOf returns the scope of instance inst (nil if the type has none).
func (s *Service) scopeOf(ctx context.Context, inst acl.Instance) (*InstanceScope, error) {
	sc, ok := s.Type(inst.Type).(InstanceScoper)
	if !ok {
		return nil, nil
	}
	// the scope is resolved with the rights of the system: it is the
	// configuration of the instance, checked against the caller below
	return sc.InstanceScope(ctx, s, inst.ID)
}

// requireVia checks that the caller may create an element of type typ in
// categoryID on behalf of instance via, and returns the instance.
func (s *Service) requireVia(ctx context.Context, via, categoryID int64, typ string) (acl.Instance, error) {
	p := identity.From(ctx)
	if p == nil {
		return acl.Instance{}, apperr.ErrUnauthorized
	}
	inst, err := s.Instance(ctx, via)
	if err != nil {
		return acl.Instance{}, err
	}
	scope, err := s.scopeOf(ctx, inst)
	if err != nil {
		return acl.Instance{}, err
	}
	if scope == nil {
		return acl.Instance{}, apperr.BadRequest("elements of type %q hold no content of their own (via)", inst.Type)
	}
	if !slices.Contains(scope.Categories, categoryID) {
		return acl.Instance{}, apperr.BadRequest("the category is not part of this %s", inst.Type)
	}
	if !slices.Contains(scope.Types, typ) {
		return acl.Instance{}, apperr.BadRequest("this %s does not hold elements of type %q", inst.Type, typ)
	}
	// the target: the caller sees it, it is not archived
	if err := s.require(ctx, categoryID, acl.View); err != nil {
		return acl.Instance{}, err
	}
	if s.acl.Archived(ctx, categoryID) {
		return acl.Instance{}, apperr.BadRequest("the category is archived (read-only)")
	}
	if key := instanceKey(inst.Type, "write"); key == "" || !s.acl.CanInstance(ctx, p, inst, key) {
		return acl.Instance{}, apperr.Forbidden("writing here needs the permission %q of this %s", instanceKey(inst.Type, "write"), inst.Type)
	}
	return inst, nil
}

// instancePerms adds what instance permissions allow on element e that was
// created through an instance: changing it with "edit" (or "edit_own" for
// one's own), deleting it with "delete" (or "delete_own" for one's own).
// Only while the element is still in the scope of the instance, never in
// archived categories and never without seeing it.
func (s *Service) instancePerms(ctx context.Context, e *Element, cat acl.Perm) acl.Perm {
	// rules of the element replace those of the category: the instance's
	// permissions do not apply either
	if e.OwnerInstance == nil || cat&acl.View == 0 || e.OwnRules {
		return acl.None
	}
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 || s.acl.Archived(ctx, e.CategoryID) {
		return acl.None
	}
	g := s.grantOf(ctx, *e.OwnerInstance)
	if g == nil {
		return acl.None
	}
	return g.perms(e, p.UserID)
}

// instanceGrant is what the caller may do through an instance: its scope
// and the caller's instance permissions (loaded once, used for many
// elements of the instance).
type instanceGrant struct {
	inst  acl.Instance
	scope *InstanceScope
	acts  []string
}

// grantOf loads the grant of instance id for the caller (nil: none, also
// when the caller may not see the instance).
func (s *Service) grantOf(ctx context.Context, id int64) *instanceGrant {
	inst, err := s.Instance(ctx, id)
	if err != nil {
		return nil
	}
	scope, err := s.scopeOf(ctx, inst)
	if err != nil || scope == nil {
		return nil
	}
	acts, err := s.acl.InstanceActions(ctx, identity.From(ctx), inst)
	if err != nil {
		return nil
	}
	return &instanceGrant{inst: inst, scope: scope, acts: acts}
}

// perms are the permissions the grant gives user uid on element e (which
// must belong to the instance): only inside its scope and for its types.
func (g *instanceGrant) perms(e *Element, uid int64) acl.Perm {
	if !slices.Contains(g.scope.Categories, e.CategoryID) || !slices.Contains(g.scope.Types, e.Type) {
		return acl.None
	}
	own := e.CreatedByID != nil && *e.CreatedByID == uid
	has := func(name string) bool {
		k := instanceKey(g.inst.Type, name)
		return k != "" && slices.Contains(g.acts, k)
	}
	var out acl.Perm
	if has("edit") || (own && has("edit_own")) {
		out |= acl.Edit
	}
	if has("delete") || (own && has("delete_own")) {
		out |= acl.Delete
	}
	return out
}

// ElementAccess checks want on element id like ElementCategory, but counts
// the permissions of the instance the element was created through (a blog
// post, a task: see elementPerms), and returns its category. For plugins
// that change parts of an element (e.g. its properties): the same rights
// as saving it in the editor.
func (s *Service) ElementAccess(ctx context.Context, id int64, want acl.Perm) (int64, error) {
	e, err := s.loadElement(ctx, s.pool, id, false)
	if err != nil {
		if identity.From(ctx) == nil {
			return 0, apperr.ErrUnauthorized
		}
		return 0, err
	}
	if err := s.requireElement(ctx, e, want); err != nil {
		return 0, err
	}
	return e.CategoryID, nil
}

// InstanceEditable returns which of the elements ids the caller may change
// through the instance they were created through (on top of the rights of
// their categories, which the caller checks itself). Each instance is
// loaded once, so a long list costs a few queries only.
func (s *Service) InstanceEditable(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 || len(ids) == 0 {
		return out, nil
	}
	els, err := s.loadElements(ctx, ids)
	if err != nil {
		return nil, err
	}
	view, err := s.acl.ElementFilter(ctx, p, acl.View)
	if err != nil {
		return nil, err
	}
	grants := map[int64]*instanceGrant{}
	for id, e := range els {
		if e.OwnerInstance == nil || e.OwnRules || !view.Allows(e.ID, e.CategoryID) || s.acl.Archived(ctx, e.CategoryID) {
			continue
		}
		g, ok := grants[*e.OwnerInstance]
		if !ok {
			g = s.grantOf(ctx, *e.OwnerInstance)
			grants[*e.OwnerInstance] = g
		}
		if g != nil && g.perms(e, p.UserID)&acl.Edit != 0 {
			out[id] = true
		}
	}
	return out, nil
}

// elementPerms are the caller's permissions on element e: those of its
// category, plus those of the instance it was created through. For an
// instance itself (a blog), changing it needs the manage permission of the
// instance – editing pages in the category is not enough.
func (s *Service) elementPerms(ctx context.Context, e *Element) acl.Perm {
	p := identity.From(ctx)
	cat, err := s.acl.ElementPerms(ctx, p, e.ID, e.CategoryID)
	if err != nil {
		return acl.None
	}
	out := cat | s.instancePerms(ctx, e, cat)
	if isInstanceType(e.Type) {
		out &^= acl.Edit
		if key := instanceKey(e.Type, "manage"); key != "" && cat&acl.View != 0 &&
			s.acl.CanInstance(ctx, p, acl.Instance{ID: e.ID, Type: e.Type, CategoryID: e.CategoryID}, key) {
			out |= acl.Edit
		}
	}
	return out
}

// requireElement checks want on element e (see elementPerms): 401 for
// guests, 404 without seeing it, else 403.
func (s *Service) requireElement(ctx context.Context, e *Element, want acl.Perm) error {
	got := s.elementPerms(ctx, e)
	if got&want == want {
		return nil
	}
	if identity.From(ctx) == nil {
		return apperr.ErrUnauthorized
	}
	if got&acl.View == 0 {
		return apperr.NotFound("element")
	}
	if isInstanceType(e.Type) && want&acl.Edit != 0 {
		return apperr.Forbidden("changing this %s needs the permission %q", e.Type, instanceKey(e.Type, "manage"))
	}
	return apperr.ErrForbidden
}

// requireMove checks moving element e to categoryID: Delete on the source
// and Create on the target, or – for an element created through an
// instance – changing it there (edit, or edit_own for one's own), as long
// as both categories belong to the instance.
func (s *Service) requireMove(ctx context.Context, e *Element, categoryID int64) error {
	if e.OwnerInstance != nil {
		if s.instancePerms(ctx, e, s.elementPerms(ctx, e))&acl.Edit != 0 {
			if inst, err := s.Instance(ctx, *e.OwnerInstance); err == nil {
				if scope, err := s.scopeOf(ctx, inst); err == nil && scope != nil && slices.Contains(scope.Categories, categoryID) {
					if err := s.require(ctx, categoryID, acl.View); err != nil {
						return err
					}
					if s.acl.Archived(ctx, categoryID) {
						return apperr.BadRequest("the category is archived (read-only)")
					}
					return nil
				}
			}
		}
	}
	if err := s.requireElement(ctx, e, acl.Delete); err != nil {
		return err
	}
	return s.require(ctx, categoryID, acl.Create)
}

// CanEditElement returns nil if the caller may change element id (page
// permissions of its category or permissions of the instance it belongs
// to), e.g. for live editing.
func (s *Service) CanEditElement(ctx context.Context, id int64) error {
	e, err := s.loadElement(ctx, s.pool, id, false)
	if err != nil {
		if identity.From(ctx) == nil {
			return apperr.ErrUnauthorized
		}
		return err
	}
	return s.requireElement(ctx, e, acl.Edit)
}

// requireViaCategory checks that the caller may create a section below
// parentID on behalf of instance via: the manage permission of the
// instance, the parent belongs to it, is visible and not archived.
func (s *Service) requireViaCategory(ctx context.Context, via, parentID int64) (acl.Instance, error) {
	p := identity.From(ctx)
	if p == nil {
		return acl.Instance{}, apperr.ErrUnauthorized
	}
	inst, err := s.Instance(ctx, via)
	if err != nil {
		return acl.Instance{}, err
	}
	scope, err := s.scopeOf(ctx, inst)
	if err != nil {
		return acl.Instance{}, err
	}
	if scope == nil || !slices.Contains(scope.Categories, parentID) {
		return acl.Instance{}, apperr.BadRequest("the category is not part of this %s", inst.Type)
	}
	if err := s.require(ctx, parentID, acl.View); err != nil {
		return acl.Instance{}, err
	}
	if err := s.notArchived(ctx, parentID); err != nil {
		return acl.Instance{}, err
	}
	if key := instanceKey(inst.Type, "manage"); key == "" || !s.acl.CanInstance(ctx, p, inst, key) {
		return acl.Instance{}, apperr.Forbidden("adding sections needs the permission %q of this %s", instanceKey(inst.Type, "manage"), inst.Type)
	}
	return inst, nil
}

type viaKey struct{}

// withVia records the checked instance a new element is created on behalf
// of, for the checks of its fields (see ViaFrom).
func withVia(ctx context.Context, instanceID int64) context.Context {
	return context.WithValue(ctx, viaKey{}, instanceID)
}

// ViaFrom returns the instance a new element is being created on behalf
// of (0: none). It is set only after requireVia accepted the instance, so
// field checks (e.g. who may assign tasks) can rely on it.
func ViaFrom(ctx context.Context) int64 {
	id, _ := ctx.Value(viaKey{}).(int64)
	return id
}
