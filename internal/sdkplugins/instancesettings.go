package sdkplugins

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Settings that choose an instance: in the schema of the settings of a
// block (macros[].params) or of a public form (public_forms[].settings), a
// property with "x-ewiki-instance": {"type": <element type>, "permission":
// <permission>} holds the number of a page of that element type of the
// plugin. The dialog offers only the pages on which the person has the
// permission (GET /api/v1/instances), and saving a page checks it again
// for every new use (internal/content/guardedmacros.go), so nobody puts a
// block on a page that acts for an instance they may not manage.

// InstanceSetting is a setting that chooses an instance.
type InstanceSetting struct {
	Name       string
	Type       string // element type of the instance
	Permission string // instance permission the person who places the block needs on it
}

// instanceProp is what the host reads of a property of a settings schema.
type instanceProp struct {
	Type     string `json:"type"`
	Instance *struct {
		Type       string `json:"type"`
		Permission string `json:"permission"`
	} `json:"x-ewiki-instance"`
}

// InstanceSettingsOf reads the settings that choose an instance from a
// schema the manifest check accepted (checkInstanceSettings).
func InstanceSettingsOf(schema string) []InstanceSetting {
	var doc struct {
		Properties map[string]instanceProp `json:"properties"`
	}
	if strings.TrimSpace(schema) == "" || json.Unmarshal([]byte(schema), &doc) != nil {
		return nil
	}
	var out []InstanceSetting
	for name, p := range doc.Properties {
		if p.Instance != nil {
			out = append(out, InstanceSetting{Name: name, Type: p.Instance.Type, Permission: p.Instance.Permission})
		}
	}
	slices.SortFunc(out, func(a, b InstanceSetting) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// checkInstanceSettings: each setting that chooses an instance names an
// element type of the plugin and an instance permission of the plugin for
// exactly that type, and holds a number (integer, or a string of digits).
func checkInstanceSettings(mf *pluginv1.Manifest, what, schema string) error {
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if strings.TrimSpace(schema) == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(schema), &doc); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	for name, raw := range doc.Properties {
		var p instanceProp
		if err := json.Unmarshal(raw, &p); err != nil || p.Instance == nil {
			continue
		}
		types := slices.ContainsFunc(mf.GetElementTypes(), func(t *pluginv1.ElementTypeDef) bool { return t.GetType() == p.Instance.Type })
		perm := slices.ContainsFunc(mf.GetPermissions(), func(d *pluginv1.PermissionDef) bool {
			return d.GetKey() == p.Instance.Permission && d.GetInstance() == p.Instance.Type
		})
		switch {
		case !types:
			return fmt.Errorf("%s: setting %s: x-ewiki-instance names %q, which is not an element type of the plugin", what, name, p.Instance.Type)
		case !perm:
			return fmt.Errorf("%s: setting %s: x-ewiki-instance needs a permission of the plugin for instances of %s, not %q", what, name, p.Instance.Type, p.Instance.Permission)
		case p.Type != "integer" && p.Type != "string":
			return fmt.Errorf("%s: setting %s: an instance is the number of its page (integer or string)", what, name)
		}
	}
	return nil
}

// OffBlock reports whether a block name belongs to an SDK plugin that is
// configured but cannot be used now: the wiki cannot check the settings of
// its blocks then, so a page gets no new use of them until it runs.
func (m *Manager) OffBlock(name string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if (e.info.Error != "" || e.manifest == nil) && strings.HasPrefix(name, e.info.ID+".") {
			return true
		}
	}
	return false
}
