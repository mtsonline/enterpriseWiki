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
	bad := map[string]struct {
		m    *pluginv1.Manifest
		want string
	}{
		"a tile without its grant":     {mf(nil, view("t", "dashboard.tile", blocks, "")), "needs the grant ui.slot:dashboard.tile"},
		"the grant of another place":   {mf([]string{"ui.slot:dashboard.tile"}, view("t", "admin.dashboard.tile", blocks, "")), "needs the grant ui.slot:admin.dashboard.tile"},
		"a place not offered":          {mf([]string{"ui.slot:file.view"}, view("t", "file.view", blocks, "")), "not offered yet"},
		"way 3 without a script":       {mf(nil, view("f", "global.page", pluginv1.UiContribution_WAY_FRAME, "")), "need an asset"},
		"no way":                       {mf(nil, view("n", "global.page", pluginv1.UiContribution_WAY_UNSPECIFIED, "")), "only ways 1, 2 and 3"},
		"way 2 without a script":       {mf(nil, view("r", "global.page", remote, "")), "need an asset"},
		"a script for way 1":           {mf(nil, view("r", "global.page", blocks, "ui/r.js")), "an asset only for ways 2 and 3"},
		"a permission of the core":     {mf(nil, withPerm), "not one the plugin declares"},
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
