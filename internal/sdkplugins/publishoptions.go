package sdkplugins

import (
	"encoding/json"
	"fmt"

	"github.com/santhosh-tekuri/jsonschema/v6"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Publish options of SDK plugins (manifest: publish_options; plan
// plan-sdk-veroeffentlichungsoptionen.md): choices in the publish dialog
// such as "as news". The form of an option is its config (the schema of
// an object); the wiki checks the value and gives it to the plugin with
// the event core.element.published, written in the transaction of the
// publication. The plugin serves nothing for it.

// publishOptionsMax is the most publish options a plugin declares.
const publishOptionsMax = 10

// PublishOption is a declared publish option of a usable plugin.
type PublishOption struct {
	Plugin string
	Def    *pluginv1.NamedDef
	// Schema checks its value (nil: it has no fields; the value is {}).
	Schema *jsonschema.Schema
}

// Key is the key of the option in the publish request.
func (o PublishOption) Key() string { return o.Plugin + "." + o.Def.GetName() }

// checkPublishOptions: names once each (as editor commands), a label in
// English, config the schema of an object; output, patterns, icon and
// preview are refused.
func checkPublishOptions(mf *pluginv1.Manifest) (map[string]*jsonschema.Schema, error) {
	defs := mf.GetPublishOptions()
	if len(defs) == 0 {
		return nil, nil
	}
	if len(defs) > publishOptionsMax {
		return nil, fmt.Errorf("publish_options: at most %d", publishOptionsMax)
	}
	out := map[string]*jsonschema.Schema{}
	seen := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !editorCommandRe.MatchString(name):
			return nil, fmt.Errorf("publish option %q: a name of lower-case letters, digits, - and _ (at most 40)", name)
		case seen[name]:
			return nil, fmt.Errorf("publish option %s is listed twice", name)
		case d.GetLabel().GetText()["en"] == "":
			return nil, fmt.Errorf("publish option %s: a label in English is required", name)
		case d.GetOutput().GetJson() != "" || len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetPreview():
			return nil, fmt.Errorf("publish option %s: output, patterns, icon and preview are not offered for publish options", name)
		}
		seen[name] = true
		text := d.GetConfig().GetJson()
		s, err := compileSchema(text)
		if err != nil {
			return nil, fmt.Errorf("publish option %s: config: %w", name, err)
		}
		if s != nil {
			var top struct {
				Type string `json:"type"`
			}
			if json.Unmarshal([]byte(text), &top) != nil || top.Type != "object" {
				return nil, fmt.Errorf("publish option %s: config must describe an object", name)
			}
		}
		out[name] = s
	}
	return out, nil
}

// PublishOptions lists the publish options of the usable plugins.
func (m *Manager) PublishOptions() []PublishOption {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []PublishOption
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetPublishOptions() {
			out = append(out, PublishOption{Plugin: e.info.ID, Def: d, Schema: e.publishOptions[d.GetName()]})
		}
	}
	return out
}
