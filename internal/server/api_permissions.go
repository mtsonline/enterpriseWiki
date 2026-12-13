package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/content"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// routesPermissions registers the permissions of categories: the rules of
// one category, changing a rule and the central overview of who may do what.
func (s *Server) routesPermissions() {
	// declared permissions (for the permission dialogs of categories and roles)
	// action: core.permissions.list
	s.handle("GET /api/v1/permissions", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		presets := map[string]any{}
		for _, name := range []string{perm.Reader, perm.Editor, perm.Manager, perm.Guest} {
			bits, acts, _ := content.PresetPerms(name)
			presets[name] = map[string]any{"permissions": bits, "actions": acts}
		}
		groups := map[string]string{"core": "Core"}
		for _, p := range s.app.Kernel.List() {
			groups[p.ID] = p.Name
		}
		return map[string]any{"permissions": perm.All(), "presets": presets, "bits": acl.Names, "groups": groups}, nil
	})
	// action: core.categories.acl.update
	s.handle("PUT /api/v1/acl/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.RuleInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.UpdateRule(r.Context(), id, in)
	})
	// POST /api/v1/acl/{id}/transfer {"subject_type", "subject_id"}: the rule
	// goes with the same permissions to another person, group or role
	// ("transfer management"); only to one the caller may list
	// action: core.categories.acl.transfer
	s.handle("POST /api/v1/acl/{id}/transfer", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var to content.Subject
		if err := h.Decode(r, &to); err != nil {
			return nil, err
		}
		if err := s.subjectByName(r.Context(), to.SubjectType, &to.SubjectID, to.SubjectName); err != nil {
			return nil, err
		}
		return s.app.Content.TransferRule(r.Context(), id, to)
	})
	// GET /api/v1/permissions/overview?subject_type=user&subject_id=3 (or
	// &subject_name=lea) – the
	// categories the caller may manage with the rules and effective
	// permissions of one user, group or role
	// action: core.permissions.overview
	s.handle("GET /api/v1/permissions/overview", func(w http.ResponseWriter, r *http.Request) (any, error) {
		me, err := requireUser(r)
		if err != nil {
			return nil, err
		}
		typ := r.URL.Query().Get("subject_type")
		var sid *int64
		if v := r.URL.Query().Get("subject_id"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return nil, apperr.BadRequest("invalid subject_id")
			}
			sid = &n
		}
		// only for people, groups and roles the caller may list (by id or by
		// subject_name)
		if err := s.subjectByName(r.Context(), typ, &sid, r.URL.Query().Get("subject_name")); err != nil {
			return nil, err
		}
		if err := s.subjectVisible(r.Context(), typ, sid); err != nil {
			return nil, err
		}
		return s.permissionOverview(r.Context(), me, typ, sid)
	})
}

// overviewRow is one category in the central permission overview.
type overviewRow struct {
	ID       int64             `json:"id"`
	ParentID *int64            `json:"parent_id"`
	Depth    int               `json:"depth"`
	Titles   map[string]string `json:"titles"`
	Personal bool              `json:"personal"` // a personal space
	// PersonalRoot: the category Personal that holds the personal spaces
	PersonalRoot bool         `json:"personal_root"`
	Rules        []acl.Rule   `json:"rules"`     // rules of the subject attached here
	Effective    []string     `json:"effective"` // effective permissions (bits and actions)
	Sources      []acl.Source `json:"sources"`   // where they come from
	// Elements of the category with rules of the subject (only those the
	// caller may give rights on)
	Elements []overviewElement `json:"elements"`
}

type overviewElement struct {
	acl.SubjectElementRules
	Titles map[string]string `json:"titles"`
	// Effective are the subject's permissions on the element
	Effective []string `json:"effective"`
}

func (s *Server) permissionOverview(ctx context.Context, me *identity.Principal, typ string, sid *int64) ([]overviewRow, error) {
	var subject *identity.Principal
	switch typ {
	case "user":
		if sid == nil {
			return nil, apperr.BadRequest("subject_id is required")
		}
		p, err := s.app.Auth.LoadPrincipal(ctx, *sid)
		if err != nil {
			return nil, err
		}
		subject = p
	case "group", "role":
		if sid == nil {
			return nil, apperr.BadRequest("subject_id is required")
		}
		subject = &identity.Principal{UserID: -1} // matches the rules of the group or role only
		if typ == "group" {
			subject.Groups = []int64{*sid}
		} else {
			subject.Roles = []int64{*sid}
		}
	case "guest":
		sid = nil
	case "authenticated":
		sid, subject = nil, &identity.Principal{UserID: -1}
	default:
		return nil, apperr.BadRequest("subject_type must be user, group, role, guest or authenticated")
	}
	rows, err := s.app.DB.Query(ctx, `SELECT id, parent_id, nlevel(path) - 1, titles, space ? 'personal', personal_root
		FROM categories WHERE deleted_at IS NULL ORDER BY path`)
	if err != nil {
		return nil, err
	}
	cats, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (overviewRow, error) {
		var o overviewRow
		return o, r.Scan(&o.ID, &o.ParentID, &o.Depth, &o.Titles, &o.Personal, &o.PersonalRoot)
	})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(cats))
	for i, c := range cats {
		ids[i] = c.ID
	}
	mine, err := s.app.ACL.PermsMap(ctx, me, ids)
	if err != nil {
		return nil, err
	}
	rules, err := s.app.ACL.RulesOf(ctx, typ, sid)
	if err != nil {
		return nil, err
	}
	byCat := map[int64][]acl.Rule{}
	for _, r := range rules {
		byCat[r.CategoryID] = append(byCat[r.CategoryID], r)
	}
	var subjectPerms map[int64]acl.Perm
	if subject != nil {
		if subjectPerms, err = s.app.ACL.PermsMap(ctx, subject, ids); err != nil {
			return nil, err
		}
	}
	// rules of the subject on single elements
	erules, err := s.app.ACL.ElementRulesOf(ctx, typ, sid)
	if err != nil {
		return nil, err
	}
	byCatEl := map[int64][]overviewElement{}
	if len(erules) > 0 {
		eids := make([]int64, len(erules))
		for i, x := range erules {
			eids[i] = x.ElementID
		}
		titles := map[int64]map[string]string{}
		// acl: checked below (CanElement with grant)
		trows, err := s.app.DB.Query(ctx, `SELECT id, titles FROM elements WHERE id = ANY($1) AND deleted_at IS NULL`, eids)
		if err != nil {
			return nil, err
		}
		for trows.Next() {
			var id int64
			var t map[string]string
			if err := trows.Scan(&id, &t); err != nil {
				trows.Close()
				return nil, err
			}
			titles[id] = t
		}
		trows.Close()
		for _, x := range erules {
			t, ok := titles[x.ElementID]
			if !ok || !s.app.ACL.CanElement(ctx, me, x.ElementID, x.CategoryID, acl.Grant) {
				continue
			}
			o := overviewElement{SubjectElementRules: x, Titles: t, Effective: []string{}}
			if subject != nil {
				perms, _ := s.app.ACL.ElementPerms(ctx, subject, x.ElementID, x.CategoryID)
				acts, _ := s.app.ACL.ElementActions(ctx, subject, x.ElementID, x.CategoryID)
				o.Effective = append(perms.Strings(), acts...)
			}
			byCatEl[x.CategoryID] = append(byCatEl[x.CategoryID], o)
		}
	}
	out := []overviewRow{}
	for _, c := range cats {
		if mine[c.ID]&acl.Manage == 0 {
			continue // only categories the caller manages
		}
		c.Rules = byCat[c.ID]
		if c.Rules == nil {
			c.Rules = []acl.Rule{}
		}
		c.Effective = []string{}
		c.Sources = []acl.Source{}
		c.Elements = byCatEl[c.ID]
		if c.Elements == nil {
			c.Elements = []overviewElement{}
		}
		if subject != nil {
			c.Effective = subjectPerms[c.ID].Strings()
			acts, _ := s.app.ACL.Actions(ctx, subject, c.ID)
			c.Effective = append(c.Effective, acts...)
			c.Sources, _ = s.app.ACL.Explain(ctx, subject, c.ID)
		}
		out = append(out, c)
	}
	return out, nil
}

// subjectByName sets *id from name (subject_name: user name, wiki user
// name, visible confirmed e-mail address, group or role name;
// auth.ResolveSubject) when one is given. Only subjects the caller may list
// are found; any other name gets the same answer as a name nobody has.
func (s *Server) subjectByName(ctx context.Context, kind string, id **int64, name string) error {
	if name == "" {
		return nil
	}
	if *id != nil {
		return apperr.BadRequest("give subject_id or subject_name, not both")
	}
	switch kind {
	case "user", "group", "role":
	default:
		return apperr.BadRequest("subject_name is only for users, groups and roles")
	}
	n, err := s.app.Auth.ResolveSubject(ctx, kind, name)
	if errors.Is(err, auth.ErrNotInView) {
		return content.SubjectUnavailable(kind, name)
	}
	if err != nil {
		return err
	}
	*id = &n
	return nil
}

// subjectVisible refuses a person, group or role the caller may not list
// (auth.SubjectInView) with the same answer as one that does not exist
// (content.SubjectUnavailable), so it tells nothing about the people,
// groups and roles outside the caller's view. New rules are checked in the
// content service (SetSubjectCheck); this is for the routes that name
// subjects outside it.
// subjectVisibleAt is subjectVisible for a use at a page or category
// (target "element" or "category"): a group of a category must apply at its
// category (content.Service.SiteGroupsAt), all others as subjectVisible.
func (s *Server) subjectVisibleAt(ctx context.Context, kind string, id *int64, target string, targetID int64) error {
	if kind == "group" && id != nil {
		cat, err := s.app.Content.TargetCategory(ctx, target, targetID)
		if err != nil {
			return err
		}
		site, err := s.app.Content.SiteGroupsAt(ctx, cat, []int64{*id})
		if err != nil {
			return err
		}
		if len(site) == 0 {
			return nil // a group of a category that applies there
		}
	}
	return s.subjectVisible(ctx, kind, id)
}

func (s *Server) subjectVisible(ctx context.Context, kind string, id *int64) error {
	if id == nil {
		return nil
	}
	if err := s.app.Auth.SubjectInView(ctx, kind, *id); errors.Is(err, auth.ErrNotInView) {
		return content.SubjectUnavailable(kind, *id)
	} else if err != nil {
		return err
	}
	return nil
}
