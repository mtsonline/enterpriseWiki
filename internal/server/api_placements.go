package server

import (
	"net/http"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesPlacements: where the building blocks of the interface appear.
func (s *Server) routesPlacements() {
	// GET /api/v1/placements?template=&category=&element=&category_page=1 –
	// the levels that apply to a page (template, site, category and its
	// ancestors, the element, own if allowed); category_page=1: the page of
	// the category (its default element at /c/ID)
	// action: core.placements.resolve
	s.handle("GET /api/v1/placements", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		var cat int64
		if v := q.Get("category"); v != "" {
			var err error
			if cat, err = strconv.ParseInt(v, 10, 64); err != nil || cat < 0 {
				return nil, apperr.BadRequest("category must be a category id")
			}
		}
		var el int64
		if v := q.Get("element"); v != "" {
			var err error
			if el, err = strconv.ParseInt(v, 10, 64); err != nil || el < 0 {
				return nil, apperr.BadRequest("element must be an element id")
			}
		}
		var asCategory bool
		switch q.Get("category_page") {
		case "":
		case "1":
			asCategory = true
		default:
			return nil, apperr.BadRequest("category_page must be 1 or empty")
		}
		return s.app.Content.ResolvedPlacements(r.Context(), q.Get("template"), cat, el, asCategory)
	})
	// GET /api/v1/block-options – the options of placed blocks (the schema
	// the server checks with and the interface builds its form and CSS from)
	// action: core.placements.options
	s.handle("GET /api/v1/block-options", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return content.BlockOptionsSchema(), nil
	})
	// GET /api/v1/placements/{level}?target=&template= – the placements of
	// one level for one template (without template: the one that applies there)
	// action: core.placements.get
	s.handle("GET /api/v1/placements/{level}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		return s.app.Content.GetPlacements(r.Context(), r.PathValue("level"), q.Get("target"), q.Get("template"))
	})
	// POST /api/v1/placements/copy {from, to} – takes over the placements of
	// one template for another that has none yet (on a switch of the
	// template; positions the new one lacks are left out and counted);
	// needs the permission to arrange the website
	// action: core.placements.copy
	s.handle("POST /api/v1/placements/copy", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			From string `json:"from"`
			To   string `json:"to"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return s.app.Content.CopyPlacements(r.Context(), in.From, in.To)
	})
	// PUT /api/v1/placements/{level}?target=&template= – replaces them (the
	// placements of the level for other templates stay)
	// action: core.placements.set
	s.handle("PUT /api/v1/placements/{level}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Placements []content.Placement `json:"placements"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if in.Placements == nil {
			return nil, apperr.BadRequest("placements is required (an empty list removes all placements of the level)")
		}
		q := r.URL.Query()
		return s.app.Content.SetPlacements(r.Context(), r.PathValue("level"), q.Get("target"), q.Get("template"), in.Placements)
	})
}
