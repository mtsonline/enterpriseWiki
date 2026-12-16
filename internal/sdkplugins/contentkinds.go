package sdkplugins

import (
	"fmt"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Content kinds of SDK plugins (manifest: content_kinds): content people
// write that the plugin keeps itself. The plugin has it checked by the
// content policies of the wiki before it stores it (Content.CheckPolicies);
// policies name it as "<plugin-id>.<name>" in their types. The host cannot
// see into the plugin's database, so the declared kinds are shown with
// the plugin (installation and administration).

// contentKindsMax is the most content kinds a plugin declares.
const contentKindsMax = 20

// ContentKind is a declared content kind of a usable plugin.
type ContentKind struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// ID is the kind as policies name it ("<plugin>.<name>").
func (k ContentKind) ID() string { return k.Plugin + "." + k.Def.GetName() }

// checkContentKinds: names once each with an English label; nothing else
// of NamedDef is offered.
func checkContentKinds(mf *pluginv1.Manifest) error {
	defs := mf.GetContentKinds()
	if len(defs) > contentKindsMax {
		return fmt.Errorf("content_kinds: at most %d", contentKindsMax)
	}
	seen := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !propertyTypeRe.MatchString(name):
			return fmt.Errorf("content kind %q: a name of lower-case letters, digits and _ (at most 40)", name)
		case seen[name]:
			return fmt.Errorf("content kind %s is listed twice", name)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("content kind %s: a label in English is required", name)
		case d.GetConfig().GetJson() != "" || d.GetOutput().GetJson() != "" || len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetPreview():
			return fmt.Errorf("content kind %s: only name, label and description are offered", name)
		}
		seen[name] = true
	}
	return nil
}

// ContentKinds lists the content kinds of the usable plugins.
func (m *Manager) ContentKinds() []ContentKind {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ContentKind
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetContentKinds() {
			out = append(out, ContentKind{Plugin: e.info.ID, Def: d})
		}
	}
	return out
}
