package app

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/markdown"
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
	// Way: "blocks" (the tree is here), "remote" (Frame is the address of
	// the frame whose script builds the trees; sdkremoteui.go) or "canvas"
	// (the same, and the frame is shown: its script also draws)
	Way   string `json:"way"`
	Frame string `json:"frame,omitempty"`
	// StartSeconds is how long the page waits for the first tree of a
	// view of way 2 (limit core.plugins.sdk_remote_start_seconds).
	StartSeconds int64        `json:"start_seconds,omitempty"`
	Tree         *uitree.Node `json:"tree,omitempty"`
	// Actions the tree names, with how the browser calls them.
	Actions map[string]ViewAction `json:"actions"`
}

// ViewAction is how the browser calls an action of a view: below
// /api/v1/x/<plugin>/, with every {name} segment of the path filled from
// the params of the button or form (each value one segment, encoded). The
// call is checked there like every call: rights, schemas, audit.
type ViewAction struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	// Files are the properties of the body that take a file (for the
	// check of file fields; the browser does not need them)
	Files []string `json:"-"`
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
	if v.Def.GetPublic() {
		return true // the view of a live block for everyone (the manifest check allows nothing else)
	}
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return false
	}
	if key := v.Def.GetPermission(); key != "" {
		return perm.Has(ctx, key)
	}
	switch v.Def.GetSlot() {
	case "settings", "admin.page", "admin.dashboard.tile":
		return perm.Has(ctx, "core.plugins.manage")
	}
	return true // global.page, dashboard.tile: every signed-in person
}

// placeParam is the one parameter of a place beside content: the page
// (element.panel, element.action) or the space (space.sidebar).
var placeParam = map[string]string{"element.panel": "element", "element.action": "element", "space.sidebar": "space", sdkplugins.SlotFileView: "medium"}

// checkPlace checks the parameters of a view at a place beside content
// before the plugin learns them: exactly the page or the space of the
// place, which the person of ctx may see (else not found, as for any page
// one may not see). Views at other places take any parameters.
func (a *App) checkPlace(ctx context.Context, plugin, slot string, params map[string]any) error {
	key, ok := placeParam[slot]
	if !ok {
		return nil
	}
	id, ok := wholeNumber(params[key])
	if len(params) != 1 || !ok {
		return apperr.BadRequest("a view at %s takes exactly the parameter %q (a number)", slot, key)
	}
	if key == "medium" {
		// a view of a file: a file the person may see, of a type the plugin
		// shows, protected only when allowed (sdkfileviews.go)
		_, err := a.fileViewable(ctx, plugin, id)
		return err
	}
	if key == "element" {
		seen, err := a.Content.VisibleElements(ctx, []int64{id})
		if err != nil {
			return err
		}
		if !seen[id] {
			return apperr.NotFound("element")
		}
		return nil
	}
	sp, err := a.Content.SpaceOf(ctx, id)
	if err != nil {
		if status, _, _ := apperr.Status(err); status == http.StatusNotFound {
			return apperr.NotFound("space")
		}
		return err
	}
	if sp == nil || sp.ID != id { // not visible, or a category inside a space
		return apperr.NotFound("space")
	}
	return nil
}

// PublicTokenRe is what a token from a link may be: of a confirmation page
// or of the address of a page with a public view.
var PublicTokenRe = regexp.MustCompile(`^[A-Za-z0-9._~-]{16,512}$`)

// islandParams are the parameters of the view of a live block (place
// macro.island): the browser names only the page and the number of the
// block in it ({"element": id, "index": n}); the wiki reads that block
// from the page as the person may see it (content.MacroAt: a page the
// person may not see is not found), checks that it is the live block of
// this view and its settings against the schema, and hands the plugin
// {"element": id, "macro": {settings}}. So no reader can give a plugin
// settings that are not in the page. A public view (public) may also take
// the token of the page's address ("token", as a confirmation link), which
// the plugin gets as it is.
func (a *App) islandParams(ctx context.Context, plugin, view, lang string, public bool, params map[string]any) (string, error) {
	id, okID := wholeNumber(params["element"])
	index, okIndex := wholeNumber(params["index"])
	token, hasToken := params["token"]
	want := 2
	if hasToken {
		want = 3
		tok, _ := token.(string)
		if !public || !PublicTokenRe.MatchString(tok) {
			return "", apperr.BadRequest("a token only for a public view: 16 to 512 characters of A-Z a-z 0-9 . _ ~ -")
		}
	}
	if len(params) != want || !okID || !okIndex || index > 200 {
		return "", apperr.BadRequest("a view at %s takes exactly the parameters %q and %q (numbers), a public view also %q", sdkplugins.SlotIsland, "element", "index", "token")
	}
	found, err := a.Content.MacroAt(ctx, id, int(index), lang)
	if err != nil {
		return "", err
	}
	for _, m := range a.Instance.SDK.Macros() {
		if m.Plugin != plugin || m.Def.GetIsland() != view || sdkplugins.MacroName(plugin, m.Def.GetName()) != found.Name {
			continue
		}
		raw, err := checkedSettings(m, found.Params)
		if err != nil {
			return "", err
		}
		in := map[string]any{"element": id, "macro": json.RawMessage(raw)}
		if hasToken {
			in["token"] = token
		}
		out, err := json.Marshal(in)
		return string(out), err
	}
	return "", apperr.NotFound("block")
}

// editorParams are the parameters of a block's own dialog (place
// macro.editor): the browser names the block and its settings as they
// stand in the page (text, {"macro": name, "settings": {...}}); the wiki
// checks that the block belongs to the plugin and names this view, and the
// settings against the block's schema. The plugin gets them typed. Settings
// that do not fit are refused: the editor then shows the dialog built from
// the schema.
func (a *App) editorParams(plugin, view string, params map[string]any) (string, error) {
	name, _ := params["macro"].(string)
	raw, _ := params["settings"].(map[string]any)
	if len(params) != 2 || name == "" || raw == nil {
		return "", apperr.BadRequest("a view at %s takes exactly the parameters %q (the block) and %q (an object)", sdkplugins.SlotEditor, "macro", "settings")
	}
	m, ok := a.sdkMacro(plugin, name)
	if !ok || m.Def.GetEditor() != view {
		return "", apperr.NotFound("block")
	}
	text := map[string]string{}
	for k, v := range raw {
		s, ok := v.(string)
		if !ok {
			return "", apperr.BadRequest("the settings of a block are text, as in the page")
		}
		text[k] = s
	}
	typed, err := checkedSettings(m, text)
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(map[string]any{"macro": name, "settings": json.RawMessage(typed)})
	return string(out), err
}

// sdkMacro finds a block of a usable plugin by its full name.
func (a *App) sdkMacro(plugin, name string) (sdkplugins.Macro, bool) {
	for _, m := range a.Instance.SDK.Macros() {
		if m.Plugin == plugin && sdkplugins.MacroName(plugin, m.Def.GetName()) == name {
			return m, true
		}
	}
	return sdkplugins.Macro{}, false
}

// checkedSettings types the settings of a block (text, without the options
// of every block) and checks them against its schema.
func checkedSettings(m sdkplugins.Macro, text map[string]string) ([]byte, error) {
	own := map[string]string{}
	for k, v := range text {
		if k != content.OptionsParam {
			own[k] = v
		}
	}
	typed, err := paramsJSON(m.Def.GetParams().GetJson(), own)
	if err != nil {
		return nil, apperr.BadRequest("the settings of this block are not valid: %s", err.Error())
	}
	if m.Params != nil {
		var v any
		if json.Unmarshal(typed, &v) != nil || m.Params.Validate(v) != nil {
			return nil, apperr.BadRequest("the settings of this block are not valid")
		}
	}
	return typed, nil
}

// CheckMacroSettings checks the values a block's own dialog ended with
// (the reserved action ewiki.settings) against the block's schema and
// returns them as the text the page keeps. Only scalar values; unknown
// fields and wrong types are refused by the schema.
func (a *App) CheckMacroSettings(plugin, name string, values map[string]any) (map[string]string, error) {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.NotFound("block")
	}
	m, ok := a.sdkMacro(plugin, name)
	if !ok || (&sdkMacro{a: a, m: m}).Editor() == "" {
		return nil, apperr.NotFound("block") // no dialog of its own (or not granted)
	}
	if len(values) > 50 {
		return nil, apperr.BadRequest("at most 50 settings")
	}
	if m.Params != nil {
		if err := m.Params.Validate(any(values)); err != nil {
			return nil, apperr.BadRequest("the settings do not fit the block: %s", err.Error())
		}
	}
	out := map[string]string{}
	for k, v := range values {
		switch x := v.(type) {
		case string:
			out[k] = x
		case bool:
			out[k] = strconv.FormatBool(x)
		case float64:
			out[k] = strconv.FormatFloat(x, 'f', -1, 64)
		case json.Number:
			out[k] = x.String()
		default:
			return nil, apperr.BadRequest("the setting %q is not text, a number or yes/no", k)
		}
		if len(out[k]) > 2000 {
			return nil, apperr.BadRequest("the setting %q is too long", k)
		}
	}
	// the same check as when the page is saved
	if _, err := checkedSettings(m, out); err != nil {
		return nil, err
	}
	return out, nil
}

// wholeNumber is a JSON number that is a positive whole number.
func wholeNumber(v any) (int64, bool) {
	n, ok := v.(float64)
	if !ok || n <= 0 || n != float64(int64(n)) {
		return 0, false
	}
	return int64(n), true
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
// A view of way 2 has no tree from the server: its answer is the address
// of its frame (sdkremoteui.go) and the actions its script may call.
func (a *App) PluginView(ctx context.Context, plugin, view, lang, paramsJSON string) (*PluginView, error) {
	v, err := a.findView(ctx, plugin, view)
	if err != nil {
		return nil, err
	}
	if paramsJSON == "" {
		paramsJSON = "{}"
	}
	var obj map[string]any
	if len(paramsJSON) > 4<<10 || json.Unmarshal([]byte(paramsJSON), &obj) != nil || obj == nil {
		return nil, apperr.BadRequest("the parameters of a view are a JSON object of at most 4 KB")
	}
	switch v.Def.GetSlot() {
	case sdkplugins.SlotIsland:
		// a live block: the wiki takes its parameters from the page itself
		if paramsJSON, err = a.islandParams(ctx, plugin, view, lang, v.Def.GetPublic(), obj); err != nil {
			return nil, err
		}
	case sdkplugins.SlotEditor:
		// a block's own dialog: its settings, checked against its schema
		if paramsJSON, err = a.editorParams(plugin, view, obj); err != nil {
			return nil, err
		}
	default:
		if err := a.checkPlace(ctx, plugin, v.Def.GetSlot(), obj); err != nil {
			return nil, err
		}
	}
	out := &PluginView{Plugin: plugin, View: view, Slot: v.Def.GetSlot(), Title: v.Def.GetTitle().GetText(), Format: uitree.Format, Way: "blocks"}
	actions := a.viewActions(plugin, v.Def.GetSlot(), v.Def.GetPublic())
	if sdkplugins.HasScript(v.Def) {
		frame, err := a.remoteFrameURL(ctx, plugin, view, lang)
		if err != nil {
			return nil, err
		}
		out.Way, out.Frame, out.Actions = "remote", frame, actions
		if v.Def.GetWay() == pluginv1.UiContribution_WAY_FRAME {
			out.Way = "canvas" // way 3: the frame is shown, its script also draws
		}
		out.StartSeconds = limits.Value(a.Config.Get(), limits.SDKRemoteStartSeconds)
		return out, nil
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
	tree, used, err := a.checkTree(plugin, view, []byte(res.GetTreeJson()), actions)
	if err != nil {
		return nil, err
	}
	out.Tree, out.Actions = tree, used
	return out, nil
}

// PublicView reports whether a view of a usable plugin is for everyone,
// guests too (UiContribution.public).
func (a *App) PublicView(plugin, view string) bool {
	if a.Instance == nil || a.Instance.SDK == nil {
		return false
	}
	for _, x := range a.Instance.SDK.Views(plugin) {
		if x.Def.GetId() == view {
			return x.Def.GetPublic()
		}
	}
	return false
}

// findView finds a view of a usable plugin that the person of ctx may see.
func (a *App) findView(ctx context.Context, plugin, view string) (*sdkplugins.View, error) {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.NotFound("view")
	}
	for _, x := range a.Instance.SDK.Views(plugin) {
		if x.Def.GetId() == view && mayView(ctx, x) {
			return &x, nil
		}
	}
	return nil, apperr.NotFound("view")
}

// viewActions are the actions of the plugin a view at slot may name (the
// browser sends the values of a button or form as the body; parameters of
// the path come from its params); a public view (onlyPublic) only the
// public ones. A view at macro.editor may also end with the reserved
// ewiki.settings: the browser then hands the values to the wiki
// (CheckMacroSettings), the plugin is not called.
func (a *App) viewActions(plugin, slot string, onlyPublic bool) map[string]ViewAction {
	actions := map[string]ViewAction{}
	if slot == sdkplugins.SlotEditor {
		actions[sdkplugins.ActionSettings] = ViewAction{Method: "SETTINGS"}
	}
	for _, info := range a.Instance.SDK.List() {
		if info.ID != plugin {
			continue
		}
		for _, ac := range info.Actions {
			if onlyPublic && !ac.Public {
				continue // a public view calls only public actions, for every reader alike
			}
			// an action with parameters in its path is offered too: the
			// button or form names their values in its params, checked
			// when the tree is checked (uitree), and the browser fills them
			actions[ac.ID] = ViewAction{Method: ac.Method, Path: ac.Path, Files: ac.Files}
		}
	}
	return actions
}

// checkTree checks a tree of the plugin's view within the limits and
// returns it with the actions it names.
func (a *App) checkTree(plugin, view string, raw []byte, actions map[string]ViewAction) (*uitree.Node, map[string]ViewAction, error) {
	cfg := a.Config.Get()
	lim := uitree.Limits{Nodes: int(limits.Value(cfg, limits.SDKViewNodes)), Depth: uitree.DefaultLimits.Depth, Bytes: int(limits.Bytes(cfg, limits.SDKViewKB))}
	tree, err := uitree.Parse(raw, lim, actionsOf(actions))
	if err != nil {
		a.Log.Warn("SDK plugin: view refused", "plugin", plugin, "view", view, "err", err)
		return nil, nil, apperr.Busy("the view of the plugin cannot be shown: %s", err.Error())
	}
	used := map[string]ViewAction{}
	collectActions(tree, actions, used)
	renderMarkdownNodes(tree)
	return tree, used, nil
}

// renderMarkdownNodes gives each markdown node of a checked tree its HTML:
// the plugin's Markdown rendered and cleaned like the blocks of SDK plugins
// (sdkMacroPolicy), so the browser shows it without trusting the plugin.
func renderMarkdownNodes(tree *uitree.Node) {
	tree.Walk(func(n *uitree.Node) {
		if n.Kind != "markdown" {
			return
		}
		out, err := markdown.ToHTML(n.Source)
		if err != nil {
			out = "<p>" + html.EscapeString(n.Source) + "</p>"
		}
		n.HTML = sdkMacroPolicy().Sanitize(out)
	})
}

// actionsOf tells the check of a tree which actions it may name and the
// parameters of their paths.
func actionsOf(actions map[string]ViewAction) uitree.ActionOf {
	return func(id string) ([]string, []string, bool) {
		ac, ok := actions[id]
		if !ok {
			return nil, nil, false
		}
		return uitree.PathParams(ac.Path), ac.Files, true
	}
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
