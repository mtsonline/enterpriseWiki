package server_test

import (
	"net/url"
	"testing"
)

// TestSearchCategoryTitles: the search finds categories by any part of a
// title in any language, also when the term holds characters that the text
// form of JSON writes with a backslash (the quick look at titles::text is
// skipped then).
func TestSearchCategoryTitles(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": `The "Quiet" Room`, "de": `Raum \ Stille`}}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Planning", "de": "Planung"}}, nil, 201)
	found := func(q, want string) {
		t.Helper()
		var res struct {
			Categories []struct {
				Titles map[string]string `json:"titles"`
			} `json:"categories"`
		}
		admin.must("GET", "/api/v1/search?q="+url.QueryEscape(q), nil, &res, 200)
		for _, c := range res.Categories {
			if c.Titles["en"] == want {
				return
			}
		}
		t.Errorf("searching %q: %q not among %+v", q, want, res.Categories)
	}
	found("plann", "Planning")
	found("planung", "Planning")
	found(`"quiet"`, `The "Quiet" Room`)
	found(`raum \ st`, `The "Quiet" Room`)
}
