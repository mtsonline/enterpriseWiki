package sdkplugins

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Exporters of SDK plugins (manifest: exporters, serves Exporter;
// plan-sdk-import-export-technik.md). A person exports pages or a
// category in a format of the plugin (PDF, EPUB, a static site, ...); the
// plugin reads the content only with the person's call token, so it sees
// nothing the person may not see (it needs the grant content.read), and
// the result comes to the person as a file (internal/app/sdkexports.go).

// ServesExporter is the extension service of exporters.
const ServesExporter = "Exporter"

// GrantContentRead lets a plugin read content with the call token of the
// person it acts for.
const GrantContentRead = "content.read"

var exporterNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

const maxExporters = 20

// Exporter is a format of a plugin, with the compiled schema of its options
// (nil: none).
type Exporter struct {
	Plugin  string
	Def     *pluginv1.NamedDef
	Options *jsonschema.Schema
}

// checkExporters: exporters need serves Exporter and the grant
// content.read; each a valid unique name, an English label, at most a
// schema of its options, nothing else.
func checkExporters(mf *pluginv1.Manifest) (map[string]*jsonschema.Schema, error) {
	defs := mf.GetExporters()
	serves := slices.Contains(mf.GetServes(), ServesExporter)
	switch {
	case len(defs) > 0 && !serves:
		return nil, fmt.Errorf("exporters need serves: [%s]", ServesExporter)
	case serves && len(defs) == 0:
		return nil, fmt.Errorf("serves %s needs exporters", ServesExporter)
	case serves && !asksGrant(mf, GrantContentRead):
		return nil, fmt.Errorf("exporters need the grant %s (they read the content with the rights of the person)", GrantContentRead)
	case len(defs) > maxExporters:
		return nil, fmt.Errorf("exporters: at most %d", maxExporters)
	}
	out := map[string]*jsonschema.Schema{}
	for _, d := range defs {
		name := d.GetName()
		if _, dup := out[name]; dup || !exporterNameRe.MatchString(name) {
			return nil, fmt.Errorf("exporters: the name %q is not valid or not unique", name)
		}
		switch {
		case d.GetLabel().GetText()["en"] == "":
			return nil, fmt.Errorf("exporters %s: a label in English is required", name)
		case d.GetOutput().GetJson() != "" || len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetPreview():
			return nil, fmt.Errorf("exporters %s: only name, label, description and config are offered", name)
		}
		s, err := compileSchema(d.GetConfig().GetJson())
		if err != nil {
			return nil, fmt.Errorf("exporters %s: config: %w", name, err)
		}
		out[name] = s
	}
	return out, nil
}

// Exporters lists the formats of the usable plugins whose grant
// content.read is confirmed.
func (m *Manager) Exporters() []Exporter {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Exporter
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || !slices.Contains(e.info.Grants, GrantContentRead) {
			continue
		}
		for _, d := range e.manifest.GetExporters() {
			out = append(out, Exporter{Plugin: e.info.ID, Def: d, Options: e.exporters[d.GetName()]})
		}
	}
	return out
}

// Export asks the plugin to export for the person of c, starting it if
// needed, and hands every part of the answer to recv; the deadline of ctx
// applies, and the call token of the person lasts until it.
func (m *Manager) Export(ctx context.Context, pluginID string, req *pluginv1.ExportRequest, c sdkhost.Call, recv func(*pluginv1.ExportPart) error) error {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return err
	}
	return p.Export(ctx, req, c, recv)
}
