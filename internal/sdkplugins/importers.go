package sdkplugins

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Importers of SDK plugins (manifest: importers, serves Importer; decision
// of the project owner of 29.12.2026, proposal A3). An importer reads a
// source (another wiki, a file share) with the plugin's own connections
// and network targets and delivers an import file: its lines, files and
// manifest (sdk/importfile.StreamWriter). The wiki builds the file, checks
// it like an uploaded one and runs the full import with it; the plugin
// never writes into the wiki itself (internal/app/importplugins.go).

// ServesImporter is the extension service of importers.
const ServesImporter = "Importer"

const maxImporters = 20

// Importer is a source of imports of a usable plugin.
type Importer struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// checkImporters: importers need serves Importer; each a valid unique
// name, an English label and a description at most (the form comes from
// Describe).
func checkImporters(mf *pluginv1.Manifest) error {
	defs := mf.GetImporters()
	serves := slices.Contains(mf.GetServes(), ServesImporter)
	switch {
	case len(defs) > 0 && !serves:
		return fmt.Errorf("importers need serves: [%s]", ServesImporter)
	case serves && len(defs) == 0:
		return fmt.Errorf("serves %s needs importers", ServesImporter)
	case len(defs) > maxImporters:
		return fmt.Errorf("importers: at most %d", maxImporters)
	}
	seen := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case seen[name] || !exporterNameRe.MatchString(name):
			return fmt.Errorf("importers: the name %q is not valid or not unique", name)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("importers %s: a label in English is required", name)
		case d.GetConfig().GetJson() != "" || d.GetOutput().GetJson() != "" || len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetPreview():
			return fmt.Errorf("importers %s: only name, label and description are offered (the form comes from Describe)", name)
		}
		seen[name] = true
	}
	return nil
}

// Importers lists the importers of the usable plugins, by plugin and name.
func (m *Manager) Importers() []Importer {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Importer
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetImporters() {
			out = append(out, Importer{Plugin: e.info.ID, Def: d})
		}
	}
	slices.SortFunc(out, func(a, b Importer) int {
		if a.Plugin != b.Plugin {
			return strings.Compare(a.Plugin, b.Plugin)
		}
		return strings.Compare(a.Def.GetName(), b.Def.GetName())
	})
	return out
}

// DescribeImport asks the plugin for the form and the coverage of an
// importer, for the person of c.
func (m *Manager) DescribeImport(ctx context.Context, pluginID, importer string, c sdkhost.Call) (*pluginv1.ImportDescribeResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.DescribeImport(ctx, importer, c)
}

// Import asks the plugin to deliver an import file for the person of c and
// hands every part to recv; the deadline of ctx applies.
func (m *Manager) Import(ctx context.Context, pluginID string, req *pluginv1.ImportRequest, c sdkhost.Call, recv func(*pluginv1.ImportItem) error) error {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return err
	}
	return p.Import(ctx, req, c, recv)
}
