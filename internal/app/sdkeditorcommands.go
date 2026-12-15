package app

import (
	"context"
	"encoding/json"
	"maps"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Editor commands of SDK plugins in the "/" menu (plan
// plan-sdk-editorbefehle-eigenschaftstypen.md, part 2). The person chooses
// a command in the editor and fills in its form; the wiki checks the form
// against the command's schema and asks the plugin with the person's call
// token what to insert:
//
//   - only a signed-in person, on a page they may edit (or a new page);
//   - at most commandRate commands a minute per person, commandTimeout each;
//   - the answer is Markdown (at most maxCommandMarkdown bytes) or a block
//     of the plugin itself or of the core, written as Markdown here; the
//     editor inserts it like typed text, and saving checks it like any
//     other content. Nothing is saved by the command itself.
const (
	commandTimeout     = 5 * time.Second
	commandRate        = 30
	maxCommandMarkdown = 64 << 10
	maxCommandParam    = 2000
)

// EditorCommandInfo is an editor command as the editor lists it.
type EditorCommandInfo struct {
	Plugin string               `json:"plugin"`
	Name   string               `json:"name"`
	Labels map[string]string    `json:"labels"`
	Params []content.MacroParam `json:"params"`
}

// EditorCommands lists the "/" commands of the usable SDK plugins.
func (a *App) EditorCommands() []EditorCommandInfo {
	out := []EditorCommandInfo{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out
	}
	for _, c := range a.Instance.SDK.EditorCommands() {
		out = append(out, EditorCommandInfo{Plugin: c.Plugin, Name: c.Def.GetName(), Labels: c.Def.GetLabel().GetText(),
			Params: schemaParams(c.Def.GetParams().GetJson())})
	}
	return out
}

// commandRateOf counts the commands of each person in the current minute.
var commandRateOf = &minuteRate{limit: commandRate, n: map[string]int{}}

// RunEditorCommand runs the command name of plugin for the person of ctx
// on element (0: a page not saved yet) and returns the Markdown to insert.
func (a *App) RunEditorCommand(ctx context.Context, plugin, name string, element int64, selection string, params map[string]string) (string, error) {
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return "", apperr.ErrUnauthorized
	}
	if a.Instance == nil || a.Instance.SDK == nil {
		return "", apperr.NotFound("command")
	}
	found := false
	raw := []byte("{}")
	for _, c := range a.Instance.SDK.EditorCommands() {
		if c.Plugin != plugin || c.Def.GetName() != name {
			continue
		}
		found = true
		if c.Params == nil {
			if len(params) > 0 {
				return "", apperr.BadRequest("this command has no form")
			}
			break
		}
		for k, v := range params {
			if len(k) > 64 || utf8.RuneCountInString(v) > maxCommandParam {
				return "", apperr.BadRequest("the form of the command is not valid")
			}
		}
		var err error
		if raw, err = paramsJSON(c.Def.GetParams().GetJson(), params); err != nil {
			return "", apperr.BadRequest("the form of the command is not valid: %s", err.Error())
		}
		var v any
		if json.Unmarshal(raw, &v) != nil || c.Params.Validate(v) != nil {
			return "", apperr.BadRequest("the form of the command is not valid")
		}
	}
	if !found {
		return "", apperr.NotFound("command")
	}
	if utf8.RuneCountInString(selection) > maxCommandParam*5 {
		return "", apperr.BadRequest("the selection is too long for a command")
	}
	if element > 0 {
		if err := a.Content.CanEditElement(ctx, element); err != nil {
			return "", err
		}
	}
	if !commandRateOf.allow(a.Site + "\x00" + strconv.FormatInt(p.UserID, 10)) {
		return "", apperr.TooMany("too many commands; try again in a minute")
	}
	req := &pluginv1.RunCommandRequest{Command: name, Selection: selection, ParamsJson: string(raw)}
	if element > 0 {
		req.Element = elementRef(element)
	}
	tctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: p.Language, Identity: p}
	res, err := a.Instance.SDK.RunCommand(tctx, plugin, req, call)
	if err != nil {
		a.Log.Info("SDK plugin: command did not answer", "plugin", plugin, "command", name, "err", err)
		return "", apperr.BadRequest("the extension did not answer the command; try again later")
	}
	return commandMarkdown(plugin, res, a.Content.Macros())
}

// commandMarkdown turns what a command inserts into Markdown: Markdown as
// it is (the editor reads it like typed text), a block of the plugin or of
// the core among the active macros with its parameters checked, or nothing.
func commandMarkdown(plugin string, res *pluginv1.EditorInsert, macros []content.MacroInfo) (string, error) {
	if res.GetNone() {
		return "", nil
	}
	if m := res.GetMacro(); m != nil {
		var info *content.MacroInfo
		// only a block of this plugin (by its own name) or of the core
		// (plan, part 2); a block of another extension is refused
		own := sdkplugins.MacroName(plugin, m.GetName())
		for _, x := range macros {
			if (x.Extension && x.Plugin == plugin && x.Name == own) || (!x.Extension && x.Name == m.GetName()) {
				info = &x
			}
		}
		if info == nil {
			return "", apperr.BadRequest("the extension answered with a block that is not offered")
		}
		var params map[string]any
		if p := m.GetParamsJson(); p != "" && json.Unmarshal([]byte(p), &params) != nil {
			return "", apperr.BadRequest("the extension answered with a block that is not valid")
		}
		attrs := map[string]string{}
		for k, v := range params {
			switch x := v.(type) {
			case string:
				attrs[k] = x
			case bool, float64:
				b, _ := json.Marshal(x)
				attrs[k] = string(b)
			default:
				return "", apperr.BadRequest("the extension answered with a block that is not valid")
			}
		}
		checked := attrs
		if info.Inline { // the label of an inline block is its parameter "text"
			checked = maps.Clone(attrs)
			delete(checked, "text")
		}
		if content.CheckMacroParams(info.Params, checked) != nil {
			return "", apperr.BadRequest("the extension answered with a block that is not valid")
		}
		md := content.MacroMarkdown(info.Name, attrs, m.GetBody(), info.HasBody, info.Inline)
		if len(md) > maxCommandMarkdown {
			return "", apperr.BadRequest("the extension answered with too much")
		}
		return md, nil
	}
	md := res.GetMarkdown()
	if len(md) > maxCommandMarkdown || !utf8.ValidString(md) {
		return "", apperr.BadRequest("the extension answered with too much")
	}
	return md, nil
}
