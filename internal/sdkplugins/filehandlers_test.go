package sdkplugins

import (
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckFileHandlers: views of files need serves FileHandlers, the
// grants media.read and ui.slot:file.view, and per entry a name, an English
// label and file types.
func TestCheckFileHandlers(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "Drawing"}}
	mf := func(change func(*pluginv1.Manifest)) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Id: "acme.x", Serves: []string{ServesFileHandlers},
			Grants:       []*pluginv1.Grant{{Key: sdkhost.GrantMediaRead}, {Key: GrantUISlot + SlotFileView}},
			FileHandlers: []*pluginv1.NamedDef{{Name: "dwg", Label: label, Patterns: []string{"application/acad"}}}}
		if change != nil {
			change(m)
		}
		return m
	}
	if err := checkFileHandlers(mf(nil)); err != nil {
		t.Fatalf("a view of drawings: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*pluginv1.Manifest)
		want   string
	}{
		"no service":    {func(m *pluginv1.Manifest) { m.Serves = nil }, "need serves"},
		"no media.read": {func(m *pluginv1.Manifest) { m.Grants = m.Grants[1:] }, "media.read"},
		"no place":      {func(m *pluginv1.Manifest) { m.Grants = m.Grants[:1] }, "ui.slot:file.view"},
		"no types":      {func(m *pluginv1.Manifest) { m.FileHandlers[0].Patterns = nil }, "file types"},
		"every type":    {func(m *pluginv1.Manifest) { m.FileHandlers[0].Patterns = []string{"*/*"} }, "not a file type"},
		"no label":      {func(m *pluginv1.Manifest) { m.FileHandlers[0].Label = nil }, "in English"},
		"config":        {func(m *pluginv1.Manifest) { m.FileHandlers[0].Config = &pluginv1.Schema{Json: "{}"} }, "not offered"},
		"twice":         {func(m *pluginv1.Manifest) { m.FileHandlers = append(m.FileHandlers, m.FileHandlers[0]) }, "unique name"},
		"service, none": {func(m *pluginv1.Manifest) { m.FileHandlers = nil }, "needs file_handlers"},
	} {
		if err := checkFileHandlers(mf(c.change)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
