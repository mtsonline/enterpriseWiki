package server

import (
	"net/http"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/content"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// routesLookup registers finding elements: the list with filters, resolving
// a readable path to its category or element, and the page for addresses
// that do not exist.
func (s *Server) routesLookup() {
	// GET /api/v1/elements?q=&type=&category=&recursive=1&sort=title|updated|created|type&limit=&offset=&lang=
	// lists the elements the caller may view (all for administrators).
	// action: core.elements.list
	s.handle("GET /api/v1/elements", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		cat, _ := strconv.ParseInt(q.Get("category"), 10, 64)
		list, total, more, err := s.app.Content.FindElements(r.Context(), content.FindOptions{Q: q.Get("q"), Type: q.Get("type"), Category: cat,
			Recursive: q.Get("recursive") != "0", Sort: q.Get("sort"), Lang: q.Get("lang"), Limit: h.QueryInt(r, "limit", 50), Offset: h.QueryInt(r, "offset", 0)})
		if err != nil {
			return nil, err
		}
		if list == nil {
			list = []content.FoundElement{}
		}
		// more: there are more than total (counted only up to
		// core.request.count_ahead beyond the offset)
		return map[string]any{"items": list, "total": total, "more": more}, nil
	})
	// GET /api/v1/instances?type=&permission=&q=&lang=&limit= lists the pages
	// of an element type on which the caller has an instance permission
	// (the choice of an instance in the settings of a block).
	// action: core.instances.list
	s.handle("GET /api/v1/instances", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if identity.From(r.Context()) == nil {
			return nil, apperr.ErrUnauthorized // a choice for whoever edits a page
		}
		q := r.URL.Query()
		list, err := s.app.Content.FindInstances(r.Context(), q.Get("type"), q.Get("permission"), q.Get("q"), q.Get("lang"), h.QueryInt(r, "limit", 50))
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": list}, nil
	})
	// GET /api/v1/resolve?path=kalender → {"type": "element"|"category", "id": 12}
	// action: core.resolve
	s.handle("GET /api/v1/resolve", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.app.Content.Resolve(r.Context(), r.URL.Query().Get("path"))
	})
	// GET /api/v1/not-found?path=wiki/a/b | ?type=element&id=12&lang=de – deleted page and suggestions for a missing address
	// action: core.not_found
	s.handle("GET /api/v1/not-found", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		id, _ := strconv.ParseInt(q.Get("id"), 10, 64)
		lang := q.Get("lang")
		if !config.ValidLanguage(lang) {
			lang = s.app.Config.Get().I18n.DefaultLanguage
		}
		return s.app.Content.NotFound(r.Context(), q.Get("path"), q.Get("type"), id, lang)
	})
}
