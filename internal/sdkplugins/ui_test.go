package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckUI: contributions to the interface only at offered places, with
// way 1 or 2, an English title and a permission of the plugin's own; a
// place outside the plugin's own pages only with the grant ui.slot:<place>
// asked for.
func TestCheckUI(t *testing.T) {
	title := &pluginv1.LocalizedText{Text: map[string]string{"en": "Board"}}
	view := func(id, slot string, way pluginv1.UiContribution_Way, asset string) *pluginv1.UiContribution {
		return &pluginv1.UiContribution{Id: id, Slot: slot, Title: title, Way: way, Asset: asset}
	}
	blocks, remote := pluginv1.UiContribution_WAY_BLOCKS, pluginv1.UiContribution_WAY_REMOTE
	mf := func(grants []string, ui ...*pluginv1.UiContribution) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Id: "acme.board", Serves: []string{ServesViews}, Ui: ui,
			Permissions: []*pluginv1.PermissionDef{{Key: "acme.board.view"}}}
		for _, g := range grants {
			m.Grants = append(m.Grants, &pluginv1.Grant{Key: g})
		}
		return m
	}
	ok := map[string]*pluginv1.Manifest{
		"own pages":     mf(nil, view("a", "global.page", blocks, ""), view("b", "admin.page", blocks, ""), view("c", "settings", remote, "ui/c.js")),
		"a tile":        mf([]string{"ui.slot:dashboard.tile"}, view("t", "dashboard.tile", blocks, "")),
		"an admin tile": mf([]string{"ui.slot:admin.dashboard.tile"}, view("t", "admin.dashboard.tile", remote, "ui/t.js")),
		"a canvas":      mf(nil, view("d", "global.page", pluginv1.UiContribution_WAY_FRAME, "ui/d.js")),
	}
	for name, m := range ok {
		if err := checkUI(m); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	withPerm := view("p", "global.page", blocks, "")
	withPerm.Permission = "core.admin"
	publicPage := view("p", "global.page", blocks, "")
	publicPage.Public = true
	bad := map[string]struct {
		m    *pluginv1.Manifest
		want string
	}{
		"a tile without its grant":     {mf(nil, view("t", "dashboard.tile", blocks, "")), "needs the grant ui.slot:dashboard.tile"},
		"the grant of another place":   {mf([]string{"ui.slot:dashboard.tile"}, view("t", "admin.dashboard.tile", blocks, "")), "needs the grant ui.slot:admin.dashboard.tile"},
		"a place not offered":          {mf([]string{"ui.slot:editor.panel"}, view("t", "editor.panel", blocks, "")), "not offered yet"},
		"way 3 without a script":       {mf(nil, view("f", "global.page", pluginv1.UiContribution_WAY_FRAME, "")), "need an asset"},
		"no way":                       {mf(nil, view("n", "global.page", pluginv1.UiContribution_WAY_UNSPECIFIED, "")), "only ways 1, 2 and 3"},
		"way 2 without a script":       {mf(nil, view("r", "global.page", remote, "")), "need an asset"},
		"a script for way 1":           {mf(nil, view("r", "global.page", blocks, "ui/r.js")), "an asset only for ways 2 and 3"},
		"a permission of the core":     {mf(nil, withPerm), "not one the plugin declares"},
		"a public page":                {mf(nil, publicPage), "only the view of a live block"},
		"two with one id":              {mf(nil, view("a", "global.page", blocks, ""), view("a", "admin.page", blocks, "")), "not unique"},
		"two settings pages":           {mf(nil, view("a", "settings", blocks, ""), view("b", "settings", blocks, "")), "at most one settings page"},
		"without serves":               {&pluginv1.Manifest{Ui: []*pluginv1.UiContribution{view("a", "global.page", blocks, "")}}, "needs serves"},
		"serves without contributions": {&pluginv1.Manifest{Serves: []string{ServesViews}}, "needs ui"},
	}
	for name, c := range bad {
		if err := checkUI(c.m); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// TestCheckLiveBlocks: a live block names its view at the place
// macro.island, is not inline, and such a view belongs to a live block.
func TestCheckLiveBlocks(t *testing.T) {
	title := &pluginv1.LocalizedText{Text: map[string]string{"en": "Vote"}}
	live := pluginv1.MacroDef_RENDERING_LIVE
	mf := func(macro *pluginv1.MacroDef, ui ...*pluginv1.UiContribution) *pluginv1.Manifest {
		macro.Name, macro.Label = "vote", title
		return &pluginv1.Manifest{Id: "acme.vote", Serves: []string{ServesMacros, ServesViews}, Macros: []*pluginv1.MacroDef{macro}, Ui: ui,
			Grants: []*pluginv1.Grant{{Key: "ui.slot:macro.island"}}}
	}
	island := &pluginv1.UiContribution{Id: "vote-view", Slot: SlotIsland, Title: title, Way: pluginv1.UiContribution_WAY_BLOCKS}
	panel := &pluginv1.UiContribution{Id: "vote-view", Slot: "global.page", Title: title, Way: pluginv1.UiContribution_WAY_BLOCKS}
	good := mf(&pluginv1.MacroDef{Rendering: live, Island: "vote-view"}, island)
	if _, err := checkMacros(good); err != nil {
		t.Fatal(err)
	}
	if err := checkUI(good); err != nil {
		t.Fatal(err)
	}
	// a view for everyone: only of a live block, of way 1, without permission
	open := &pluginv1.UiContribution{Id: "vote-view", Slot: SlotIsland, Title: title, Way: pluginv1.UiContribution_WAY_BLOCKS, Public: true}
	if err := checkUI(mf(&pluginv1.MacroDef{Rendering: live, Island: "vote-view"}, open)); err != nil {
		t.Fatalf("a public view of a live block: %v", err)
	}
	openScript := &pluginv1.UiContribution{Id: "vote-view", Slot: SlotIsland, Title: title, Way: pluginv1.UiContribution_WAY_REMOTE, Asset: "ui/v.js", Public: true}
	openPerm := &pluginv1.UiContribution{Id: "vote-view", Slot: SlotIsland, Title: title, Way: pluginv1.UiContribution_WAY_BLOCKS, Public: true, Permission: "acme.vote.see"}
	for name, u := range map[string]*pluginv1.UiContribution{"with a script": openScript, "with a permission": openPerm} {
		m := mf(&pluginv1.MacroDef{Rendering: live, Island: "vote-view"}, u)
		m.Permissions = []*pluginv1.PermissionDef{{Key: "acme.vote.see"}}
		if err := checkUI(m); err == nil || !strings.Contains(err.Error(), "only the view of a live block") {
			t.Errorf("a public view %s: %v", name, err)
		}
	}
	for name, c := range map[string]struct {
		m    *pluginv1.Manifest
		ui   bool
		want string
	}{
		"no view":                 {mf(&pluginv1.MacroDef{Rendering: live, Island: "missing"}, island), false, "names its view"},
		"a view at another place": {mf(&pluginv1.MacroDef{Rendering: live, Island: "vote-view"}, panel), false, "names its view"},
		"inline":                  {mf(&pluginv1.MacroDef{Rendering: live, Island: "vote-view", Inline: true}, island), false, "not inline"},
		"an island, not live":     {mf(&pluginv1.MacroDef{Rendering: pluginv1.MacroDef_RENDERING_STATIC, Island: "vote-view"}, island), false, "only for a live block"},
		"a view of no block":      {mf(&pluginv1.MacroDef{Rendering: pluginv1.MacroDef_RENDERING_STATIC}, island), true, "belongs to a live block"},
	} {
		var err error
		if c.ui {
			err = checkUI(c.m)
		} else {
			_, err = checkMacros(c.m)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
