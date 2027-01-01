package sdkplugins

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Macros of SDK plugins (plan-sdk-content.md, step 1): the plugin lists
// them in its manifest (macros, with serves: [Macros]) and renders them
// (Macros.RenderMacro). A macro is named "<plugin-id>.<name>" in pages, so
// no plugin can take the name of a macro of the core or of another plugin.
// The host checks the parameters against the schema before the plugin
// sees them, renders without a person (the same HTML for every reader;
// what depends on the reader belongs in the plugin's own actions) and
// cleans the answer (see internal/app/sdkmacros.go).

// ServesMacros is the extension service of macros (manifest: serves).
const ServesMacros = "Macros"

var macroLocalRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)

// MacroName is the name of a plugin's macro in pages.
func MacroName(pluginID, name string) string { return pluginID + "." + name }

// Macro is a macro of an SDK plugin, with its checked parameters.
type Macro struct {
	Plugin  string
	Version string // of the plugin: a new version renders anew
	Def     *pluginv1.MacroDef
	// Params is the compiled schema of the parameters (nil: none).
	Params *jsonschema.Schema
}

// checkMacros: names in the plugin's namespace and short enough for the
// pages, a compilable schema, and only what the host supports now.
func checkMacros(mf *pluginv1.Manifest) (map[string]*jsonschema.Schema, error) {
	defs := mf.GetMacros()
	serves := slices.Contains(mf.GetServes(), ServesMacros)
	switch {
	case len(defs) > 0 && !serves:
		return nil, errors.New("macros need serves: [Macros]")
	case serves && len(defs) == 0:
		return nil, errors.New("serves Macros, but the manifest lists no macro")
	}
	out := map[string]*jsonschema.Schema{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !macroLocalRe.MatchString(name):
			return nil, fmt.Errorf("macro %q: a name of lower-case letters, digits, - and _ (at most 31)", name)
		case len(MacroName(mf.GetId(), name)) > 64:
			return nil, fmt.Errorf("macro %s: the name with the plugin id is longer than 64 characters", name)
		case out[name] != nil:
			return nil, fmt.Errorf("macro %s is listed twice", name)
		case d.GetHasBody():
			return nil, fmt.Errorf("macro %s: macros with a body are not supported for SDK plugins yet", name)
		case d.GetRendering() == pluginv1.MacroDef_RENDERING_LIVE && slotDef(mf, d.GetIsland(), SlotIsland) == nil:
			return nil, fmt.Errorf("macro %s: a live block names its view under ui (island), at the place %s", name, SlotIsland)
		case d.GetRendering() == pluginv1.MacroDef_RENDERING_LIVE && d.GetInline():
			return nil, fmt.Errorf("macro %s: a live block is not inline", name)
		case d.GetRendering() != pluginv1.MacroDef_RENDERING_LIVE && d.GetIsland() != "":
			return nil, fmt.Errorf("macro %s: an island only for a live block (rendering: RENDERING_LIVE)", name)
		case d.GetEditor() != "" && slotDef(mf, d.GetEditor(), SlotEditor) == nil:
			return nil, fmt.Errorf("macro %s: its editor names a view under ui at the place %s", name, SlotEditor)
		case d.GetLabel().GetText()["en"] == "":
			return nil, fmt.Errorf("macro %s: a label in English is required", name)
		}
		s, err := compileSchema(d.GetParams().GetJson())
		if err != nil {
			return nil, fmt.Errorf("macro %s: parameters: %w", name, err)
		}
		if err := checkInstanceSettings(mf, "macro "+name, d.GetParams().GetJson()); err != nil {
			return nil, err
		}
		out[name] = s
	}
	return out, nil
}

// SlotIsland is the place of the view of a live block (macro.island).
const SlotIsland = "macro.island"

// SlotEditor is the place of a block's own dialog for its settings
// (macro.editor); such a view may end with the reserved action
// ActionSettings.
const SlotEditor = "macro.editor"

// ActionSettings is the reserved action of a view at macro.editor: the
// browser hands the values to the wiki, which checks them against the
// block's schema and writes them into the block (never the plugin).
// Actions of plugins carry their id, so none can be named so.
const ActionSettings = "ewiki.settings"

// slotDef is the view at the place slot with the id, or nil.
func slotDef(mf *pluginv1.Manifest, id, slot string) *pluginv1.UiContribution {
	for _, d := range mf.GetUi() {
		if id != "" && d.GetId() == id && d.GetSlot() == slot {
			return d
		}
	}
	return nil
}

// Macros are the macros of the usable plugins.
func (m *Manager) Macros() []Macro {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Macro
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetMacros() {
			out = append(out, Macro{Plugin: e.info.ID, Version: e.info.Version, Def: d, Params: e.macros[d.GetName()]})
		}
	}
	return out
}

// RenderMacro asks the plugin to render one of its macros, starting it if
// needed. The deadline of ctx applies; the answer is not cleaned yet.
func (m *Manager) RenderMacro(ctx context.Context, pluginID string, req *pluginv1.RenderMacroRequest) (*pluginv1.RenderMacroResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.RenderMacro(ctx, req)
}
