package sdkplugins

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// maxEmits is how many events one plugin may declare.
const maxEmits = 50

// eventLocalRe is the part of an event's name after the plugin id.
var eventLocalRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}(\.[a-z][a-z0-9_-]{0,30}){0,3}$`)

// pluginEventRe is the name of another plugin's event in a subscription.
var pluginEventRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+$`)

// checkEmits: each event the plugin emits is named "<plugin-id>.<name>",
// has an English label and a schema of its payload (so the administrator
// and every receiver can see what it passes on), and is listed once.
// Returns the compiled schemas by full name.
func checkEmits(mf *pluginv1.Manifest) (map[string]*jsonschema.Schema, error) {
	defs := mf.GetEmits()
	if len(defs) > maxEmits {
		return nil, fmt.Errorf("emits: at most %d events", maxEmits)
	}
	if len(defs) > 0 && !mf.GetDatabase() {
		return nil, errors.New("emits: events are emitted through the outbox of the plugin's own database (database: true)")
	}
	prefix := mf.GetId() + "."
	out := map[string]*jsonschema.Schema{}
	for _, d := range defs {
		name := d.GetName()
		local, ok := strings.CutPrefix(name, prefix)
		switch {
		case !ok || !eventLocalRe.MatchString(local) || len(name) > 128:
			return nil, fmt.Errorf("emits: %q is not named %s<name> (lower-case letters, digits, _, - and dots)", name, prefix)
		case out[name] != nil:
			return nil, fmt.Errorf("emits: %s is listed twice", name)
		case d.GetLabel().GetText()["en"] == "":
			return nil, fmt.Errorf("emits: %s needs a label in English", name)
		case strings.TrimSpace(d.GetOutput().GetJson()) == "":
			return nil, fmt.Errorf("emits: %s needs a schema of its payload (output)", name)
		}
		s, err := compileSchema(d.GetOutput().GetJson())
		if err != nil {
			return nil, fmt.Errorf("emits: %s: payload: %w", name, err)
		}
		out[name] = s
	}
	return out, nil
}

// emitNames are the full names of the events of the manifest.
func emitNames(mf *pluginv1.Manifest) []string {
	var out []string
	for _, d := range mf.GetEmits() {
		out = append(out, d.GetName())
	}
	return out
}

// checkPluginEvent checks a subscription to another plugin's event: its
// exact name (no "*": what arrives stays visible in the manifest), never
// one of the core and never the plugin's own (no loops).
func checkPluginEvent(mf *pluginv1.Manifest, t string) error {
	switch {
	case strings.HasPrefix(t, "core."):
		return errors.New("not an event of another plugin")
	case strings.HasSuffix(t, "*") || !pluginEventRe.MatchString(t) || len(t) > 128:
		return errors.New("events of other plugins are subscribed to by their exact name")
	case strings.HasPrefix(t, mf.GetId()+"."):
		return errors.New("a plugin does not receive its own events")
	}
	return nil
}

// PluginEvent is an event an SDK plugin emits, for the administration and
// the choice of webhooks.
type PluginEvent struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// PluginEvents are the events of the usable plugins.
func (m *Manager) PluginEvents() []PluginEvent {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []PluginEvent
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetEmits() {
			out = append(out, PluginEvent{Plugin: e.info.ID, Def: d})
		}
	}
	slices.SortFunc(out, func(a, b PluginEvent) int { return strings.Compare(a.Def.GetName(), b.Def.GetName()) })
	return out
}

// CheckEmitted checks an event the plugin pluginID wrote to its outbox
// against its manifest as it is now: declared (emits) and with a payload
// that matches the declared schema. The error is meant for the
// administration (it stays with the failed entry).
func (m *Manager) CheckEmitted(pluginID, typ string, payload []byte) error {
	e := m.entry(pluginID)
	if e == nil {
		return fmt.Errorf("%s is not an SDK plugin", pluginID)
	}
	m.mu.Lock()
	s, usable := e.emits[typ], e.info.Error == ""
	m.mu.Unlock()
	switch {
	case !usable:
		return fmt.Errorf("the plugin %s cannot be used now", pluginID)
	case s == nil:
		return fmt.Errorf("the event %s is not in the manifest (emits)", typ)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("the payload of %s is not JSON", typ)
	}
	if err := s.Validate(doc); err != nil {
		return fmt.Errorf("the payload of %s does not match its schema: %v", typ, err)
	}
	return nil
}
