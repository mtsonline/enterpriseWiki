package server

import (
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/content"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesInventory registers the inventory of Administration → Content:
// every type in use (element types, kinds of instances, blocks) and the
// uses of one type with name and place. Everybody sees only what they may
// see in the wiki; the rest is only counted.
func (s *Server) routesInventory() {
	// GET /api/v1/admin/content → the types in use with their counts
	// action: core.content.types
	s.handle("GET /api/v1/admin/content", func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := s.app.Content.InventoryTypes(r.Context())
		if list == nil {
			list = []content.InventoryType{}
		}
		return list, err
	})
	// GET /api/v1/admin/content/{type}?template=&q=&sort=name|place|template|position&limit=&offset=&lang=
	// → the uses of one type (elements, instances, placements)
	// action: core.content.uses
	s.handle("GET /api/v1/admin/content/{type}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		return s.app.Content.InventoryUses(r.Context(), r.PathValue("type"), content.InventoryOptions{Template: q.Get("template"), Q: q.Get("q"),
			Sort: q.Get("sort"), Lang: q.Get("lang"), Limit: h.QueryInt(r, "limit", 50), Offset: h.QueryInt(r, "offset", 0)})
	})
}
