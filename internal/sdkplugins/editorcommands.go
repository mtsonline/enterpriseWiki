package sdkplugins

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Editor commands of SDK plugins (manifest: editor_commands; plan
// plan-sdk-editorbefehle-eigenschaftstypen.md, part 2). This host offers
// the commands of the "/" menu (KIND_SLASH): the person chooses one in the
// editor, fills in its form (params), and the plugin answers what to
// insert (Markdown or a block), asked with the person's call token. The
// other kinds (toolbar, paste, mentions) and icon, shortcut and patterns
// are refused until the editor offers them.

// ServesEditorCommands is the extension service of editor commands.
const ServesEditorCommands = "EditorCommands"

// editorCommandsMax is the most editor commands a plugin declares.
const editorCommandsMax = 20

var editorCommandRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// EditorCommand is a declared editor command of a usable plugin.
type EditorCommand struct {
	Plugin string
	Def    *pluginv1.EditorCommandDef
	// Params checks the answers of its form; nil: it has none.
	Params *jsonschema.Schema
}

// checkEditorCommands: names once each, a label in English, the kind
// KIND_SLASH, a form that is a schema of an object; serves: EditorCommands.
func checkEditorCommands(mf *pluginv1.Manifest) (map[string]*jsonschema.Schema, error) {
	defs := mf.GetEditorCommands()
	if len(defs) == 0 {
		return nil, nil
	}
	if len(defs) > editorCommandsMax {
		return nil, fmt.Errorf("editor_commands: at most %d", editorCommandsMax)
	}
	if !slices.Contains(mf.GetServes(), ServesEditorCommands) {
		return nil, fmt.Errorf("editor_commands need serves: [%s]", ServesEditorCommands)
	}
	out := map[string]*jsonschema.Schema{}
	seen := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !editorCommandRe.MatchString(name):
			return nil, fmt.Errorf("editor command %q: a name of lower-case letters, digits, - and _ (at most 40)", name)
		case seen[name]:
			return nil, fmt.Errorf("editor command %s is listed twice", name)
		case d.GetLabel().GetText()["en"] == "":
			return nil, fmt.Errorf("editor command %s: a label in English is required", name)
		case d.GetKind() != pluginv1.EditorCommandDef_KIND_SLASH:
			return nil, fmt.Errorf("editor command %s: only KIND_SLASH (the \"/\" menu) is offered yet", name)
		case len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetShortcut() != "":
			return nil, fmt.Errorf("editor command %s: patterns, icon and shortcut are not offered yet", name)
		}
		seen[name] = true
		text := d.GetParams().GetJson()
		s, err := compileSchema(text)
		if err != nil {
			return nil, fmt.Errorf("editor command %s: params: %w", name, err)
		}
		if s != nil {
			var top struct {
				Type string `json:"type"`
			}
			if json.Unmarshal([]byte(text), &top) != nil || top.Type != "object" {
				return nil, fmt.Errorf("editor command %s: params must describe an object", name)
			}
		}
		out[name] = s
	}
	return out, nil
}

// EditorCommands lists the editor commands of the usable plugins.
func (m *Manager) EditorCommands() []EditorCommand {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []EditorCommand
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetEditorCommands() {
			out = append(out, EditorCommand{Plugin: e.info.ID, Def: d, Params: e.editorCommands[d.GetName()]})
		}
	}
	return out
}

// RunCommand asks the plugin what a command inserts, with the call token
// of the person of c.
func (m *Manager) RunCommand(ctx context.Context, pluginID string, req *pluginv1.RunCommandRequest, c sdkhost.Call) (*pluginv1.EditorInsert, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.RunCommand(ctx, req, c)
}
