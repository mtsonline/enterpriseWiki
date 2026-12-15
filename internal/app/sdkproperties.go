package app

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Property types of SDK plugins (plan-sdk-editorbefehle-eigenschaftstypen.md,
// part 1; content/propertytypes.go). When a value is saved, before the
// transaction, the wiki asks the plugin, without a person (the same value
// is checked the same way for everyone):
//
//   - ValidateValue: the plugin's problems refuse the value (400), with at
//     most three of its messages; its normalised value is kept;
//   - FormatValue in each language of the wiki: the text shown and the key
//     lists sort and filter by.
//
// Each call has propertyTimeout; a plugin that is off or does not answer
// refuses the value, so nothing unchecked is kept. Values are at most
// maxPropertyValue bytes, texts maxPropertyText characters and sort keys
// maxPropertySort.
const (
	propertyTimeout  = 5 * time.Second
	maxPropertyValue = 4 << 10
	maxPropertyText  = 500
	maxPropertySort  = 200
)

// sdkPropertyTypes is the source of the property types of the usable SDK
// plugins (content.PropertyTypeSource).
type sdkPropertyTypes struct{ a *App }

// PropertyTypes implements content.PropertyTypeSource.
func (s sdkPropertyTypes) PropertyTypes() []content.PropertyType {
	if s.a.Instance == nil || s.a.Instance.SDK == nil {
		return nil
	}
	var out []content.PropertyType
	for _, t := range s.a.Instance.SDK.PropertyTypes() {
		out = append(out, content.PropertyType{ID: t.ID(), Plugin: t.Plugin, Labels: t.Def.GetLabel().GetText(), Descriptions: t.Def.GetDescription().GetText()})
	}
	return out
}

// errPropertyUnavailable: the plugin of a type cannot check a value now.
var errPropertyUnavailable = apperr.BadRequest("the extension that checks this property is not available right now; try again later")

// CheckProperty implements content.PropertyTypeSource.
func (s sdkPropertyTypes) CheckProperty(ctx context.Context, id string, value json.RawMessage, langs []string) (*content.PropertyValue, error) {
	var plugin string
	for _, t := range s.PropertyTypes() {
		if t.ID == id {
			plugin = t.Plugin
		}
	}
	if plugin == "" {
		return nil, apperr.BadRequest("%q is not a property type of an active extension", id)
	}
	if len(value) > maxPropertyValue || !json.Valid(value) {
		return nil, apperr.BadRequest("a value of at most %d bytes of JSON", maxPropertyValue)
	}
	name := strings.TrimPrefix(id, plugin+".")
	tctx, cancel := context.WithTimeout(ctx, propertyTimeout)
	defer cancel()
	res, err := s.a.Instance.SDK.ValidateValue(tctx, plugin, &pluginv1.ValidateValueRequest{Type: name, ValueJson: string(value), OptionsJson: "{}"})
	if err != nil {
		s.a.Log.Warn("SDK plugin: property value not checked", "plugin", plugin, "type", name, "err", err)
		return nil, errPropertyUnavailable
	}
	if p := res.GetProblems(); len(p) > 0 {
		msgs := make([]string, 0, 3)
		for _, x := range p[:min(len(p), 3)] {
			msgs = append(msgs, previewText(x.GetMessage(), 200))
		}
		return nil, apperr.BadRequest("the value is not valid: %s", strings.Join(msgs, "; "))
	}
	norm := json.RawMessage(res.GetValueJson())
	if len(norm) == 0 {
		norm = value
	}
	if len(norm) > maxPropertyValue || !json.Valid(norm) {
		s.a.Log.Warn("SDK plugin: property value not usable", "plugin", plugin, "type", name)
		return nil, errPropertyUnavailable
	}
	out := &content.PropertyValue{Value: norm, Text: map[string]string{}}
	for _, lang := range langs {
		f, err := s.a.Instance.SDK.FormatValue(tctx, plugin, &pluginv1.FormatValueRequest{Type: name, ValueJson: string(norm), OptionsJson: "{}", Language: lang})
		if err != nil {
			s.a.Log.Warn("SDK plugin: property value not formatted", "plugin", plugin, "type", name, "err", err)
			return nil, errPropertyUnavailable
		}
		out.Text[lang] = previewText(f.GetText(), maxPropertyText)
		if out.Sort == "" {
			out.Sort = previewText(f.GetSortKey(), maxPropertySort)
		}
	}
	return out, nil
}
