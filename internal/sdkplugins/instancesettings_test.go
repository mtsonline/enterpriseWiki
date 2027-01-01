package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestInstanceSettings: a setting that chooses an instance names an
// element type of the plugin and a permission of the plugin for instances
// of exactly that type, on a number; anything else refuses the plugin.
func TestInstanceSettings(t *testing.T) {
	mf := &pluginv1.Manifest{Id: "acme.x",
		ElementTypes: []*pluginv1.ElementTypeDef{{Type: "acme.x.list"}, {Type: "acme.x.other"}},
		Permissions:  []*pluginv1.PermissionDef{{Key: "acme.x.manage", Instance: "acme.x.list"}, {Key: "acme.x.use"}}}
	schema := func(prop string) string {
		return `{"type": "object", "properties": {"title": {"type": "string"}, "list": ` + prop + `}}`
	}
	good := schema(`{"type": "integer", "x-ewiki-instance": {"type": "acme.x.list", "permission": "acme.x.manage"}}`)
	if err := checkInstanceSettings(mf, "macro m", good); err != nil {
		t.Fatal(err)
	}
	if got := InstanceSettingsOf(good); len(got) != 1 || got[0] != (InstanceSetting{Name: "list", Type: "acme.x.list", Permission: "acme.x.manage"}) {
		t.Fatalf("the settings: %+v", got)
	}
	for name, c := range map[string]struct{ prop, want string }{
		"foreign type":    {`{"type": "integer", "x-ewiki-instance": {"type": "core.html", "permission": "acme.x.manage"}}`, "not an element type"},
		"global key":      {`{"type": "integer", "x-ewiki-instance": {"type": "acme.x.list", "permission": "acme.x.use"}}`, "permission of the plugin"},
		"key of another":  {`{"type": "integer", "x-ewiki-instance": {"type": "acme.x.other", "permission": "acme.x.manage"}}`, "permission of the plugin"},
		"core permission": {`{"type": "integer", "x-ewiki-instance": {"type": "acme.x.list", "permission": "core.admin"}}`, "permission of the plugin"},
		"not a number":    {`{"type": "boolean", "x-ewiki-instance": {"type": "acme.x.list", "permission": "acme.x.manage"}}`, "number of its page"},
	} {
		if err := checkInstanceSettings(mf, "macro m", schema(c.prop)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	// a plugin that is configured but off: its blocks cannot be checked
	m := &Manager{entries: []*entry{{info: Info{ID: "acme.x", Error: "did not start"}}, {info: Info{ID: "acme.y"}, manifest: mf}}}
	if !m.OffBlock("acme.x.signup") || m.OffBlock("acme.y.signup") || m.OffBlock("acme.xy.signup") || m.OffBlock("tabs") {
		t.Fatal("OffBlock")
	}
}
