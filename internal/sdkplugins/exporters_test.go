package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckExporters: exporters need serves Exporter and the grant
// content.read; each a valid unique name, an English label and at most a
// schema of its options.
func TestCheckExporters(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "PDF"}}
	grant := []*pluginv1.Grant{{Key: GrantContentRead}}
	mf := func(serves bool, grants []*pluginv1.Grant, defs ...*pluginv1.NamedDef) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Grants: grants, Exporters: defs}
		if serves {
			m.Serves = []string{ServesExporter}
		}
		return m
	}
	opts := &pluginv1.Schema{Json: `{"type": "object", "properties": {"toc": {"type": "boolean"}}}`}
	if got, err := checkExporters(mf(true, grant, &pluginv1.NamedDef{Name: "pdf", Label: label, Config: opts})); err != nil || got["pdf"] == nil {
		t.Fatalf("a format with options: %v %v", got, err)
	}
	if _, err := checkExporters(mf(false, nil)); err != nil {
		t.Fatalf("no exporters: %v", err)
	}
	for name, c := range map[string]struct {
		m    *pluginv1.Manifest
		want string
	}{
		"no grant":            {mf(true, nil, &pluginv1.NamedDef{Name: "pdf", Label: label}), "need the grant content.read"},
		"no service":          {mf(false, grant, &pluginv1.NamedDef{Name: "pdf", Label: label}), "need serves"},
		"service, no formats": {mf(true, grant), "needs exporters"},
		"a bad name":          {mf(true, grant, &pluginv1.NamedDef{Name: "PDF file", Label: label}), "not valid"},
		"twice":               {mf(true, grant, &pluginv1.NamedDef{Name: "pdf", Label: label}, &pluginv1.NamedDef{Name: "pdf", Label: label}), "not unique"},
		"no English label":    {mf(true, grant, &pluginv1.NamedDef{Name: "pdf", Label: &pluginv1.LocalizedText{Text: map[string]string{"de": "PDF"}}}), "in English is required"},
		"patterns":            {mf(true, grant, &pluginv1.NamedDef{Name: "pdf", Label: label, Patterns: []string{"*"}}), "only name, label, description and config"},
		"a broken schema":     {mf(true, grant, &pluginv1.NamedDef{Name: "pdf", Label: label, Config: &pluginv1.Schema{Json: `{"type": 7}`}}), "config"},
	} {
		if _, err := checkExporters(c.m); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
