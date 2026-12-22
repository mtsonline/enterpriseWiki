package server

import (
	"context"
	"net/http"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/watch"
)

func (s *Server) routesDrafts() {
	// ---------------------------------------------------------------- drafts
	// GET /api/v1/drafts?category=ID|element=ID – drafts the caller may see (without both: own drafts)
	// action: core.drafts.list
	s.handle("GET /api/v1/drafts", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.app.Content.Drafts(r.Context(), int64(h.QueryInt(r, "category", 0)), int64(h.QueryInt(r, "element", 0)))
	})
	// action: core.drafts.create
	s.handle("POST /api/v1/drafts", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in content.DraftInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		d, err := s.app.Content.SaveDraft(r.Context(), 0, in)
		return h.Created{V: d}, err
	})
	// action: core.drafts.get
	s.handle("GET /api/v1/drafts/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.GetDraft(r.Context(), id)
	})
	// action: core.drafts.update
	s.handle("PUT /api/v1/drafts/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.DraftInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.SaveDraft(r.Context(), id, in)
	})
	// action: core.drafts.delete
	s.handle("DELETE /api/v1/drafts/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Content.DeleteDraft(r.Context(), id)
	})
	// POST /api/v1/drafts/{id}/publish {category_id, at, notify, options}
	// action: core.drafts.publish
	s.handle("POST /api/v1/drafts/{id}/publish", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.PublishInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.PublishDraft(r.Context(), id, in)
	})
	// action: core.drafts.unschedule
	s.handle("DELETE /api/v1/drafts/{id}/schedule", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Content.Unschedule(r.Context(), id)
	})

	// ---------------------------------------------------------------- templates
	// action: core.templates.list
	s.handle("GET /api/v1/templates", func(w http.ResponseWriter, r *http.Request) (any, error) {
		cat, _ := strconv.ParseInt(r.URL.Query().Get("category"), 10, 64)
		kind := r.URL.Query().Get("kind")
		if kind == "" {
			kind = "page"
		}
		return s.app.Content.TemplatesOfKind(r.Context(), kind, r.URL.Query().Get("type"), 0, cat)
	})
	// action: core.templates.get
	s.handle("GET /api/v1/templates/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		list, err := s.app.Content.Templates(r.Context(), "", id, 0)
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return nil, apperr.NotFound("template")
		}
		return list[0], nil
	})
	// action: core.templates.create
	s.handle("POST /api/v1/templates", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in content.TemplateInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		t, err := s.app.Content.SaveTemplate(r.Context(), 0, in)
		return h.Created{V: t}, err
	})
	// action: core.templates.update
	s.handle("PUT /api/v1/templates/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.TemplateInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.SaveTemplate(r.Context(), id, in)
	})
	// action: core.templates.fill
	// The body of a page template with the values of its variables put in,
	// to create a page from it (nothing is stored).
	s.handle("POST /api/v1/templates/{id}/fill", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Values map[string]string `json:"values"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.FillTemplate(r.Context(), id, in.Values)
	})
	// action: core.templates.delete
	s.handle("DELETE /api/v1/templates/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Content.DeleteTemplate(r.Context(), id)
	})
}

// assignmentPeople sets the ids of the people of watch assignments (the
// subject when it is a user, who assigned it) the caller may open (one
// query).
func (s *Server) assignmentPeople(ctx context.Context, list []watch.Assignment) error {
	var ids []int64
	for _, a := range list {
		if a.SubjectType == "user" {
			ids = append(ids, a.SubjectID)
		}
		if a.CreatedByUser != nil {
			ids = append(ids, *a.CreatedByUser)
		}
	}
	refs, err := s.app.Content.PeopleRefs(ctx, ids)
	if err != nil {
		return err
	}
	for i := range list {
		if list[i].SubjectType == "user" {
			list[i].SubjectPerson = refs[list[i].SubjectID].ID
		}
		if u := list[i].CreatedByUser; u != nil {
			list[i].CreatedByID = refs[*u].ID
		}
	}
	return nil
}

func (s *Server) routesWatchAssignments() {
	// action: core.watches.assign.list
	s.handle("GET /api/v1/admin/watch-assignments", func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := s.app.Watch.Assignments(r.Context())
		if err != nil {
			return nil, err
		}
		return list, s.assignmentPeople(r.Context(), list)
	})
	// action: core.watches.assign.add
	s.handle("POST /api/v1/admin/watch-assignments", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in watch.AssignmentInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		// the permission first, then whom the watch is for (only people,
		// groups and roles the caller may list)
		if err := perm.Require(r.Context(), "core.watches.assign"); err != nil {
			return nil, err
		}
		var sid *int64
		if in.SubjectID != 0 {
			v := in.SubjectID
			sid = &v
		}
		if err := s.subjectByName(r.Context(), in.SubjectType, &sid, in.SubjectName); err != nil {
			return nil, err
		}
		if err := s.subjectVisibleAt(r.Context(), in.SubjectType, sid, in.TargetType, in.TargetID); err != nil {
			return nil, err
		}
		if sid != nil {
			in.SubjectID = *sid
		}
		a, err := s.app.Watch.SaveAssignment(r.Context(), 0, in)
		return h.Created{V: a}, err
	})
	// action: core.watches.assign.update
	s.handle("PUT /api/v1/admin/watch-assignments/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in watch.AssignmentInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		// the permission first, then whom the watch is for (only people,
		// groups and roles the caller may list)
		if err := perm.Require(r.Context(), "core.watches.assign"); err != nil {
			return nil, err
		}
		var sid *int64
		if in.SubjectID != 0 {
			v := in.SubjectID
			sid = &v
		}
		if err := s.subjectByName(r.Context(), in.SubjectType, &sid, in.SubjectName); err != nil {
			return nil, err
		}
		if err := s.subjectVisibleAt(r.Context(), in.SubjectType, sid, in.TargetType, in.TargetID); err != nil {
			return nil, err
		}
		if sid != nil {
			in.SubjectID = *sid
		}
		return s.app.Watch.SaveAssignment(r.Context(), id, in)
	})
	// action: core.watches.assign.remove
	s.handle("DELETE /api/v1/admin/watch-assignments/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Watch.DeleteAssignment(r.Context(), id)
	})
	// action: core.me.watch_assignments.list
	s.handle("GET /api/v1/me/watch-assignments", func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := s.app.Watch.MyAssignments(r.Context())
		if err != nil {
			return nil, err
		}
		return list, s.assignmentPeople(r.Context(), list)
	})
	// action: core.me.watch_assignments.set
	s.handle("PUT /api/v1/me/watch-assignments/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Subscribed bool `json:"subscribed"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Watch.SetSubscribed(r.Context(), id, in.Subscribed)
	})
}
