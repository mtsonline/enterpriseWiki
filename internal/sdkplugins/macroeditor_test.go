package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckMacroEditor: a block's own dialog is a view at macro.editor
// that the block names, with the grant of that place; a view there that no
// block names is refused.
func TestCheckMacroEditor(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "Board"}}
	mf := func(change func(*pluginv1.Manifest)) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Id: "acme.x", Serves: []string{ServesMacros, ServesViews},
			Grants: []*pluginv1.Grant{{Key: GrantUISlot + SlotEditor}},
			Macros: []*pluginv1.MacroDef{{Name: "board", Label: label, Editor: "board-dialog"}},
			Ui:     []*pluginv1.UiContribution{{Id: "board-dialog", Slot: SlotEditor, Title: label, Way: pluginv1.UiContribution_WAY_BLOCKS}}}
		if change != nil {
			change(m)
		}
		return m
	}
	if _, err := checkMacros(mf(nil)); err != nil {
		t.Fatalf("a block with its dialog: %v", err)
	}
	if err := checkUI(mf(nil)); err != nil {
		t.Fatalf("the dialog: %v", err)
	}
	if _, err := checkMacros(mf(func(m *pluginv1.Manifest) { m.Macros[0].Editor = "other" })); err == nil || !strings.Contains(err.Error(), "its editor names a view") {
		t.Errorf("an editor that is no view at macro.editor: %v", err)
	}
	if err := checkUI(mf(func(m *pluginv1.Manifest) { m.Macros[0].Editor = "" })); err == nil || !strings.Contains(err.Error(), "belongs to a block that names it") {
		t.Errorf("a dialog no block names: %v", err)
	}
	if err := checkUI(mf(func(m *pluginv1.Manifest) { m.Grants = nil })); err == nil || !strings.Contains(err.Error(), "needs the grant") {
		t.Errorf("without the grant: %v", err)
	}
}
