package server

import (
	"net/http"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// routesLinkPreviews: the preview of an address in a block "link-preview"
// that shows it only to those allowed (plan-sdk-linkvorschau-technik.md):
// the browser of a signed-in reader asks for it, and the wiki asks the
// plugin with the reader's own connection (app.LinkPreviewForReader).
func (s *Server) routesLinkPreviews() {
	// action: core.link_previews.get (the preview of an address on a page, with one's own connection)
	s.handle("GET /api/v1/link-previews", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		q := r.URL.Query()
		id, err := strconv.ParseInt(q.Get("element"), 10, 64)
		if err != nil || id < 1 {
			return nil, apperr.BadRequest("element: the number of a page")
		}
		url := q.Get("url")
		if url == "" || len(url) > 2048 {
			return nil, apperr.BadRequest("url: an address of at most 2048 characters")
		}
		v, err := s.app.LinkPreviewForReader(r.Context(), id, url)
		if err != nil {
			return nil, err
		}
		return map[string]any{"preview": v}, nil
	})
}
