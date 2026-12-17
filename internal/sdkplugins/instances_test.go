package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestInstancePermissions: permissions of instances belong to an element
// type of the plugin, are category permissions, include one ending in
// .manage, and an action checks them on one instance (element:<name>).
func TestInstancePermissions(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "x"}}
	mf := func(id string, change func(*pluginv1.Manifest)) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Id: id,
			ElementTypes: []*pluginv1.ElementTypeDef{{Type: id + ".board", Label: label, Extends: "core.html"}},
			Permissions: []*pluginv1.PermissionDef{
				{Key: id + ".board.manage", Scope: pluginv1.Permission_SCOPE_CATEGORY, Instance: id + ".board", Label: label},
				{Key: id + ".board.post", Scope: pluginv1.Permission_SCOPE_CATEGORY, Instance: id + ".board", Label: label},
			},
			Actions: []*pluginv1.Action{{Id: id + ".post", Method: "POST", Path: "boards/{board}/posts",
				Permission: &pluginv1.Permission{Key: id + ".board.post", Scope: pluginv1.Permission_SCOPE_CATEGORY, CategoryParam: "element:board"}}},
		}
		if change != nil {
			change(m)
		}
		return m
	}
	if err := registerPermissions(mf("acme.ok", nil)); err != nil {
		t.Fatalf("permissions of instances: %v", err)
	}
	if err := checkActionKeys(mf("acme.ok", nil)); err != nil {
		t.Fatalf("an action on an instance: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*pluginv1.Manifest)
		want   string
	}{
		"foreign type": {func(m *pluginv1.Manifest) { m.Permissions[1].Instance = "core.html" }, "not an element type of this plugin"},
		"global":       {func(m *pluginv1.Manifest) { m.Permissions[1].Scope = pluginv1.Permission_SCOPE_GLOBAL }, "SCOPE_CATEGORY"},
		"no manage": {func(m *pluginv1.Manifest) {
			m.Permissions = m.Permissions[1:]
		}, "ends in .manage"},
	} {
		id := "acme." + strings.ReplaceAll(name, " ", "")
		if err := registerPermissions(mf(id, func(m *pluginv1.Manifest) {
			for _, p := range m.Permissions {
				p.Key = strings.Replace(p.Key, "acme.ok", id, 1)
			}
			c.change(m)
		})); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	// checked on a category instead of one instance
	onCategory := mf("acme.ok", func(m *pluginv1.Manifest) { m.Actions[0].Permission.CategoryParam = "board" })
	if err := checkActionKeys(onCategory); err == nil || !strings.Contains(err.Error(), "element:<name>") {
		t.Errorf("an instance permission checked on a category: %v", err)
	}
}
