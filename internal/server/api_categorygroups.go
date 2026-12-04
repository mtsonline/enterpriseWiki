package server

import (
	"context"
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/content"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesCategoryGroups: the groups of a category, managed there with the part
// core.categories.members (content.Service, categorygroups.go).
func (s *Server) routesCategoryGroups() {
	// GET /api/v1/categories/{id}/groups – the groups of a category with their members
	// action: core.categories.groups.list
	s.handle("GET /api/v1/categories/{id}/groups", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.CategoryGroups(r.Context(), id)
	})
	// GET /api/v1/categories/{id}/usable-groups – the groups of categories that
	// rules here may name (those of this category, and those of the categories
	// above that apply below); the groups of the site come from /api/v1/groups
	// action: core.categories.groups.usable
	s.handle("GET /api/v1/categories/{id}/usable-groups", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.UsableCategoryGroups(r.Context(), id)
	})
	// POST /api/v1/categories/{id}/groups {"name", "description", "scope": "category"|"subtree"|"global"}
	// action: core.categories.groups.create
	s.handle("POST /api/v1/categories/{id}/groups", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.CategoryGroupInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		g, err := s.app.Content.CreateCategoryGroup(r.Context(), id, in)
		if err != nil {
			return nil, err
		}
		return h.Created{V: g}, nil
	})
	// action: core.categories.groups.update
	s.handle("PUT /api/v1/category-groups/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.CategoryGroupInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.UpdateCategoryGroup(r.Context(), id, in)
	})
	// action: core.categories.groups.delete
	s.handle("DELETE /api/v1/category-groups/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Content.DeleteCategoryGroup(r.Context(), id)
	})
	member := func(add bool) h.Handler {
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			id, err := h.PathID(r, "id")
			if err != nil {
				return nil, err
			}
			uid, err := h.PathID(r, "user")
			if err != nil {
				return nil, err
			}
			return h.NoContent{}, s.app.Content.SetCategoryGroupMember(r.Context(), id, uid, add)
		}
	}
	// action: core.categories.groups.members.add
	s.handle("PUT /api/v1/category-groups/{id}/members/{user}", member(true))
	// action: core.categories.groups.members.remove
	s.handle("DELETE /api/v1/category-groups/{id}/members/{user}", member(false))
}

// withGroupCategories names the category of each group of a category in a
// list of groups (auth.Group or auth.GroupName) as "category": its titles,
// only when the caller may view it (otherwise an empty object: the group
// is still shown as one of a category).
func (s *Server) withGroupCategories(ctx context.Context, list any) (any, error) {
	var ids []int64
	collect := func(id *int64) {
		if id != nil {
			ids = append(ids, *id)
		}
	}
	switch l := list.(type) {
	case []auth.Group:
		for _, g := range l {
			collect(g.CategoryID)
		}
	case []auth.GroupName:
		for _, g := range l {
			collect(g.CategoryID)
		}
	default:
		return list, nil
	}
	if len(ids) == 0 {
		return list, nil
	}
	titles, err := s.app.Content.VisibleCategoryTitles(ctx, ids)
	if err != nil {
		return nil, err
	}
	name := func(id *int64) map[string]string {
		if id == nil {
			return nil
		}
		if t, ok := titles[*id]; ok {
			return t
		}
		return map[string]string{}
	}
	var out []any
	switch l := list.(type) {
	case []auth.Group:
		for _, g := range l {
			out = append(out, groupWithCategory{Group: g, Category: name(g.CategoryID)})
		}
	case []auth.GroupName:
		for _, g := range l {
			out = append(out, groupNameWithCategory{GroupName: g, Category: name(g.CategoryID)})
		}
	}
	return out, nil
}

type groupWithCategory struct {
	auth.Group
	Category map[string]string `json:"category,omitempty"`
}

type groupNameWithCategory struct {
	auth.GroupName
	Category map[string]string `json:"category,omitempty"`
}
