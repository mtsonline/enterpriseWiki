package sdkplugins

import (
	"net/url"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestScope: the category or element of a category permission comes from
// exactly one path or query value, a positive id; anything else is refused
// before the permission is checked.
func TestScope(t *testing.T) {
	match := func(param string, path map[string]string) *Match {
		return &Match{PathParams: path, Action: &pluginv1.Action{Permission: &pluginv1.Permission{
			Key: "x.y.z", Scope: pluginv1.Permission_SCOPE_CATEGORY, CategoryParam: param}}}
	}
	for _, c := range []struct {
		m     *Match
		query string
		kind  string
		id    int64
	}{
		{match("cat", map[string]string{"cat": "12"}), "cat=99", "category", 12}, // the path wins
		{match("cat", nil), "cat=7", "category", 7},
		{match("element:el", map[string]string{"el": "5"}), "", "element", 5},
		{&Match{Action: &pluginv1.Action{Permission: &pluginv1.Permission{Key: "x.y.z"}}}, "cat=1", "", 0},
	} {
		q, _ := url.ParseQuery(c.query)
		kind, id, err := c.m.Scope(q)
		if err != nil || kind != c.kind || id != c.id {
			t.Errorf("%q: %s %d %v", c.query, kind, id, err)
		}
	}
	for _, c := range []struct {
		m     *Match
		query string
	}{
		{match("cat", nil), ""},
		{match("cat", nil), "cat=1&cat=2"},
		{match("cat", nil), "cat=0"},
		{match("cat", nil), "cat=-3"},
		{match("cat", nil), "cat=1x"},
		{match("cat", map[string]string{"cat": "99999999999999999999"}), ""},
	} {
		q, _ := url.ParseQuery(c.query)
		if kind, id, err := c.m.Scope(q); err == nil {
			t.Errorf("%q: accepted as %s %d", c.query, kind, id)
		}
	}
}
