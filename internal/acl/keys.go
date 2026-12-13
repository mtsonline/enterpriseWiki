package acl

import (
	"context"

	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// accessBits are the core's keys of the access bits of a category, as
// plugin manifests and the action register name them.
var accessBits = map[string]Perm{
	"core.category.view": View, "core.category.edit": Edit, "core.category.create": Create,
	"core.category.delete": Delete, "core.category.manage": Manage,
}

// CategoryKey reports whether key is a permission checked on a category:
// an access bit of the core, a part of managing, or a named category
// permission of a plugin.
func CategoryKey(key string) bool {
	if _, ok := accessBits[key]; ok {
		return true
	}
	d, ok := perm.Lookup(key)
	return ok && d.Scope == perm.Category
}

// CanKey reports whether p has the category permission key on category id,
// whatever kind it is: an access bit of the core (core.category.view …),
// a part of managing a category (core.categories.settings …), or a named
// category permission of a plugin. An unknown or global key is never
// granted here.
func (s *Service) CanKey(ctx context.Context, p *identity.Principal, categoryID int64, key string) bool {
	if bit, ok := accessBits[key]; ok {
		return s.Can(ctx, p, categoryID, bit)
	}
	d, ok := perm.Lookup(key)
	switch {
	case !ok || d.Scope != perm.Category:
		return false
	case d.ManagePart:
		return s.CanPart(ctx, p, categoryID, key)
	}
	return s.CanAction(ctx, p, categoryID, key)
}

// CanElementKey is CanKey on one element in category id: the element's
// own rules apply to the access bits and the named permissions; the parts
// of managing belong to the category.
func (s *Service) CanElementKey(ctx context.Context, p *identity.Principal, elementID, categoryID int64, key string) bool {
	if bit, ok := accessBits[key]; ok {
		return s.CanElement(ctx, p, elementID, categoryID, bit)
	}
	d, ok := perm.Lookup(key)
	switch {
	case !ok || d.Scope != perm.Category:
		return false
	case d.ManagePart:
		return s.CanPart(ctx, p, categoryID, key)
	}
	return s.CanElementAction(ctx, p, elementID, categoryID, key)
}
