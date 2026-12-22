package app_test

import (
	"net/url"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/app"
)

// TestMatchOldAddress: literal parts must be equal, placeholders take a
// whole segment or value, further parameters do not matter, a parameter
// given twice matches nothing.
func TestMatchOldAddress(t *testing.T) {
	q := func(s string) url.Values { v, _ := url.ParseQuery(s); return v }
	for _, c := range []struct {
		pattern, path, query string
		want                 map[string]string
	}{
		{"/pages/viewpage.action?pageId={id}", "/pages/viewpage.action", "pageId=12&x=1", map[string]string{"id": "12"}},
		{"/pages/viewpage.action?pageId={id}", "/pages/viewpage.action", "pageId=12&pageId=13", nil},
		{"/pages/viewpage.action?pageId={id}", "/pages/viewpage.action", "", nil},
		{"/pages/viewpage.action?pageId={id}", "/pages/other.action", "pageId=12", nil},
		{"/display/{space}/{title}", "/display/TEAM/A+B", "", map[string]string{"space": "TEAM", "title": "A+B"}},
		{"/display/{space}/{title}", "/display/TEAM", "", nil},
		{"/display/{space}/{title}", "/display/TEAM/A/B", "", nil},
		{"/display/{space}/{title}", "/display//A", "", nil},
		{"/x.action?key={space}&mode=show&id={id}", "/x.action", "id=3&key=K&mode=show", map[string]string{"space": "K", "id": "3"}},
		{"/x.action?key={space}&mode=show&id={id}", "/x.action", "id=3&key=K&mode=edit", nil},
	} {
		got, ok := app.MatchOldAddress(c.pattern, c.path, q(c.query))
		if ok != (c.want != nil) || len(got) != len(c.want) {
			t.Errorf("%s %s?%s: %v %v, want %v", c.pattern, c.path, c.query, got, ok, c.want)
			continue
		}
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("%s %s?%s: %s=%q, want %q", c.pattern, c.path, c.query, k, got[k], v)
			}
		}
	}
}
