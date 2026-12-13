package sdkplugins

import (
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckEvents: each area of events needs its grant; only types the
// host delivers.
func TestCheckEvents(t *testing.T) {
	for _, c := range []struct {
		typ    string
		grants []string
		ok     bool
	}{
		{"core.element.*", []string{"content.read"}, true},
		{"core.category.updated", []string{"content.read"}, true},
		{"core.element.updated", []string{"users.read"}, false},
		{"core.person.*", []string{"users.read"}, true},
		{"core.person.created", []string{"users.read"}, true},
		{"core.person.*", []string{"content.read"}, false},
		{"core.person.deleted", nil, false},
		{"core.person.updated", []string{"users.read"}, false},
		{"core.group.*", []string{"users.read", "groups.read"}, false},
		{"core.*", []string{"content.read", "users.read"}, false},
	} {
		mf := &pluginv1.Manifest{Events: []*pluginv1.EventSubscription{{Type: c.typ}}}
		if err := checkEvents(mf, c.grants); (err == nil) != c.ok {
			t.Errorf("%s with %v: %v", c.typ, c.grants, err)
		}
	}
}
