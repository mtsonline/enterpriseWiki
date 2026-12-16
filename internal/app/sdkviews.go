package app

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/internal/uitree"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Views of SDK plugins, way 1 (plan-sdk-oberflaeche-ui.md): the plugin
// describes a view as a tree of building blocks (ewiki.ui.v1) and the
// wiki draws it with its own components (web/src/core/pluginviews.ts).
//   - Who may see a view: the plugin's settings page and its pages in the
//     administration only who manages plugins (or has the view's own
//     permission of the plugin), its own pages every signed-in person (or
//     who has the view's permission).
//   - The plugin is asked with a call token of the person, within
//     core.plugins.sdk_view_seconds.
//   - The tree is checked before it reaches a browser (internal/uitree):
//     only known building blocks, plain texts, safe links, and buttons and
//     forms that name an action of this plugin. Each such action goes with
//     its method and path, so the browser calls it through the wiki like
//     any other action of the plugin (rights, checks and audit as there).

// PluginView is a checked view, ready to draw.
type PluginView struct {
	Plugin string            `json:"plugin"`
	View   string            `json:"view"`
	Slot   string            `json:"slot"`
	Title  map[string]string `json:"title"`
	Format string            `json:"format"` // uitree.Format
	Tree   *uitree.Node      `json:"tree"`
	// Actions the tree names, with how the browser calls them.
	Actions map[string]ViewAction `json:"actions"`
}

// ViewAction is how the browser calls an action of a view: below
// /api/v1/x/<plugin>/.
type ViewAction struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// ViewInfo names a view a person may open (for menus).
type ViewInfo struct {
	Plugin string            `json:"plugin"`
	View   string            `json:"view"`
	Slot   string            `json:"slot"`
	Title  map[string]string `json:"title"`
}

// mayView reports whether the person of ctx may see the view.
func mayView(ctx context.Context, v sdkplugins.View) bool {
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return false
	}
	if key := v.Def.GetPermission(); key != "" {
		return perm.Has(ctx, key)
	}
	switch v.Def.GetSlot() {
	case "settings", "admin.page":
		return perm.Has(ctx, "core.plugins.manage")
	}
	return true // global.page: every signed-in person
}

// PluginViews lists the views the person of ctx may open.
func (a *App) PluginViews(ctx context.Context) []ViewInfo {
	out := []ViewInfo{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out
	}
	for _, v := range a.Instance.SDK.Views("") {
		if mayView(ctx, v) {
			out = append(out, ViewInfo{Plugin: v.Plugin, View: v.Def.GetId(), Slot: v.Def.GetSlot(), Title: v.Def.GetTitle().GetText()})
		}
	}
	return out
}

// PluginView asks the plugin for one of its views and checks the tree.
// paramsJSON are the parameters of the place (an object, may be empty).
func (a *App) PluginView(ctx context.Context, plugin, view, lang, paramsJSON string) (*PluginView, error) {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.NotFound("view")
	}
	var v *sdkplugins.View
	for _, x := range a.Instance.SDK.Views(plugin) {
		if x.Def.GetId() == view {
			v = &x
			break
		}
	}
	if v == nil || !mayView(ctx, *v) {
		return nil, apperr.NotFound("view")
	}
	if paramsJSON == "" {
		paramsJSON = "{}"
	}
	var obj map[string]any
	if len(paramsJSON) > 4<<10 || json.Unmarshal([]byte(paramsJSON), &obj) != nil {
		return nil, apperr.BadRequest("the parameters of a view are a JSON object of at most 4 KB")
	}
	cfg := a.Config.Get()
	tctx, cancel := context.WithTimeout(ctx, time.Duration(limits.Value(cfg, limits.SDKViewSeconds))*time.Second)
	defer cancel()
	p := identity.From(ctx)
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: lang, Identity: p}
	res, err := a.Instance.SDK.DescribeView(tctx, plugin, &pluginv1.DescribeViewRequest{View: view, ParamsJson: paramsJSON}, call)
	if err != nil {
		a.Log.Warn("SDK plugin: view not described", "plugin", plugin, "view", view, "err", err)
		return nil, apperr.Busy("the view of the plugin is not available right now")
	}
	actions := map[string]ViewAction{}
	for _, info := range a.Instance.SDK.List() {
		if info.ID != plugin {
			continue
		}
		for _, ac := range info.Actions {
			// an action a view may name: no parameters in its path (the
			// browser sends the values of a button or form as the body)
			if !strings.Contains(ac.Path, "{") {
				actions[ac.ID] = ViewAction{Method: ac.Method, Path: ac.Path}
			}
		}
	}
	lim := uitree.Limits{Nodes: int(limits.Value(cfg, limits.SDKViewNodes)), Depth: uitree.DefaultLimits.Depth, Bytes: int(limits.Bytes(cfg, limits.SDKViewKB))}
	tree, err := uitree.Parse([]byte(res.GetTreeJson()), lim, func(id string) bool { _, ok := actions[id]; return ok })
	if err != nil {
		a.Log.Warn("SDK plugin: view refused", "plugin", plugin, "view", view, "err", err)
		return nil, apperr.Busy("the view of the plugin cannot be shown: %s", err.Error())
	}
	used := map[string]ViewAction{}
	collectActions(tree, actions, used)
	return &PluginView{Plugin: plugin, View: view, Slot: v.Def.GetSlot(), Title: v.Def.GetTitle().GetText(), Format: uitree.Format, Tree: tree, Actions: used}, nil
}

// collectActions keeps the actions the tree names (the browser learns no
// others).
func collectActions(n *uitree.Node, all, used map[string]ViewAction) {
	if n == nil {
		return
	}
	if n.Action != "" {
		used[n.Action] = all[n.Action]
	}
	for _, c := range n.Children {
		collectActions(c, all, used)
	}
	for _, tb := range n.Tabs {
		for _, c := range tb.Children {
			collectActions(c, all, used)
		}
	}
}
