package core_properties

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// Property types of SDK plugins (content.PropertyTypeSource; plan
// plan-sdk-editorbefehle-eigenschaftstypen.md, part 1). A value is checked
// by its plugin when the properties of a page are saved (before the
// transaction) and kept with its text in every language of the wiki and
// its sort key, so showing, filtering and sorting never ask the plugin.

// pluginTypes lists the property types of the active SDK plugins, as the
// type list of the editor shows them.
func (p *Plugin) pluginTypes() []TypeDef {
	src := p.host.Content.PropertyTypeSource()
	if src == nil {
		return nil
	}
	var out []TypeDef
	for _, t := range src.PropertyTypes() {
		d := pluginType(t.ID)
		d.Labels = t.Labels
		out = append(out, d)
	}
	return out
}

// typeExists reports whether a type can be chosen now: one of the own
// types, or a type of an active SDK plugin.
func (p *Plugin) typeExists(id string) bool {
	if !strings.Contains(id, ".") {
		_, ok := TypeByID(id)
		return ok
	}
	for _, t := range p.pluginTypes() {
		if t.ID == id {
			return true
		}
	}
	return false
}

// checkValue checks a value as CheckValue does; a value of a type of an
// SDK plugin is checked by the plugin (with ctx, before the transaction).
func (p *Plugin) checkValue(ctx context.Context, key string, t TypeDef, o Options, raw json.RawMessage) (*Typed, error) {
	if t.Group != GroupPlugin {
		if t.ID == "richtext" {
			// the expert setting bounds every formatted text
			if lim := int(p.host.Limit(limitRichText)); o.MaxLen == 0 || o.MaxLen > lim {
				o.MaxLen = lim
			}
		}
		return CheckValue(key, t, o, raw)
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	src := p.host.Content.PropertyTypeSource()
	if src == nil {
		return nil, apperr.BadRequest("%s: the extension of this type is not available", key)
	}
	v, err := src.CheckProperty(ctx, t.ID, raw, p.host.Content.Languages())
	if err != nil {
		return nil, err
	}
	kept, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	sort := v.Sort
	return &Typed{Raw: kept, Txt: &sort}, nil
}

// keptPluginValue reads a value of a type of an SDK plugin as checkValue
// made it, when it is stored (the change was checked before the
// transaction; here only its form is checked again).
func keptPluginValue(key string, raw json.RawMessage) (*Typed, error) {
	var v struct {
		Value json.RawMessage   `json:"value"`
		Text  map[string]string `json:"text"`
		Sort  string            `json:"sort"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Value) == 0 || len(v.Value) > 4<<10 || len(v.Sort) > 1000 || len(v.Text) > 50 {
		return nil, bad(key, "invalid stored value")
	}
	for l, s := range v.Text {
		if !langRe.MatchString(l) || len(s) > 3000 {
			return nil, bad(key, "invalid stored value")
		}
	}
	sort := v.Sort
	return &Typed{Raw: raw, Txt: &sort}, nil
}
