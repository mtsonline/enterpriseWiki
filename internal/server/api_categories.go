package server

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/useragent"
)

// routesCategories registers the routes of categories: tree, settings, permissions, translations, export and import.
func (s *Server) routesCategories() {
	// action: core.categories.list
	s.handle("GET /api/v1/categories", func(w http.ResponseWriter, r *http.Request) (any, error) {
		parent, _ := strconv.ParseInt(r.URL.Query().Get("parent"), 10, 64)
		cs, err := s.app.Content.ChildrenOpt(r.Context(), parent, r.URL.Query().Get("hidden") == "1")
		for i := range cs {
			cs[i].WithDescriptionsHTML()
		}
		return cs, err
	})
	// action: core.categories.tree
	s.handle("GET /api/v1/categories/tree", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.app.Content.Tree(r.Context(), h.QueryInt(r, "limit", 5000))
	})
	// action: core.categories.picker (the categories of a picker: all, or in a large wiki the upper levels, the way to one and the matches of a search; one level or the way to one category for the tree)
	s.handle("GET /api/v1/categories/picker", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		around, _ := strconv.ParseInt(q.Get("around"), 10, 64)
		if len(q.Get("q")) > 200 {
			return nil, apperr.BadRequest("the search is too long")
		}
		// the expert setting decides; a request may ask for less
		most := int(limits.Value(s.app.Config.Get(), limits.CategoryPickerAll))
		opts := content.PickerOptions{Limit: min(h.QueryInt(r, "limit", most), most), Around: around, Q: q.Get("q")}
		opts.After, _ = strconv.ParseInt(q.Get("after"), 10, 64)
		opts.Path, _ = strconv.ParseInt(q.Get("path"), 10, 64)
		if q.Has("parent") {
			parent, err := strconv.ParseInt(q.Get("parent"), 10, 64)
			if err != nil || parent < 0 {
				return nil, apperr.BadRequest("invalid parent")
			}
			opts.Parent = &parent
		}
		return s.app.Content.CategoryPicker(r.Context(), opts)
	})
	// action: core.categories.create
	s.handle("POST /api/v1/categories", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in content.CategoryInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		// the first rules may name people, groups and roles (subject_name):
		// one look-up each, at most MaxInitialRules
		if len(in.Rules) > content.MaxInitialRules {
			return nil, apperr.BadRequest("at most %d rules for a new category", content.MaxInitialRules)
		}
		for i := range in.Rules {
			if err := s.subjectByName(r.Context(), in.Rules[i].SubjectType, &in.Rules[i].SubjectID, in.Rules[i].SubjectName); err != nil {
				return nil, err
			}
		}
		c, err := s.app.Content.CreateCategory(r.Context(), in)
		return h.Created{V: c}, err
	})
	// action: core.categories.get
	s.handle("GET /api/v1/categories/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		c, err := s.app.Content.GetCategory(r.Context(), id)
		if err != nil {
			return nil, err
		}
		c.WithDescriptionsHTML()
		bc, err := s.app.Content.Breadcrumbs(r.Context(), c)
		if err != nil {
			return nil, err
		}
		els := []content.Element{}
		if slices.Contains(c.Permissions, "view") { // category administrators: structure only
			if els, err = s.app.Content.ListElements(r.Context(), id); err != nil {
				return nil, err
			}
		}
		space, err := s.app.Content.SpaceOf(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"category": c, "breadcrumbs": bc, "elements": els, "space": space}, nil
	})
	// GET /api/v1/categories/{id}/overview?lang=&page=&view= → one page of
	// the overview of the category with its display (only visible pages)
	// action: core.categories.overview
	s.handle("GET /api/v1/categories/{id}/overview", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		q := r.URL.Query()
		lang := q.Get("lang")
		if lang == "" {
			lang = s.app.Config.Get().I18n.DefaultLanguage
		}
		return s.app.Content.CategoryOverview(r.Context(), id, clip(lang, 20), h.QueryInt(r, "page", 1), clip(q.Get("view"), 20))
	})
	// categories offered as templates, and a new category from one
	// action: core.categories.templates
	s.handle("GET /api/v1/categories/templates", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.app.Content.CategoryTemplates(r.Context())
	})
	// action: core.categories.from_template
	s.handle("POST /api/v1/categories/from-template", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in content.NewFromTemplate
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		c, err := s.app.Content.CreateCategoryFrom(r.Context(), in)
		if err != nil {
			return nil, err
		}
		return h.Created{V: c}, nil
	})
	// templates of extensions (SDK plugins): new categories and elements
	// below a category, made from the answers to their questions
	// action: core.templates.extensions.list
	s.handle("GET /api/v1/categories/{id}/extension-templates", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		list, err := s.app.ExtensionTemplates(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"templates": list}, nil
	})
	// action: core.templates.extensions.questions
	s.handle("GET /api/v1/categories/{id}/extension-templates/{template}/questions", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		params, err := s.app.TemplateQuestions(r.Context(), id, r.PathValue("template"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"params": params}, nil
	})
	// action: core.templates.extensions.use
	s.handle("POST /api/v1/categories/{id}/extension-templates/{template}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Answers map[string]string `json:"answers"`
			content.PolicyDecision
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		res, err := s.app.UseTemplate(r.Context(), id, r.PathValue("template"), in.Answers, in.PolicyDecision)
		if err != nil {
			return nil, err
		}
		return h.Created{V: res}, nil
	})
	// page views (counted per element and day only) and the evaluation of a category
	// action: core.elements.view
	s.handle("POST /api/v1/elements/{id}/view", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		// programs and browsers that ask not to be tracked are not counted
		count := !useragent.IsBot(r.UserAgent()) && !useragent.NoTracking(r.Header.Get("Sec-GPC"), r.Header.Get("DNT"))
		return h.NoContent{}, s.app.Content.CountView(r.Context(), id, count)
	})
	// action: core.categories.insights
	s.handle("GET /api/v1/categories/{id}/insights", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.Insights(r.Context(), id, h.QueryInt(r, "days", 30), r.URL.Query().Get("lang"))
	})
	// action: core.spaces.personal
	s.handle("POST /api/v1/spaces/personal", func(w http.ResponseWriter, r *http.Request) (any, error) {
		sp, created, err := s.app.Content.CreatePersonalSpace(r.Context())
		if created {
			return h.Created{V: sp}, err
		}
		return sp, err
	})
	// action: core.categories.archive
	s.handle("POST /api/v1/categories/{id}/archive", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Archived bool `json:"archived"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.SetArchived(r.Context(), id, in.Archived)
	})
	// export a category tree as JSON Lines; import one below ?parent= (0 = the top level)
	// action: core.categories.export
	h.RecordRoute("GET /api/v1/categories/{id}/export")
	s.app.Mux.HandleFunc("GET /api/v1/categories/{id}/export", func(w http.ResponseWriter, r *http.Request) {
		id, err := h.PathID(r, "id")
		if err != nil {
			h.WriteError(w, r, err)
			return
		}
		ew := &lazyWriter{w: w, name: fmt.Sprintf("space-%d-%s.jsonl", id, time.Now().Format("20060102"))}
		if err := s.app.Content.ExportTree(r.Context(), id, ew); err != nil && !ew.started {
			h.WriteError(w, r, err)
		}
	})
	// action: core.categories.import
	s.handle("POST /api/v1/categories/import", func(w http.ResponseWriter, r *http.Request) (any, error) {
		parent, _ := strconv.ParseInt(r.URL.Query().Get("parent"), 10, 64)
		res, err := s.app.Content.ImportTree(r.Context(), parent, r.Body)
		if err != nil {
			return nil, err
		}
		return h.Created{V: res}, nil
	})
	// action: core.categories.settings.get
	s.handle("GET /api/v1/categories/{id}/settings", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.GetCategorySettings(r.Context(), id)
	})
	// action: core.categories.settings.set
	s.handle("PUT /api/v1/categories/{id}/settings", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.Space
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.SetCategorySettings(r.Context(), id, in)
	})
	// PUT /api/v1/categories/{id}/template {"offered": bool} – offered as a
	// template for new categories
	// action: core.categories.template.set
	s.handle("PUT /api/v1/categories/{id}/template", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Offered bool `json:"offered"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.SetCategoryTemplate(r.Context(), id, in.Offered)
	})
	// GET /api/v1/categories/{id}/start-page → the default elements in the
	// content of the start page (those the caller may view, in order) and
	// whether the caller may change them
	// action: core.categories.startpage.get
	s.handle("GET /api/v1/categories/{id}/start-page", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.StartPage(r.Context(), id)
	})
	// PUT /api/v1/categories/{id}/start-page/{element} {"shown": bool} – the
	// box "Show on the category start page": places the element in the
	// content of the category (only for the category itself) or removes
	// exactly that placement (Manage on the category)
	// action: core.categories.startpage.set
	s.handle("PUT /api/v1/categories/{id}/start-page/{element}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		el, err := h.PathID(r, "element")
		if err != nil {
			return nil, err
		}
		var in struct {
			Shown *bool `json:"shown"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.SetStartPage(r.Context(), id, el, in.Shown)
	})
	// action: core.categories.update
	s.handle("PUT /api/v1/categories/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.CategoryInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.UpdateCategory(r.Context(), id, in)
	})
	// PUT {"title": "…", "description": "…"} translates the category into lang; {"confirm": true} marks an outdated translation as current
	// action: core.categories.translate
	s.handle("PUT /api/v1/categories/{id}/translations/{lang}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.CatTranslationInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.TranslateCategory(r.Context(), id, r.PathValue("lang"), in)
	})
	// action: core.categories.delete
	s.handle("DELETE /api/v1/categories/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Content.DeleteCategory(r.Context(), id)
	})
	// action: core.categories.move
	s.handle("POST /api/v1/categories/{id}/move", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			ParentID int64 `json:"parent_id"`
			Position *int  `json:"position"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.MoveCategory(r.Context(), id, in.ParentID, in.Position)
	})
	// action: core.categories.duplicate
	s.handle("POST /api/v1/categories/{id}/duplicate", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			ParentID int64 `json:"parent_id"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		c, err := s.app.Content.DuplicateCategory(r.Context(), id, in.ParentID)
		return h.Created{V: c}, err
	})
	// action: core.categories.reorder
	s.handle("POST /api/v1/categories/{id}/reorder", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Order []int64 `json:"order"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Content.Reorder(r.Context(), id, in.Order)
	})
	// action: core.categories.acl.list
	s.handle("GET /api/v1/categories/{id}/acl", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.GetACL(r.Context(), id)
	})
	// action: core.categories.acl.add
	s.handle("POST /api/v1/categories/{id}/acl", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.RuleInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.subjectByName(r.Context(), in.SubjectType, &in.SubjectID, in.SubjectName); err != nil {
			return nil, err
		}
		rule, err := s.app.Content.AddRule(r.Context(), id, in)
		return h.Created{V: rule}, err
	})
	// action: core.categories.retention.get
	s.handle("GET /api/v1/categories/{id}/retention", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.CategoryRetention(r.Context(), id)
	})
	// action: core.categories.retention.set
	s.handle("PUT /api/v1/categories/{id}/retention", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.CategoryRetentionInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.SetCategoryRetention(r.Context(), id, in)
	})
	// action: core.categories.acl.replace
	s.handle("PUT /api/v1/categories/{id}/acl", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Rules []content.RuleItem `json:"rules"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if len(in.Rules) > content.MaxCategoryRules {
			return nil, apperr.BadRequest("at most %d rules", content.MaxCategoryRules)
		}
		for i := range in.Rules {
			x := &in.Rules[i]
			if x.ID == nil && x.From == nil {
				if err := s.subjectByName(r.Context(), x.SubjectType, &x.SubjectID, x.SubjectName); err != nil {
					return nil, err
				}
			}
		}
		return s.app.Content.ReplaceRules(r.Context(), id, in.Rules)
	})
	// action: core.categories.acl.adopt
	s.handle("POST /api/v1/categories/{id}/acl/adopt", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.AdoptRules(r.Context(), id)
	})
	// action: core.categories.acl.remove
	s.handle("DELETE /api/v1/acl/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, s.app.Content.DeleteRule(r.Context(), id)
	})
	// action: core.categories.history
	s.handle("GET /api/v1/categories/{id}/history", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.app.Content.CategoryHistory(r.Context(), id, h.QueryInt(r, "limit", 200))
	})
	// action: core.categories.rollback
	s.handle("POST /api/v1/categories/{id}/rollback", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in content.RollbackInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.RollbackCategory(r.Context(), id, in)
	})
}

// lazyWriter sets the download headers on the first write, so that errors
// before any output can still be answered as JSON.
type lazyWriter struct {
	w       http.ResponseWriter
	name    string
	started bool
}

func (l *lazyWriter) Write(p []byte) (int, error) {
	if !l.started {
		l.started = true
		l.w.Header().Set("Content-Type", "application/x-ndjson")
		l.w.Header().Set("Content-Disposition", `attachment; filename="`+l.name+`"`)
	}
	return l.w.Write(p)
}
