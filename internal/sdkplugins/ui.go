package sdkplugins

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The interface of SDK plugins (manifest: ui; plan-sdk-oberflaeche-ui.md).
//   - Way 1: the plugin describes a view as a tree of building blocks
//     (ewiki.ui.v1, internal/uitree) when the wiki asks Views.DescribeView,
//     and the wiki draws it with its own components.
//   - Way 2: the plugin brings a script (asset ui/<name>.js in its
//     package) that builds such trees in the reader's browser. It runs in a
//     Web Worker inside a sandboxed frame of the wiki's own, never in the
//     page (internal/app/sdkremoteui.go); every tree is checked by the
//     server like those of way 1.
//   - Way 3: the same script also draws on a canvas (an OffscreenCanvas in
//     the same worker; the frame is shown, the script still has no DOM, no
//     network and cannot navigate). For accessibility it keeps a tree of
//     building blocks beside the canvas, where everything one can do is a
//     button or a form (decision of the project owner, 16.12.2026).
// Offered are the plugin's own places (its settings page, a page of the
// administration and a page of its own for everyone) and tiles of the
// dashboard (for everyone, or only for the administration), and places
// beside content: a panel and a menu entry of a page (element.panel,
// element.action), a panel on the pages of a space (space.sidebar) and the
// view of a live block in a page (macro.island; macros.go);
// those get the page or the space as their parameter, checked by the
// wiki (internal/app/sdkviews.go). A place
// outside the plugin's own pages needs the grant ui.slot:<place>, asked
// for in the manifest and confirmed at the installation; without it the
// view is not shown. The other places follow in later steps and are
// refused until then, so a manifest never promises what the wiki does not
// show.

// ServesViews is the extension service of described views.
const ServesViews = "Views"

// UI slots offered so far (true: a place outside the plugin's own pages,
// which needs the grant ui.slot:<place>), and the limit of contributions.
var uiSlots = map[string]bool{"settings": false, "admin.page": false, "global.page": false,
	"dashboard.tile": true, "admin.dashboard.tile": true,
	"element.panel": true, "element.action": true, "space.sidebar": true,
	SlotIsland: true, SlotEditor: true, SlotFileView: true}

// GrantUISlot is the prefix of the grant of a place outside the plugin's
// own pages.
const GrantUISlot = "ui.slot:"

const maxUIContributions = 20

var (
	uiIDRe    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	uiAssetRe = regexp.MustCompile(`^ui/[a-z0-9][a-z0-9-]{0,40}\.js$`)
)

// maxUIAsset is the largest script a package may bring for a view; the
// expert setting core.plugins.sdk_remote_kb (512 KB) is checked when it is
// delivered.
const maxUIAsset = 4 << 20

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
		case d.GetWay() != pluginv1.UiContribution_WAY_BLOCKS && !HasScript(d):
			return fmt.Errorf("ui %s: only ways 1, 2 and 3 (WAY_BLOCKS, WAY_REMOTE, WAY_FRAME) are offered", id)
		case HasScript(d) && !uiAssetRe.MatchString(d.GetAsset()):
			return fmt.Errorf("ui %s: ways 2 and 3 need an asset ui/<name>.js", id)
		case d.GetWay() == pluginv1.UiContribution_WAY_BLOCKS && d.GetAsset() != "":
			return fmt.Errorf("ui %s: an asset only for ways 2 and 3", id)
		case !slotOffered(d.GetSlot()):
			return fmt.Errorf("ui %s: the place %q is not offered yet (settings, admin.page, global.page, dashboard.tile, admin.dashboard.tile, element.panel, element.action, space.sidebar, macro.island, macro.editor, file.view)", id, d.GetSlot())
		case d.GetSlot() == SlotIsland && !islandUsed(mf, id):
			return fmt.Errorf("ui %s: a view at %s belongs to a live block that names it (macros: island)", id, SlotIsland)
		case d.GetSlot() == SlotEditor && !editorUsed(mf, id):
			return fmt.Errorf("ui %s: a view at %s belongs to a block that names it (macros: editor)", id, SlotEditor)
		case uiSlots[d.GetSlot()] && !asksGrant(mf, GrantUISlot+d.GetSlot()):
			return fmt.Errorf("ui %s: the place %s needs the grant %s%s", id, d.GetSlot(), GrantUISlot, d.GetSlot())
		case d.GetTitle().GetText()["en"] == "":
			return fmt.Errorf("ui %s: a title in English is required", id)
		case len(d.GetFrameOrigins()) > 0 || d.GetAction() != "" || d.GetShortcut() != "" || d.GetIcon() != "":
			return fmt.Errorf("ui %s: frame_origins, action, shortcut and icon are not offered yet", id)
		case d.GetPublic() && (d.GetSlot() != SlotIsland || d.GetWay() != pluginv1.UiContribution_WAY_BLOCKS || d.GetPermission() != ""):
			return fmt.Errorf("ui %s: only the view of a live block (%s) of way 1 without permission can be public", id, SlotIsland)
		case d.GetPermission() != "" && !permOfPlugin(mf, d.GetPermission()):
			return fmt.Errorf("ui %s: the permission %q is not one the plugin declares", id, d.GetPermission())
		}
		if err := checkUIImages(d); err != nil {
			return err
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

// HasScript reports whether a contribution runs a script of the plugin in
// the browser: way 2 (it builds trees) and way 3 (it also draws on a
// canvas); both in a Web Worker of the wiki's sandboxed frame.
func HasScript(d *pluginv1.UiContribution) bool {
	return d.GetWay() == pluginv1.UiContribution_WAY_REMOTE || d.GetWay() == pluginv1.UiContribution_WAY_FRAME
}

// slotOffered reports whether the wiki shows contributions at the place.
func slotOffered(slot string) bool {
	_, ok := uiSlots[slot]
	return ok
}

// islandUsed reports whether a live block of the manifest names the view.
func islandUsed(mf *pluginv1.Manifest, id string) bool {
	return slices.ContainsFunc(mf.GetMacros(), func(m *pluginv1.MacroDef) bool {
		return m.GetRendering() == pluginv1.MacroDef_RENDERING_LIVE && m.GetIsland() == id
	})
}

// editorUsed reports whether a block names the view id as its dialog.
func editorUsed(mf *pluginv1.Manifest, id string) bool {
	return slices.ContainsFunc(mf.GetMacros(), func(m *pluginv1.MacroDef) bool { return m.GetEditor() == id })
}

// asksGrant reports whether the manifest asks for the grant key.
func asksGrant(mf *pluginv1.Manifest, key string) bool {
	return slices.ContainsFunc(mf.GetGrants(), func(g *pluginv1.Grant) bool { return g.GetKey() == key })
}

// permOfPlugin reports whether key is a permission the plugin declares.
func permOfPlugin(mf *pluginv1.Manifest, key string) bool {
	return slices.ContainsFunc(mf.GetPermissions(), func(p *pluginv1.PermissionDef) bool { return p.GetKey() == key })
}

// Views lists the contributions of the usable plugins (all plugins for an
// empty pluginID), in the order of their manifests; those at a place
// outside the plugin's own pages only with the grant confirmed.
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
			if uiSlots[d.GetSlot()] && !slices.Contains(e.info.Grants, GrantUISlot+d.GetSlot()) {
				continue
			}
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

// UIAssets are the scripts of views a manifest names (ui, way 2), each once.
func UIAssets(mf *pluginv1.Manifest) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range mf.GetUi() {
		if a := d.GetAsset(); a != "" && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

// loadUIAssets reads the scripts of the views of ways 2 and 3, below the plugin's
// directory (dir), each a regular file of at most maxUIAsset.
func loadUIAssets(mf *pluginv1.Manifest, dir string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, d := range mf.GetUi() {
		a := d.GetAsset()
		if !HasScript(d) || out[a] != nil {
			continue
		}
		if !uiAssetRe.MatchString(a) { // checked before; the path is built from it
			return nil, fmt.Errorf("ui %s: the asset %q is not valid", d.GetId(), a)
		}
		path := filepath.Join(dir, filepath.FromSlash(a))
		st, err := os.Lstat(path) // #nosec G703 -- a checked asset name (ui/<name>.js) below the plugin's directory
		switch {
		case err != nil:
			return nil, fmt.Errorf("ui %s: %w", d.GetId(), err)
		case !st.Mode().IsRegular():
			return nil, fmt.Errorf("ui %s: %s is not a file", d.GetId(), a)
		case st.Size() > maxUIAsset:
			return nil, fmt.Errorf("ui %s: %s is larger than %d MB", d.GetId(), a, maxUIAsset>>20)
		}
		b, err := os.ReadFile(path) // #nosec G304 G703 -- a checked asset name below the plugin's directory, a regular file
		if err != nil {
			return nil, fmt.Errorf("ui %s: %w", d.GetId(), err)
		}
		out[a] = b
	}
	return out, nil
}

// ViewScript returns the script of a view of way 2 or 3 of a usable plugin.
func (m *Manager) ViewScript(pluginID, view string) ([]byte, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.info.ID != pluginID || e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetUi() {
			if d.GetId() == view && HasScript(d) {
				b, ok := e.uiAssets[d.GetAsset()]
				return b, ok
			}
		}
	}
	return nil, false
}
