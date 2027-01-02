package app

import (
	"context"
	"strconv"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/media"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/internal/uitree"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Views of files of SDK plugins (manifest file_handlers, place file.view;
// plan-sdk-dateiansicht-technik.md, step 2). The page of a file offers
// the views of the plugins that show its type. Before a plugin is asked,
// the wiki checks the file for the person who looks: visible, and not
// protected (view only, watermark, marked category) unless the
// administration allowed protected files for the plugin
// (config.SDKPluginOptions.MediaProtected, decision of 17.12.2026). The
// plugin answers with a tree (checked here) or names one of its views at
// file.view, which then gets {"medium": id}, checked the same way.

// FileViewInfo is a view of a file a person may open.
type FileViewInfo struct {
	Plugin  string            `json:"plugin"`
	Handler string            `json:"handler"`
	Label   map[string]string `json:"label"`
}

// fileViewable returns a medium the person of ctx may see in a view of
// plugin: a type the plugin shows, protected only when allowed. Not found
// otherwise, as for a file one may not see.
func (a *App) fileViewable(ctx context.Context, plugin string, id int64) (*media.Medium, error) {
	if a.Media == nil || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.NotFound("medium")
	}
	c := a.Config.Get()
	m, _, err := a.Media.ForPlugin(ctx, id, c.Plugins.SDKOptions[plugin].MediaProtected, false, 0)
	if err != nil {
		return nil, err
	}
	for _, fh := range a.Instance.SDK.FileHandlers(m.Mime) {
		if fh.Plugin == plugin {
			return m, nil
		}
	}
	return nil, apperr.NotFound("view")
}

// FileViews lists the views of plugins the person of ctx may open for a
// file (none for a file the person may not see).
func (a *App) FileViews(ctx context.Context, id int64) ([]FileViewInfo, error) {
	out := []FileViewInfo{}
	if a.Media == nil || a.Instance == nil || a.Instance.SDK == nil {
		return out, nil
	}
	m, err := a.Media.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, fh := range a.Instance.SDK.FileHandlers(m.Mime) {
		if _, err := a.fileViewable(ctx, fh.Plugin, id); err != nil {
			continue // protected, not allowed for this plugin
		}
		out = append(out, FileViewInfo{Plugin: fh.Plugin, Handler: fh.Def.GetName(), Label: fh.Def.GetLabel().GetText()})
	}
	return out, nil
}

// FileView asks a plugin for its view of a file for the person of ctx and
// returns it checked: a tree, or the view at file.view it names.
func (a *App) FileView(ctx context.Context, id int64, plugin, handler, lang string) (*PluginView, error) {
	m, err := a.fileViewable(ctx, plugin, id)
	if err != nil {
		return nil, err
	}
	var def *pluginv1.NamedDef
	for _, fh := range a.Instance.SDK.FileHandlers(m.Mime) {
		if fh.Plugin == plugin && fh.Def.GetName() == handler {
			def = fh.Def
		}
	}
	if def == nil {
		return nil, apperr.NotFound("view")
	}
	cfg := a.Config.Get()
	tctx, cancel := context.WithTimeout(ctx, time.Duration(limits.Value(cfg, limits.SDKViewSeconds))*time.Second)
	defer cancel()
	p := identity.From(ctx)
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: lang, Identity: p}
	res, err := a.Instance.SDK.ViewFile(tctx, plugin, &pluginv1.ViewFileRequest{
		File: &pluginv1.ObjectRef{Kind: "medium", Id: strconv.FormatInt(m.ID, 10)}, Name: m.Name, ContentType: m.Mime, Download: !m.ViewOnly}, call)
	if err != nil {
		a.Log.Warn("SDK plugin: view of a file not given", "plugin", plugin, "handler", handler, "err", err)
		return nil, apperr.Busy("the view of the plugin is not available right now")
	}
	if ui := res.GetUi(); ui != "" {
		// a view of its own at file.view: it gets the file, checked again
		for _, v := range a.Instance.SDK.Views(plugin) {
			if v.Def.GetId() == ui && v.Def.GetSlot() == sdkplugins.SlotFileView {
				return a.PluginView(ctx, plugin, ui, lang, `{"medium":`+strconv.FormatInt(m.ID, 10)+`}`)
			}
		}
		return nil, apperr.Busy("the view of the plugin cannot be shown: it names no view at %s", sdkplugins.SlotFileView)
	}
	tree, used, err := a.checkTree(plugin, "file:"+handler, []byte(res.GetTreeJson()), a.viewActions(plugin, sdkplugins.SlotFileView, false))
	if err != nil {
		return nil, err
	}
	return &PluginView{Plugin: plugin, View: handler, Slot: sdkplugins.SlotFileView, Title: def.GetLabel().GetText(), Format: uitree.Format,
		Way: "blocks", Tree: tree, Actions: used}, nil
}
