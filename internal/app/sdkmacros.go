package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/microcosm-cc/bluemonday"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Macros of SDK plugins in pages (plan-sdk-content.md, step 1). A plugin is
// a confined, untrusted process, so:
//   - its parameters are checked against the schema of its manifest before
//     it sees them;
//   - it renders without a person (no principal, no call token): the HTML
//     is the same for every reader and may be kept, and nothing made with
//     the rights of one person reaches another;
//   - its answer is cleaned by sdkMacroPolicy (no scripts, no styles, no
//     forms, no pictures from other sites) and limited in size and time;
//   - when it fails or is too slow, the page shows a note instead.

// sdkMacroSource lists the macros of the usable SDK plugins (content.MacroSource).
type sdkMacroSource struct{ a *App }

func (s sdkMacroSource) list() []content.SourcedMacro {
	if s.a.Instance == nil || s.a.Instance.SDK == nil {
		return nil
	}
	var out []content.SourcedMacro
	for _, m := range s.a.Instance.SDK.Macros() {
		out = append(out, content.SourcedMacro{Plugin: m.Plugin, Macro: &sdkMacro{a: s.a, m: m}})
	}
	// every public form is a block the wiki draws (sdkpublicforms.go)
	for _, f := range s.a.Instance.SDK.PublicForms() {
		out = append(out, content.SourcedMacro{Plugin: f.Plugin, Macro: &publicFormBlock{f: f}})
	}
	// every source kind is a block "list from a source" (sdksources.go)
	for _, k := range s.a.Instance.SDK.SourceKinds() {
		out = append(out, content.SourcedMacro{Plugin: k.Plugin, Macro: &sourceBlock{a: s.a, k: k}})
	}
	return out
}

// SourceMacro implements content.MacroSource.
func (s sdkMacroSource) SourceMacro(name string) (content.SourcedMacro, bool) {
	for _, sm := range s.list() {
		if sm.Macro.Name() == name {
			return sm, true
		}
	}
	return content.SourcedMacro{}, false
}

// SourceMacros implements content.MacroSource.
func (s sdkMacroSource) SourceMacros() []content.SourcedMacro { return s.list() }

// OffMacro implements content.OffMacroSource.
func (s sdkMacroSource) OffMacro(name string) bool {
	return s.a.Instance != nil && s.a.Instance.SDK.OffBlock(name)
}

// instanceUses are the instances the settings of a block choose (settings
// with x-ewiki-instance in its schema).
func instanceUses(schema string, params map[string]string) []content.InstanceUse {
	var out []content.InstanceUse
	for _, is := range sdkplugins.InstanceSettingsOf(schema) {
		v, ok := params[is.Name]
		if !ok || v == "" {
			continue
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			id = 0 // no number of a page: refused when the page is saved
		}
		out = append(out, content.InstanceUse{ElementID: id, Type: is.Type, Permission: is.Permission})
	}
	return out
}

// GuardInstances implements content.InstanceGuardedMacro.
func (x *sdkMacro) GuardInstances(params map[string]string) []content.InstanceUse {
	return instanceUses(x.m.Def.GetParams().GetJson(), params)
}

// sdkMacro is a macro of an SDK plugin as the pages see it.
type sdkMacro struct {
	a *App
	m sdkplugins.Macro
}

func (x *sdkMacro) Name() string { return sdkplugins.MacroName(x.m.Plugin, x.m.Def.GetName()) }

func (x *sdkMacro) Labels() map[string]string { return x.m.Def.GetLabel().GetText() }

func (x *sdkMacro) Description() map[string]string { return x.m.Def.GetDescription().GetText() }

func (x *sdkMacro) HasBody() bool { return false }

// Inline implements content.InlineMacro.
func (x *sdkMacro) Inline() bool { return x.m.Def.GetInline() }

// Group implements content.GroupedMacro.
func (x *sdkMacro) Group() string {
	if slices.Contains(content.MacroGroups, x.m.Def.GetGroup()) {
		return x.m.Def.GetGroup()
	}
	return "other"
}

// Params are the parameters of the macro's schema, for the dialog of the
// editor (in the order of the schema).
func (x *sdkMacro) Params() []content.MacroParam {
	return schemaParams(x.m.Def.GetParams().GetJson())
}

// schemaProp is what the dialog needs of a property of the schema.
type schemaProp struct {
	Type     string `json:"type"`
	Instance *struct {
		Type       string `json:"type"`
		Permission string `json:"permission"`
	} `json:"x-ewiki-instance"`
	Title   string   `json:"title"`
	Format  string   `json:"format"`
	Enum    []string `json:"enum"`
	Default any      `json:"default"`
	I18n    map[string]struct {
		Title string `json:"title"`
	} `json:"x-ewiki-i18n"`
}

// schemaParams turns the properties of a JSON schema (object) into the
// parameters of a macro dialog, in their order in the schema.
func schemaParams(schema string) []content.MacroParam {
	var top struct {
		Properties json.RawMessage `json:"properties"`
		Required   []string        `json:"required"`
	}
	if strings.TrimSpace(schema) == "" || json.Unmarshal([]byte(schema), &top) != nil || len(top.Properties) == 0 {
		return []content.MacroParam{}
	}
	dec := json.NewDecoder(bytes.NewReader(top.Properties))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return []content.MacroParam{}
	}
	out := []content.MacroParam{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			break
		}
		name, _ := t.(string)
		var p schemaProp
		if dec.Decode(&p) != nil || name == "" || name == content.OptionsParam {
			continue
		}
		labels := map[string]string{"en": cmpOr(p.Title, name)}
		for lang, tr := range p.I18n {
			if tr.Title != "" {
				labels[lang] = tr.Title
			}
		}
		mp := content.MacroParam{Name: name, Labels: labels, Type: "text", Required: slices.Contains(top.Required, name)}
		switch {
		case p.Instance != nil:
			// the number of a page of a type, chosen from a list
			mp.Type, mp.Instance = "instance", &content.ParamInstance{Type: p.Instance.Type, Permission: p.Instance.Permission}
		case len(p.Enum) > 0:
			mp.Type, mp.Options = "select", p.Enum
		case p.Type == "boolean":
			mp.Type = "bool"
		case p.Type == "integer" || p.Type == "number":
			mp.Type = "number"
		case p.Format == "date":
			mp.Type = "date"
		case p.Format == "uri":
			mp.Type = "url"
		case p.Format == "markdown":
			// written with the editor of the wiki (a field of an element
			// type, a block, an option …); the plugin gets the Markdown
			mp.Type = "markdown"
		case p.Format == "password":
			mp.Type = "password"
		}
		if p.Default != nil {
			mp.Default = fmt.Sprint(p.Default)
		}
		out = append(out, mp)
	}
	return out
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// paramsJSON turns the parameters of a page (text) into the JSON the
// schema checks: numbers and yes/no where the schema says so.
func paramsJSON(schema string, params map[string]string) ([]byte, error) {
	types := map[string]string{}
	for _, p := range schemaParams(schema) {
		types[p.Name] = p.Type
	}
	// an instance is a number where the schema says integer
	var props struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	_ = json.Unmarshal([]byte(schema), &props)
	obj := map[string]any{}
	for k, v := range params {
		if k == content.OptionsParam {
			continue // the options of every block, handled by the core
		}
		switch types[k] {
		case "bool":
			obj[k] = v == "true" || v == "yes" || v == "1"
		case "number":
			n, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return nil, fmt.Errorf("%s: not a number", k)
			}
			obj[k] = n
		case "instance":
			if props.Properties[k].Type != "integer" {
				obj[k] = v
				break
			}
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%s: not the number of a page", k)
			}
			obj[k] = n
		default:
			obj[k] = v
		}
	}
	return json.Marshal(obj)
}

// errMacroUnavailable is what readers see for a block that cannot be shown
// now (the reason is in the log, not on the page).
var errMacroUnavailable = apperr.BadRequest("this block is not available right now")

func (x *sdkMacro) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	render := func(ctx context.Context, req *pluginv1.RenderMacroRequest) (*pluginv1.RenderMacroResponse, error) {
		return x.a.Instance.SDK.RenderMacro(ctx, x.m.Plugin, req)
	}
	out, err := renderSDKMacro(ctx, x.m, mc, x.a.Config.Get(), x.a.Site, render, x.a.Log)
	view, live := x.island()
	if err != nil || !live {
		return out, err
	}
	// a live block: the wiki (never the plugin: its HTML is cleaned of such
	// attributes) marks where the browser draws the view of the block; the
	// HTML stays for print, search and without JavaScript. A public view is
	// drawn for guests too.
	public := ""
	if view.Def.GetPublic() {
		public = ` data-public="1"`
	}
	return `<div class="ew-island" data-island="` + html.EscapeString(x.m.Plugin+"/"+x.m.Def.GetIsland()) + `" data-element="` + strconv.FormatInt(mc.ElementID, 10) + `"` + public + `>` + out + `</div>`, nil
}

// Editor implements content.EditorMacro: the plugin's own dialog, when its
// place is granted.
func (x *sdkMacro) Editor() string {
	if x.m.Def.GetEditor() == "" {
		return ""
	}
	for _, v := range x.a.Instance.SDK.Views(x.m.Plugin) {
		if v.Def.GetId() == x.m.Def.GetEditor() && v.Def.GetSlot() == sdkplugins.SlotEditor {
			return x.m.Plugin + "/" + v.Def.GetId()
		}
	}
	return ""
}

// island is the view of a live block, if the block is live and its view
// may be shown (the grant ui.slot:macro.island confirmed: Manager.Views
// lists it only then).
func (x *sdkMacro) island() (sdkplugins.View, bool) {
	if x.m.Def.GetRendering() != pluginv1.MacroDef_RENDERING_LIVE {
		return sdkplugins.View{}, false
	}
	for _, v := range x.a.Instance.SDK.Views(x.m.Plugin) {
		if v.Def.GetId() == x.m.Def.GetIsland() && v.Def.GetSlot() == sdkplugins.SlotIsland {
			return v, true
		}
	}
	return sdkplugins.View{}, false
}

// macroRenderer asks a plugin to render a block (Manager.RenderMacro).
type macroRenderer func(ctx context.Context, req *pluginv1.RenderMacroRequest) (*pluginv1.RenderMacroResponse, error)

// renderSDKMacro renders a block of the SDK plugin of m on a page of site:
// the settings checked, the plugin asked without a person within the time
// limit, its HTML limited in size, cleaned and kept.
func renderSDKMacro(ctx context.Context, m sdkplugins.Macro, mc content.MacroContext, cfg *config.Config, site string, render macroRenderer, log *slog.Logger) (string, error) {
	name := sdkplugins.MacroName(m.Plugin, m.Def.GetName())
	raw, err := paramsJSON(m.Def.GetParams().GetJson(), mc.Params)
	if err != nil {
		return "", apperr.BadRequest("the settings of this block are not valid: %s", err.Error())
	}
	if m.Params != nil {
		var v any
		if json.Unmarshal(raw, &v) != nil || m.Params.Validate(v) != nil {
			return "", apperr.BadRequest("the settings of this block are not valid")
		}
	} else if string(raw) != "{}" {
		return "", apperr.BadRequest("this block has no settings")
	}
	sum := sha256.Sum256(raw)
	key := strings.Join([]string{site, name, m.Version, strconv.FormatInt(mc.ElementID, 10), mc.Lang, hex.EncodeToString(sum[:])}, "\x00")
	if html, ok := macroCache.get(key); ok {
		return html, nil
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(limits.Value(cfg, limits.SDKMacroSeconds))*time.Second)
	defer cancel()
	deadline, _ := tctx.Deadline()
	res, err := render(tctx, &pluginv1.RenderMacroRequest{
		// no principal and no call token: the same HTML for every reader
		Context: &pluginv1.CallContext{Site: site, Language: mc.Lang, Deadline: timestamppb.New(deadline)},
		Name:    m.Def.GetName(), ParamsJson: string(raw),
		Element: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(mc.ElementID, 10)},
	})
	if err != nil {
		log.Warn("SDK plugin: block not rendered", "plugin", m.Plugin, "block", name, "err", err)
		return "", errMacroUnavailable
	}
	if len(res.GetHtml()) > int(limits.Bytes(cfg, limits.SDKMacroKB)) {
		log.Warn("SDK plugin: block too large", "plugin", m.Plugin, "block", name, "bytes", len(res.GetHtml()))
		return "", errMacroUnavailable
	}
	html := sdkMacroPolicy().Sanitize(res.GetHtml())
	ttl := time.Duration(limits.Value(cfg, limits.SDKMacroCache)) * time.Second
	if a := time.Duration(res.GetMaxAgeSeconds()) * time.Second; a > 0 && a < ttl {
		ttl = a
	}
	macroCache.put(key, html, ttl)
	return html, nil
}

// sdkMacroPolicy cleans the HTML of SDK plugins: the rich text of pages,
// links with noreferrer, pictures only from this wiki; no scripts, styles,
// forms, frames, ids or blocks of the core (data-macro).
var sdkMacroPolicy = sync.OnceValue(func() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowStandardURLs()
	p.AllowElements("p", "br", "hr", "span", "div", "section", "h2", "h3", "h4", "h5", "h6", "strong", "em", "b", "i", "u", "s", "mark",
		"small", "sub", "sup", "code", "pre", "blockquote", "ul", "ol", "li", "dl", "dt", "dd", "table", "caption", "thead", "tbody",
		"tfoot", "tr", "th", "td", "figure", "figcaption", "time", "abbr", "details", "summary")
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^[A-Za-z0-9 _-]{0,200}$`)).Globally()
	p.AllowAttrs("lang").Matching(regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)).Globally()
	p.AllowAttrs("scope").Matching(regexp.MustCompile(`^(row|col|rowgroup|colgroup)$`)).OnElements("th")
	p.AllowAttrs("colspan", "rowspan").Matching(regexp.MustCompile(`^[0-9]{1,3}$`)).OnElements("td", "th")
	p.AllowAttrs("datetime").Matching(regexp.MustCompile(`^[0-9T:+.Z-]{4,35}$`)).OnElements("time")
	p.AllowAttrs("title").OnElements("abbr")
	p.AllowAttrs("href").OnElements("a")
	p.AllowElements("a")
	p.RequireNoReferrerOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	// pictures of this wiki only: an address of another site would tell it
	// who reads the page
	p.AllowAttrs("src").Matching(regexp.MustCompile(`^/api/v1/(files/[A-Fa-f0-9]{64}|media/[0-9]{1,18}/view)$`)).OnElements("img")
	p.AllowAttrs("alt", "width", "height").OnElements("img")
	p.AllowElements("img")
	return p
})

// macroCache keeps rendered blocks of SDK plugins for a while (per node,
// bounded; a restart only means they are asked again).
var macroCache = &renderedCache{m: map[string]cachedHTML{}}

const macroCacheMax = 5000

type cachedHTML struct {
	html  string
	until time.Time
}

type renderedCache struct {
	mu sync.Mutex
	m  map[string]cachedHTML
}

func (c *renderedCache) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || time.Now().After(e.until) {
		return "", false
	}
	return e.html, true
}

func (c *renderedCache) put(key, html string, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= macroCacheMax {
		clear(c.m) // bounded: start over rather than grow
	}
	c.m[key] = cachedHTML{html, time.Now().Add(ttl)}
}
