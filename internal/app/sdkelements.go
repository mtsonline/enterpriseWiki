package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Element types of SDK plugins (plan-sdk-content.md, step 2, way 1). A
// type builds on core.html: its body is that of a page (format, source)
// with the fields of the plugin's schema (fields) and what the plugin
// rendered when it was saved (rendered: html and text, written only by
// the host). Saving asks the plugin to check the element and to render it,
// without a person and within the limits of blocks; the HTML is cleaned
// like that of blocks and stored with the version. Reading never asks the
// plugin: a page stays readable while the plugin is stopped. Saving needs
// the plugin running when it checks or renders, and says so otherwise.

// maxRenderedText bounds the plain text a plugin gives for the search.
const maxRenderedText = 64 << 10

// errTypeUnavailable: the plugin of the type cannot check or render now.
var errTypeUnavailable = apperr.BadRequest("the plugin of this element type is not running; the element cannot be saved now")

// sdkTypeSource gives the element types of the usable SDK plugins.
type sdkTypeSource struct{ a *App }

func (s sdkTypeSource) list() []content.SourcedType {
	var out []content.SourcedType
	for _, et := range s.a.Instance.SDK.ElementTypes() {
		out = append(out, content.SourcedType{Plugin: et.Plugin, Type: &sdkElementType{a: s.a, et: et}, Extends: et.Def.GetExtends(),
			Fields: schemaParams(et.Def.GetBody().GetJson())})
	}
	return out
}

// SourceType implements content.TypeSource.
func (s sdkTypeSource) SourceType(id string) (content.SourcedType, bool) {
	for _, st := range s.list() {
		if st.Type.TypeID() == id {
			return st, true
		}
	}
	return content.SourcedType{}, false
}

// SourceTypes implements content.TypeSource.
func (s sdkTypeSource) SourceTypes() []content.SourcedType { return s.list() }

// sdkElementType is an element type of an SDK plugin.
type sdkElementType struct {
	a  *App
	et sdkplugins.ElementType
}

// sdkBody is the body of an element of an SDK type.
type sdkBody struct {
	Format   string          `json:"format"`
	Source   string          `json:"source"`
	Fields   json.RawMessage `json:"fields,omitempty"`
	Rendered *rendered       `json:"rendered,omitempty"`
}

type rendered struct {
	HTML string `json:"html"`
	Text string `json:"text"`
	// Data: values of the plugin's element_data for this version, by kind
	// (RenderElementResponse.data), written with the version
	Data map[string]json.RawMessage `json:"data,omitempty"`
}

// maxRenderedData is the most values one rendering gives.
const maxRenderedData = 20

func decodeSDKBody(raw json.RawMessage) (sdkBody, error) {
	var b sdkBody
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, fmt.Errorf("body must be {\"format\", \"source\", \"fields\"}: %w", err)
	}
	return b, nil
}

// forPlugin is the body as the plugin checks and renders it, without what
// was rendered before.
func (b sdkBody) forPlugin() ([]byte, error) {
	return json.Marshal(struct {
		Format string          `json:"format"`
		Source string          `json:"source"`
		Fields json.RawMessage `json:"fields"`
	}{b.Format, b.Source, b.Fields})
}

// base is the type of the core it builds on (core.html).
func (x *sdkElementType) base() (content.ElementType, error) {
	t := x.a.Content.Type(sdkplugins.ExtendsHTML)
	if t == nil {
		return nil, apperr.BadRequest("the type %s is not available", sdkplugins.ExtendsHTML)
	}
	return t, nil
}

// page is the part of the body that is a page of core.html.
func (b sdkBody) page() json.RawMessage {
	raw, _ := json.Marshal(struct {
		Format string `json:"format"`
		Source string `json:"source"`
	}{b.Format, b.Source})
	return raw
}

// OwnFields implements content.FieldOwner: the fields of a body ({} for a
// body without any or one that cannot be read).
func (x *sdkElementType) OwnFields(raw json.RawMessage) (string, json.RawMessage) {
	b, err := decodeSDKBody(raw)
	if err != nil || len(b.Fields) == 0 || string(b.Fields) == "null" {
		return x.et.Plugin, json.RawMessage("{}")
	}
	return x.et.Plugin, b.Fields
}

// TypeID implements content.ElementType.
func (x *sdkElementType) TypeID() string { return x.et.Def.GetType() }

// Labels implements content.ElementType.
func (x *sdkElementType) Labels() map[string]string { return x.et.Def.GetLabel().GetText() }

// EmptyBody implements content.ElementType.
func (x *sdkElementType) EmptyBody() json.RawMessage {
	return json.RawMessage(`{"format":"markdown","source":"","fields":{}}`)
}

// fields types the values (strings from the form become numbers and
// yes/no where the schema says so; values from the API stay) and checks
// them against the schema.
func (x *sdkElementType) fields(raw json.RawMessage) (json.RawMessage, error) {
	obj := map[string]any{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, apperr.BadRequest("fields: an object of values")
		}
	}
	types := map[string]string{}
	for _, p := range schemaParams(x.et.Def.GetBody().GetJson()) {
		types[p.Name] = p.Type
	}
	for k, v := range obj {
		s, ok := v.(string)
		if !ok {
			continue
		}
		switch {
		case s == "":
			delete(obj, k) // a field left empty
		case types[k] == "bool":
			obj[k] = s == "true"
		case types[k] == "number":
			n, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return nil, apperr.BadRequest("field %s: not a number", k)
			}
			obj[k] = n
		}
	}
	if x.et.Fields != nil {
		var v any
		b, _ := json.Marshal(obj)
		if json.Unmarshal(b, &v) != nil || x.et.Fields.Validate(v) != nil {
			return nil, apperr.BadRequest("the fields of this element are not valid")
		}
	}
	return json.Marshal(obj)
}

// Normalize implements content.ElementType: the page as core.html stores
// it, the fields typed and checked; what was rendered stays (it is written
// by Prepare, which runs before, and cleaned again when shown).
func (x *sdkElementType) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	b, err := decodeSDKBody(raw)
	if err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	t, err := x.base()
	if err != nil {
		return nil, err
	}
	page, err := t.Normalize(b.page())
	if err != nil {
		return nil, err
	}
	var p struct{ Format, Source string }
	if err := json.Unmarshal(page, &p); err != nil {
		return nil, err
	}
	b.Format, b.Source = p.Format, p.Source
	if b.Fields, err = x.fields(b.Fields); err != nil {
		return nil, err
	}
	return json.Marshal(b)
}

// PrepareElement implements content.ElementPreparer: before saving, the
// plugin checks the element (with its number, empty for a new one) and
// renders it (each if its manifest says so), without a person and within
// the limits of blocks. What a client sent as rendered is always replaced.
func (x *sdkElementType) PrepareElement(ctx context.Context, _ *content.Service, elementID, _ int64, lang, _ string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := decodeSDKBody(raw)
	if err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	b.Rendered = nil
	if b.Fields, err = x.fields(b.Fields); err != nil {
		return nil, err
	}
	def := x.et.Def
	if !def.GetValidate() && !def.GetRender() {
		return json.Marshal(b)
	}
	cfg := x.a.Config.Get()
	tctx, cancel := context.WithTimeout(ctx, time.Duration(limits.Value(cfg, limits.SDKMacroSeconds))*time.Second)
	defer cancel()
	deadline, _ := tctx.Deadline()
	// no principal and no call token: the same result for every reader
	cc := &pluginv1.CallContext{Site: x.a.Site, Language: lang, Deadline: timestamppb.New(deadline)}
	whole, err := b.forPlugin()
	if err != nil {
		return nil, err
	}
	if def.GetValidate() {
		if err := x.validate(tctx, cc, elementID, whole); err != nil {
			return nil, err
		}
	}
	if def.GetRender() {
		res, err := x.a.Instance.SDK.RenderElement(tctx, x.et.Plugin, &pluginv1.RenderElementRequest{Context: cc, Type: def.GetType(), BodyJson: string(whole), Language: lang})
		if err != nil {
			x.a.Log.Warn("SDK plugin: element not rendered", "plugin", x.et.Plugin, "type", def.GetType(), "err", err)
			return nil, errTypeUnavailable
		}
		if len(res.GetHtml()) > int(limits.Bytes(cfg, limits.SDKMacroKB)) {
			return nil, apperr.BadRequest("the plugin rendered more than the limit %s allows", limits.SDKMacroKB)
		}
		b.Rendered = &rendered{HTML: sdkMacroPolicy().Sanitize(res.GetHtml()), Text: clip(res.GetText(), maxRenderedText)}
		if b.Rendered.Data, err = x.renderedData(res.GetData()); err != nil {
			return nil, err
		}
	}
	return json.Marshal(b)
}

// validate asks the plugin to check an element (elementID 0 for a new
// one); its problems refuse the save with up to ten of their messages.
func (x *sdkElementType) validate(ctx context.Context, cc *pluginv1.CallContext, elementID int64, whole []byte) error {
	req := &pluginv1.ValidateElementRequest{Context: cc, Type: x.et.Def.GetType(), BodyJson: string(whole)}
	if elementID > 0 {
		req.Element = &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(elementID, 10)}
	}
	res, err := x.a.Instance.SDK.ValidateElement(ctx, x.et.Plugin, req)
	if err != nil {
		x.a.Log.Warn("SDK plugin: element not checked", "plugin", x.et.Plugin, "type", x.et.Def.GetType(), "err", err)
		return errTypeUnavailable
	}
	if problems := res.GetProblems(); len(problems) > 0 {
		msgs := make([]string, 0, len(problems))
		for _, p := range problems[:min(len(problems), 10)] {
			m := clip(p.GetMessage(), 200)
			if f := clip(p.GetField(), 64); f != "" {
				m = f + ": " + m
			}
			msgs = append(msgs, m)
		}
		return apperr.BadRequest("the element is not valid: %s", strings.Join(msgs, "; "))
	}
	return nil
}

// CheckRestore implements content.RestoreChecker: an old version becomes
// the content again only if the plugin accepts it for this element, as a
// save would be (a plugin may keep an element as it is, for example a
// sent newsletter issue).
func (x *sdkElementType) CheckRestore(ctx context.Context, el *content.Element, lang string, raw json.RawMessage) error {
	if !x.et.Def.GetValidate() {
		return nil
	}
	b, err := decodeSDKBody(raw)
	if err != nil {
		return apperr.BadRequest("%s", err.Error())
	}
	whole, err := b.forPlugin()
	if err != nil {
		return err
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(limits.Value(x.a.Config.Get(), limits.SDKMacroSeconds))*time.Second)
	defer cancel()
	deadline, _ := tctx.Deadline()
	cc := &pluginv1.CallContext{Site: x.a.Site, Language: lang, Deadline: timestamppb.New(deadline)}
	return x.validate(tctx, cc, el.ID, whole)
}

// renderedData checks the values a rendering gives: keys of the plugin's
// element_data, each once, each value matching its schema; a value that
// does not match refuses the save, so nothing is kept half.
func (x *sdkElementType) renderedData(entries []*pluginv1.ElementDataEntry) (map[string]json.RawMessage, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	if len(entries) > maxRenderedData {
		return nil, apperr.BadRequest("the plugin gave more than %d values", maxRenderedData)
	}
	out := map[string]json.RawMessage{}
	for _, d := range entries {
		kind := x.et.Plugin + "." + d.GetKey()
		if _, ok := out[kind]; ok {
			return nil, apperr.BadRequest("the plugin gave the value %s twice", d.GetKey())
		}
		if err := x.a.Content.CheckPluginValue(x.et.Plugin, d.GetKey(), []byte(d.GetValueJson())); err != nil {
			return nil, apperr.BadRequest("the plugin gave a value %s that its element_data does not allow", d.GetKey())
		}
		out[kind] = json.RawMessage(d.GetValueJson())
	}
	return out, nil
}

// TypeData implements content.TypeDataer: the values the plugin gave
// when this version was saved, only of the plugin's own kinds (a body may
// come from elsewhere; the core checks each value again).
func (x *sdkElementType) TypeData(raw json.RawMessage) map[string]json.RawMessage {
	b, err := decodeSDKBody(raw)
	if err != nil || b.Rendered == nil {
		return nil
	}
	out := map[string]json.RawMessage{}
	for kind, v := range b.Rendered.Data {
		if strings.HasPrefix(kind, x.et.Plugin+".") && !strings.Contains(strings.TrimPrefix(kind, x.et.Plugin+"."), ".") {
			out[kind] = v
		}
	}
	return out
}

// clip shortens a text to at most n bytes without splitting a character.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// Render implements content.ElementType: the page as core.html shows it,
// then what the plugin rendered when it was saved (cleaned again: a body
// may come from an import).
func (x *sdkElementType) Render(ctx context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	b, err := decodeSDKBody(raw)
	if err != nil {
		return "", err
	}
	t, err := x.base()
	if err != nil {
		return "", err
	}
	out, err := t.Render(ctx, rc, b.page())
	if err != nil {
		return "", err
	}
	if b.Rendered != nil && b.Rendered.HTML != "" {
		out += `<div class="ew-sdk-rendered" data-plugin="` + html.EscapeString(x.et.Plugin) + `">` + sdkMacroPolicy().Sanitize(b.Rendered.HTML) + `</div>`
	}
	return out, nil
}

// Text implements content.ElementType: the text of the page and what the
// plugin rendered, for the search.
func (x *sdkElementType) Text(raw json.RawMessage) string {
	b, err := decodeSDKBody(raw)
	if err != nil {
		return ""
	}
	t, err := x.base()
	if err != nil {
		return ""
	}
	text := t.Text(b.page())
	if b.Rendered != nil && b.Rendered.Text != "" {
		text += " " + b.Rendered.Text
	}
	return text
}

// MacroHTML implements content.MacroHTMLer: blocks with data in the page
// work as in core.html.
func (x *sdkElementType) MacroHTML(raw json.RawMessage) (string, bool) {
	b, err := decodeSDKBody(raw)
	if err != nil {
		return "", false
	}
	t, err := x.base()
	if err != nil {
		return "", false
	}
	if m, ok := t.(content.MacroHTMLer); ok {
		return m.MacroHTML(b.page())
	}
	return "", false
}
