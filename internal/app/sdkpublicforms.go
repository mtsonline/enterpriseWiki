package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Public forms of SDK plugins as blocks of the pages (plan
// plan-sdk-oeffentliche-formulare-technik.md). The wiki draws the form
// itself from the plain fields of the manifest, so no HTML or code of the
// plugin reaches a reader; the browser sends only the page, the number of
// the block and the fields, and the wiki reads the block's settings from
// the page as the person may see it (PublicFormCall). The button stays
// disabled until the application has taken the form over: without
// JavaScript nothing is sent half-way.

// publicFormBlock is a public form of an SDK plugin as a block.
type publicFormBlock struct{ f sdkplugins.PublicForm }

func (x *publicFormBlock) Name() string { return sdkplugins.MacroName(x.f.Plugin, x.f.Def.GetName()) }

func (x *publicFormBlock) Labels() map[string]string { return x.f.Def.GetLabel().GetText() }

func (x *publicFormBlock) Description() map[string]string { return x.f.Def.GetDescription().GetText() }

func (x *publicFormBlock) HasBody() bool { return false }

// Group implements content.GroupedMacro.
func (x *publicFormBlock) Group() string { return "forms" }

// Params are the settings of the block (its schema), for the dialog.
func (x *publicFormBlock) Params() []content.MacroParam {
	return schemaParams(x.f.Def.GetSettings().GetJson())
}

// GuardInstances implements content.InstanceGuardedMacro: a setting that
// chooses an instance (the newsletter of a sign-up) needs the permission
// of whoever places the block.
func (x *publicFormBlock) GuardInstances(params map[string]string) []content.InstanceUse {
	return instanceUses(x.f.Def.GetSettings().GetJson(), params)
}

// Render draws the form. The HTML is the same for every reader.
func (x *publicFormBlock) Render(_ context.Context, mc content.MacroContext) (string, error) {
	settings, err := x.settings(mc.Params)
	if err != nil {
		return "", err
	}
	// the texts of this block (settings marked x-ewiki-show), plain text
	shown := map[string]string{}
	var linkNote *sdkplugins.FormNote
	for i, n := range x.f.Notes {
		v := note(settings, n)
		if v == "" {
			continue
		}
		key := n.Show
		if n.Show == "label" {
			key = "label:" + n.Field
		}
		shown[key] = v
		if n.Show == "link" {
			linkNote = &x.f.Notes[i]
		}
	}
	lang := mc.Lang
	text := func(m map[string]string) string {
		if s := m[lang]; s != "" {
			return s
		}
		return m["en"]
	}
	esc := html.EscapeString
	id := fmt.Sprintf("ewpf-%d-%d", mc.ElementID, mc.Index)
	var b strings.Builder
	fmt.Fprintf(&b, `<section class="ew-public-form" aria-labelledby="%s-t"><h2 class="ew-public-form-title" id="%s-t">%s</h2>`,
		id, id, esc(text(x.f.Def.GetLabel().GetText())))
	if d := text(x.f.Def.GetDescription().GetText()); d != "" {
		fmt.Fprintf(&b, `<p class="ew-public-form-intro">%s</p>`, esc(d))
	}
	if v := shown["intro"]; v != "" {
		fmt.Fprintf(&b, `<p class="ew-public-form-intro">%s</p>`, esc(v))
	}
	fmt.Fprintf(&b, `<form class="ew-public-form-form" data-public-form="%s" data-element="%d" data-index="%d">`,
		esc(x.f.Plugin+"/"+x.f.Def.GetName()), mc.ElementID, mc.Index)
	required := map[string]string{"en": "(required)", "de": "(Pflichtfeld)"}
	for _, f := range x.f.Field {
		fid := id + "-" + f.Name
		help := text(f.Help)
		described := ""
		if help != "" {
			described = fmt.Sprintf(` aria-describedby="%s-h"`, fid)
		}
		label := esc(text(f.Labels))
		if v := shown["label:"+f.Name]; v != "" {
			label = esc(v)
		}
		if f.Required {
			label += ` <span class="ew-public-form-required">` + esc(text(required)) + `</span>`
		}
		switch f.Kind {
		case "bool":
			req := ""
			if f.Required {
				req = " required"
			}
			fmt.Fprintf(&b, `<p class="ew-public-form-field ew-public-form-check"><input type="checkbox" id="%s" name="%s"%s%s><label for="%s">%s</label></p>`,
				fid, esc(f.Name), req, described, fid, label)
		default:
			typ, auto := "text", ""
			if f.Kind == "email" {
				typ, auto = "email", ` autocomplete="email"`
			}
			req := ""
			if f.Required {
				req = " required"
			}
			fmt.Fprintf(&b, `<p class="ew-public-form-field"><label for="%s">%s</label><input class="ew-input" type="%s" id="%s" name="%s" maxlength="%d"%s%s%s></p>`,
				fid, label, typ, fid, esc(f.Name), f.Max, auto, req, described)
		}
		if help != "" {
			fmt.Fprintf(&b, `<p class="ew-help" id="%s-h">%s</p>`, fid, esc(help))
		}
	}
	if v := shown["notice"]; v != "" {
		fmt.Fprintf(&b, `<p class="ew-public-form-notice">%s</p>`, esc(v))
	}
	if linkNote != nil {
		fmt.Fprintf(&b, `<p class="ew-public-form-notice"><a href="%s">%s</a></p>`, esc(shown["link"]), esc(text(linkNote.Labels)))
	}
	loading := map[string]string{"en": "Loading …", "de": "Wird geladen …"}
	fmt.Fprintf(&b, `<p class="ew-public-form-action"><button type="submit" class="ew-btn ew-btn--primary" disabled>%s</button></p>`,
		esc(text(x.f.Def.GetSubmit().GetText())))
	fmt.Fprintf(&b, `<p class="ew-public-form-status" role="status">%s</p></form></section>`, esc(text(loading)))
	return b.String(), nil
}

// settings checks the text settings of the block against its schema and
// returns them typed.
func (x *publicFormBlock) settings(text map[string]string) (map[string]any, error) {
	own := map[string]string{}
	for k, v := range text {
		if k != content.OptionsParam {
			own[k] = v
		}
	}
	raw, err := paramsJSON(x.f.Def.GetSettings().GetJson(), own)
	if err != nil {
		return nil, apperr.BadRequest("the settings of this block are not valid: %s", err.Error())
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v map[string]any
	if dec.Decode(&v) != nil || x.f.Settings == nil || x.f.Settings.Validate(anyOf(raw)) != nil {
		return nil, apperr.BadRequest("the settings of this block are not valid")
	}
	for _, n := range x.f.Notes {
		if link, _ := v[n.Setting].(string); n.Show == "link" && link != "" && !noteLinkOK(link) {
			return nil, apperr.BadRequest("the link of this block must start with https:// or with / (a page of the wiki)")
		}
	}
	return v, nil
}

// noteLinkOK: a link shown with a public form leads to an https address
// or to a path of the wiki, never to a script or another scheme.
func noteLinkOK(s string) bool {
	if strings.HasPrefix(s, "/") {
		return !strings.HasPrefix(s, "//") && !strings.HasPrefix(s, "/\\")
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

// note is the shown value of a setting (x-ewiki-show), "" when it is
// empty or not a text.
func note(settings map[string]any, n sdkplugins.FormNote) string {
	v, _ := settings[n.Setting].(string)
	return strings.TrimSpace(v)
}

// anyOf decodes JSON for a schema check (numbers as the validator takes them).
func anyOf(raw []byte) any {
	var v any
	_ = json.Unmarshal(raw, &v)
	return v
}

// PublicFormCall is what the wiki sends to the public action of a form:
// the path with the settings filled in, and the body.
type PublicFormCall struct {
	Plugin string
	Form   sdkplugins.PublicForm
	Path   string
	Body   []byte
	// Done is the text the person sees after sending, in their language.
	Done string
	// Page is the page of the block, as the person saw it (for the plugin's
	// proof of where someone signed up).
	Page *pluginv1.FormPage
}

// PublicFormCall prepares sending a public form: the block number index of
// the page id must be this form (read as the caller may see the page, so a
// page they may not see is not found), its settings must fit the schema,
// and the fields the schema of the form's fields (e-mail addresses are
// checked strictly). The settings fill the path parameters of the action
// and go into the body with the fields: {"settings", "fields"}.
func (a *App) PublicFormCall(ctx context.Context, plugin, form string, id int64, index int, lang string, fields map[string]any) (*PublicFormCall, error) {
	if a.Instance == nil || a.Instance.SDK == nil || index < 1 || index > 200 {
		return nil, apperr.NotFound("form")
	}
	var f *sdkplugins.PublicForm
	for _, pf := range a.Instance.SDK.PublicForms() {
		if pf.Plugin == plugin && pf.Def.GetName() == form {
			f = &pf
			break
		}
	}
	if f == nil || f.Action == nil {
		return nil, apperr.NotFound("form")
	}
	found, err := a.Content.MacroAt(ctx, id, index, lang)
	if err != nil {
		return nil, err
	}
	block := &publicFormBlock{f: *f}
	if found.Name != block.Name() {
		return nil, apperr.NotFound("form")
	}
	settings, err := block.settings(found.Params)
	if err != nil {
		return nil, err
	}
	if err := checkFormFields(*f, fields); err != nil {
		return nil, err
	}
	path, err := fillPath(f.Action.GetPath(), settings)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{"settings": settings, "fields": fields})
	if err != nil {
		return nil, err
	}
	done := f.Def.GetDone().GetText()[lang]
	if done == "" {
		done = f.Def.GetDone().GetText()["en"]
	}
	page := &pluginv1.FormPage{Id: strconv.FormatInt(id, 10), Title: found.Title, Path: found.URL}
	return &PublicFormCall{Plugin: plugin, Form: *f, Path: path, Body: body, Done: done, Page: page}, nil
}

// checkFormFields checks what a person typed: the schema of the fields
// (known fields, types, lengths, required ones), single lines of text
// without control characters, and e-mail addresses as a plain address
// (the schema check does not assert formats).
func checkFormFields(f sdkplugins.PublicForm, fields map[string]any) error {
	invalid := apperr.BadRequest("the form is not filled in correctly")
	raw, err := json.Marshal(fields)
	if err != nil || f.Fields == nil || f.Fields.Validate(anyOf(raw)) != nil {
		return invalid
	}
	for _, d := range f.Field {
		s, ok := fields[d.Name].(string)
		if !ok {
			continue
		}
		if !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return invalid
		}
		if d.Kind == "email" && s != "" {
			addr, err := mail.ParseAddress(s)
			if err != nil || addr.Name != "" || addr.Address != s {
				return invalid
			}
		}
	}
	return nil
}

// fillPath puts the settings into the parameters of an action's path
// ({name} segments); each value becomes exactly one segment.
func fillPath(path string, settings map[string]any) (string, error) {
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if !strings.HasPrefix(seg, "{") || !strings.HasSuffix(seg, "}") {
			continue
		}
		var v string
		switch t := settings[strings.TrimSuffix(strings.TrimPrefix(seg, "{"), "}")].(type) {
		case string:
			v = t
		case json.Number:
			v = t.String()
		case bool:
			v = strconv.FormatBool(t)
		}
		// the path reaches the plugin as it is (like a path value of the
		// router): a value is one segment, never a step elsewhere
		if v == "" || v == "." || v == ".." || strings.ContainsAny(v, "/?#%\\") {
			return "", apperr.BadRequest("the settings of this block are not valid")
		}
		segs[i] = v
	}
	return strings.Join(segs, "/"), nil
}
