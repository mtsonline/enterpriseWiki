package app

import (
	"context"
	"encoding/json"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
)

// Publish options of SDK plugins (plan plan-sdk-veroeffentlichungsoptionen.md):
// choices in the publish dialog. The value is checked against the
// option's schema when the person publishes or schedules, and reaches the
// plugin with the event core.element.published, written in the
// transaction of the publication (publishedEvents).

// publishedEvent is the event of a publication with a chosen option.
const publishedEvent = "core.element.published"

// maxChoiceBytes is the largest value of one publish option.
const maxChoiceBytes = 16 << 10

// PublishOptionInfo is a publish option of an SDK plugin as the publish
// dialog shows it.
type PublishOptionInfo struct {
	Key         string               `json:"key"`
	Plugin      string               `json:"plugin"`
	Labels      map[string]string    `json:"labels"`
	Description map[string]string    `json:"description"`
	Params      []content.MacroParam `json:"params"`
}

// PublishOptions lists the publish options of the usable SDK plugins.
func (a *App) PublishOptions() []PublishOptionInfo {
	out := []PublishOptionInfo{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out
	}
	for _, o := range a.Instance.SDK.PublishOptions() {
		out = append(out, PublishOptionInfo{Key: o.Key(), Plugin: o.Plugin, Labels: o.Def.GetLabel().GetText(),
			Description: o.Def.GetDescription().GetText(), Params: schemaParams(o.Def.GetConfig().GetJson())})
	}
	return out
}

// sdkPublishChoices is the content.PublishChoiceSource of SDK plugins.
type sdkPublishChoices struct{ a *App }

// option finds the publish option of key.
func (s sdkPublishChoices) option(key string) (sdkplugins.PublishOption, bool) {
	if s.a.Instance == nil || s.a.Instance.SDK == nil {
		return sdkplugins.PublishOption{}, false
	}
	for _, o := range s.a.Instance.SDK.PublishOptions() {
		if o.Key() == key {
			return o, true
		}
	}
	return sdkplugins.PublishOption{}, false
}

// CheckChoice checks the value of a publish option of an SDK plugin: an
// object, checked against the schema of the option; an object of texts
// (the fields of the dialog) is first turned into the types of the schema.
func (s sdkPublishChoices) CheckChoice(key string, value json.RawMessage) (bool, json.RawMessage, error) {
	o, ok := s.option(key)
	if !ok {
		return false, nil, nil
	}
	if string(value) == "null" {
		return true, value, nil
	}
	if len(value) > maxChoiceBytes {
		return true, nil, apperr.BadRequest("the value of the publish option %s is too large", key)
	}
	var v any
	if json.Unmarshal(value, &v) != nil {
		return true, nil, apperr.BadRequest("the value of the publish option %s is not valid", key)
	}
	obj, isObj := v.(map[string]any)
	if !isObj {
		return true, nil, apperr.BadRequest("the value of the publish option %s is not valid", key)
	}
	if o.Schema == nil {
		if len(obj) > 0 {
			return true, nil, apperr.BadRequest("the publish option %s has no fields", key)
		}
		return true, json.RawMessage(`{}`), nil
	}
	if o.Schema.Validate(v) == nil {
		norm, _ := json.Marshal(v)
		return true, norm, nil
	}
	// the fields of the dialog come as texts
	texts := map[string]string{}
	for k, x := range obj {
		t, ok := x.(string)
		if !ok {
			return true, nil, apperr.BadRequest("the value of the publish option %s is not valid", key)
		}
		texts[k] = t
	}
	raw, err := paramsJSON(o.Def.GetConfig().GetJson(), texts)
	if err != nil {
		return true, nil, apperr.BadRequest("the value of the publish option %s is not valid: %s", key, err.Error())
	}
	var typed any
	if json.Unmarshal(raw, &typed) != nil || o.Schema.Validate(typed) != nil {
		return true, nil, apperr.BadRequest("the value of the publish option %s is not valid", key)
	}
	return true, raw, nil
}

// publishedEvents writes, in the transaction q of a publication, the event
// core.element.published for the plugin of every chosen option, with
// {"option": name, "value": …}; the plugin needs no subscription for it.
func (a *App) publishedEvents(ctx context.Context, q db.Querier, event, etype string, id int64) error {
	if etype != "element" || (event != "create" && event != "update") {
		return nil
	}
	choices := content.TakePublishChoices(ctx)
	if len(choices) == 0 {
		return nil
	}
	src := sdkPublishChoices{a}
	var actor *int64
	if uid := identity.From(ctx).ID(); uid > 0 {
		actor = &uid
	}
	wrote := false
	for key, v := range choices {
		o, ok := src.option(key)
		if !ok {
			continue
		}
		payload, _ := json.Marshal(map[string]any{"option": o.Def.GetName(), "value": v})
		if _, err := q.Exec(ctx, `INSERT INTO sdk_events (plugin_id, site, type, object_kind, object_id, actor_id, payload) VALUES ($1, $2, $3, 'element', $4, $5, $6)`,
			o.Plugin, a.Site, publishedEvent, id, actor, payload); err != nil {
			return err
		}
		wrote = true
	}
	if !wrote {
		return nil
	}
	if a.Instance.events != nil {
		a.Instance.events.listen()
	}
	_, err := q.Exec(ctx, `SELECT pg_notify('ewiki_sdk_events', '')`)
	return err
}
