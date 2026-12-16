package sdkplugins

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The interface of SDK plugins (manifest: ui; plan-sdk-oberflaeche-ui.md).
// Step 1 offers way 1: the plugin describes a view as a tree of building
// blocks (ewiki.ui.v1, internal/uitree) when the wiki asks Views.DescribeView,
// and the wiki draws it with its own components. Offered are the plugin's
// own places (its settings page, a page of the administration and a page
// of its own for everyone); ways 2 and 3 and the other places follow in
// later steps and are refused until then, so a manifest never promises
// what the wiki does not show.

// ServesViews is the extension service of described views.
const ServesViews = "Views"

// UI slots offered so far, and the limit of contributions.
var uiSlots = map[string]bool{"settings": true, "admin.page": true, "global.page": true}

const maxUIContributions = 20

var uiIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// View is a contribution of a plugin to the interface.
type View struct {
	Plugin string
	Def    *pluginv1.UiContribution
}

// checkUI: contributions with way 1 on an offered place, an id and an
// English title; a permission only of the plugin's own or of the core;
// serves Views, and the other way round.
func checkUI(mf *pluginv1.Manifest) error {
	defs := mf.GetUi()
	serves := slices.Contains(mf.GetServes(), ServesViews)
	switch {
	case len(defs) > 0 && !serves:
		return fmt.Errorf("ui needs serves: [%s]", ServesViews)
	case serves && len(defs) == 0:
		return fmt.Errorf("serves %s needs ui", ServesViews)
	case len(defs) > maxUIContributions:
		return fmt.Errorf("ui: at most %d", maxUIContributions)
	}
	seen := map[string]bool{}
	settings := 0
	for _, d := range defs {
		id := d.GetId()
		switch {
		case !uiIDRe.MatchString(id) || seen[id]:
			return fmt.Errorf("ui: the id %q is not valid or not unique", id)
		case d.GetWay() != pluginv1.UiContribution_WAY_BLOCKS:
			return fmt.Errorf("ui %s: only way 1 (WAY_BLOCKS) is offered yet", id)
		case !uiSlots[d.GetSlot()]:
			return fmt.Errorf("ui %s: the place %q is not offered yet (settings, admin.page, global.page)", id, d.GetSlot())
		case d.GetTitle().GetText()["en"] == "":
			return fmt.Errorf("ui %s: a title in English is required", id)
		case d.GetAsset() != "" || len(d.GetFrameOrigins()) > 0 || d.GetAction() != "" || d.GetShortcut() != "" || d.GetIcon() != "":
			return fmt.Errorf("ui %s: asset, frame_origins, action, shortcut and icon are not offered yet", id)
		case d.GetPermission() != "" && !permOfPlugin(mf, d.GetPermission()):
			return fmt.Errorf("ui %s: the permission %q is not one the plugin declares", id, d.GetPermission())
		}
		if d.GetSlot() == "settings" {
			settings++
		}
		seen[id] = true
	}
	if settings > 1 {
		return fmt.Errorf("ui: at most one settings page")
	}
	return nil
}

// permOfPlugin reports whether key is a permission the plugin declares.
func permOfPlugin(mf *pluginv1.Manifest, key string) bool {
	return slices.ContainsFunc(mf.GetPermissions(), func(p *pluginv1.PermissionDef) bool { return p.GetKey() == key })
}

// Views lists the contributions of the usable plugins (all plugins for an
// empty pluginID), in the order of their manifests.
func (m *Manager) Views(pluginID string) []View {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []View
	for _, e := range m.entries {
		if (pluginID != "" && e.info.ID != pluginID) || e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetUi() {
			out = append(out, View{Plugin: e.info.ID, Def: d})
		}
	}
	return out
}

// DescribeView asks the plugin for the tree of a view, for the person of
// c (or its own account without one); the deadline of ctx applies. The
// tree is not checked yet.
func (m *Manager) DescribeView(ctx context.Context, pluginID string, req *pluginv1.DescribeViewRequest, c sdkhost.Call) (*pluginv1.DescribeViewResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.DescribeView(ctx, req, c)
}
