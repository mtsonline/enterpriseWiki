package sdkplugins

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Source kinds of SDK plugins (manifest: source_kinds, serves
// SourceResolvers; plan-sdk-quellenarten-technik.md). Each kind is a block
// "list from a source" on pages: the author sets it up with the form of
// the kind's configuration; when a page is read, the browser of the reader
// asks the wiki for the list, and the wiki asks the plugin with the call
// token of that reader, so the plugin's connection acts for that person
// only. The wiki checks the answer and filters its elements of the wiki
// by the rights of the reader (internal/app/sdksources.go).

// ServesSources is the extension service of source kinds.
const ServesSources = "SourceResolvers"

// sourceKindsMax is the most source kinds a plugin declares.
const sourceKindsMax = 20

// sourceSuggestMax is the longest time a plugin may suggest to keep a list
// (30 days).
const sourceSuggestMax = 30 * 24 * 3600

// SourceKind is a declared source kind of a usable plugin.
type SourceKind struct {
	Plugin  string
	Version string
	Def     *pluginv1.NamedDef // the kind of SourceKindDef
	// Config is the compiled schema of the configuration (nil: none).
	Config *jsonschema.Schema
	// Suggest is how long the plugin suggests to keep a list for its
	// reader, in seconds (0: no suggestion); the administration decides.
	Suggest int64
	// Shared: the source may run with the connection of the wiki (the
	// plugin's connection of the instance), for every reader.
	Shared bool
}

// SourceConnectionParam is the wiki's own setting of a source block with
// shared_connection_ok: "own" (each reader their own connection, the
// default) or "wiki" (the connection of the wiki for every reader).
const SourceConnectionParam = "connection"

// Block is the name of the block of the kind on pages ("<plugin>.<name>").
func (k SourceKind) Block() string { return MacroName(k.Plugin, k.Def.GetName()) }

// checkSourceKinds: names like those of blocks, not the name of one of the
// plugin's own blocks, an English label, a configuration that describes
// an object without a setting "connection" (the wiki's own setting of who
// uses which connection), a suggestion to keep lists of at most 30 days;
// shared_connection_ok only with a connection of the instance; output,
// patterns, icon and preview are not offered; serves: SourceResolvers.
func checkSourceKinds(mf *pluginv1.Manifest) (map[string]*jsonschema.Schema, error) {
	defs := mf.GetSourceKinds()
	serves := slices.Contains(mf.GetServes(), ServesSources)
	switch {
	case len(defs) > 0 && !serves:
		return nil, fmt.Errorf("source_kinds need serves: [%s]", ServesSources)
	case serves && len(defs) == 0:
		return nil, fmt.Errorf("serves %s, but the manifest lists no source kind", ServesSources)
	case len(defs) > sourceKindsMax:
		return nil, fmt.Errorf("source_kinds: at most %d", sourceKindsMax)
	}
	// a source may run with the connection of the wiki only when the plugin
	// has one (a connection of the instance)
	instanceConn := slices.ContainsFunc(mf.GetConnections(), func(c *pluginv1.ConnectionDef) bool { return !c.GetPerPerson() })
	blocks := map[string]bool{}
	for _, d := range mf.GetMacros() {
		blocks[d.GetName()] = true
	}
	out := map[string]*jsonschema.Schema{}
	seen := map[string]bool{}
	for _, sk := range defs {
		d := sk.GetKind()
		name := d.GetName()
		switch {
		case sk.GetSharedConnectionOk() && !instanceConn:
			return nil, fmt.Errorf("source kind %q: shared_connection_ok needs a connection of the instance (connections with per_person: false)", name)
		case sk.GetCacheSuggestSeconds() < 0 || sk.GetCacheSuggestSeconds() > sourceSuggestMax:
			return nil, fmt.Errorf("source kind %q: cache_suggest_seconds from 0 to %d", name, sourceSuggestMax)
		case !macroLocalRe.MatchString(name):
			return nil, fmt.Errorf("source kind %q: a name of lower-case letters, digits, - and _ (at most 31)", name)
		case len(MacroName(mf.GetId(), name)) > 64:
			return nil, fmt.Errorf("source kind %s: the name with the plugin id is longer than 64 characters", name)
		case seen[name]:
			return nil, fmt.Errorf("source kind %s is listed twice", name)
		case blocks[name]:
			return nil, fmt.Errorf("source kind %s: a block of the plugin has the same name (each source kind is a block of its own)", name)
		case d.GetLabel().GetText()["en"] == "":
			return nil, fmt.Errorf("source kind %s: a label in English is required", name)
		case d.GetOutput().GetJson() != "" || len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetPreview():
			return nil, fmt.Errorf("source kind %s: output, patterns, icon and preview are not offered", name)
		}
		seen[name] = true
		text := d.GetConfig().GetJson()
		s, err := compileSchema(text)
		if err != nil {
			return nil, fmt.Errorf("source kind %s: configuration: %w", name, err)
		}
		if s != nil {
			var top struct {
				Type       string                     `json:"type"`
				Properties map[string]json.RawMessage `json:"properties"`
			}
			if json.Unmarshal([]byte(text), &top) != nil || top.Type != "object" {
				return nil, fmt.Errorf("source kind %s: the configuration must describe an object", name)
			}
			if _, ok := top.Properties[SourceConnectionParam]; ok {
				return nil, fmt.Errorf("source kind %s: the setting %q belongs to the wiki (who uses which connection)", name, SourceConnectionParam)
			}
		}
		out[name] = s
	}
	return out, nil
}

// SourceKinds lists the source kinds of the usable plugins.
func (m *Manager) SourceKinds() []SourceKind {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []SourceKind
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, sk := range e.manifest.GetSourceKinds() {
			d := sk.GetKind()
			out = append(out, SourceKind{Plugin: e.info.ID, Version: e.info.Version, Def: d, Config: e.sources[d.GetName()], Suggest: sk.GetCacheSuggestSeconds(), Shared: sk.GetSharedConnectionOk()})
		}
	}
	return out
}

// ResolveSource asks the plugin for one page of a source, with the call
// token of the reader of c; the deadline of ctx applies. The answer is not
// checked yet.
func (m *Manager) ResolveSource(ctx context.Context, pluginID string, req *pluginv1.SourceResolveRequest, c sdkhost.Call) (*pluginv1.SourceResolveResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.ResolveSource(ctx, req, c)
}
