package site_seo

import (
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// routes registers the API of the plugin.
func (s *site) routes() {
	// GET /status: what search engines get now (robots.txt as it is, the
	// number of addresses in the sitemap), for the administration page.
	// action: site.seo.status
	s.host.Handle("GET", "/status", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := perm.Require(r.Context(), id+".manage"); err != nil {
			return nil, err
		}
		ctx := r.Context()
		set := s.settings()
		open, err := s.guestsSeeSomething(ctx)
		if err != nil {
			return nil, err
		}
		robots, err := s.robots(ctx, set, 0)
		if err != nil {
			return nil, err
		}
		entries := 0
		if open && !set.noSitemap && s.base() != "" {
			if entries, _, err = s.guestCount(ctx, int(s.host.Limit(id+".sitemap_max"))); err != nil {
				return nil, err
			}
		}
		return map[string]any{
			"guests":          open,
			"base_url":        s.base(),
			"robots":          string(robots),
			"sitemap":         !set.noSitemap && s.base() != "",
			"sitemap_entries": entries,
			"ignored":         nonNil(set.ignored),
			"api_closed":      set.apiClosed,
			"api_closed_core": set.apiByCore,
		}, nil
	})
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
