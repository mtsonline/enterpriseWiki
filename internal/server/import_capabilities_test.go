package server_test

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
)

// TestImportCapabilities keeps the list of what the wiki can show, which
// the import helper carries to hosts without a wiki, in step with the wiki:
// every macro of every plugin with its parameters and every element type.
// A new or changed macro makes this test fail until the list is written
// again:
//
//	EWIKI_UPDATE_CAPABILITIES=1 EWIKI_TEST_DATABASE_URL=… go test ./internal/server -run TestImportCapabilities
func TestImportCapabilities(t *testing.T) {
	e := setup(t)
	list := &capabilities.List{Macros: []capabilities.Macro{}, ElementTypes: []capabilities.ElementType{}}
	for _, m := range e.app.Content.Macros() {
		cm := capabilities.Macro{Name: m.Name, Plugin: m.Plugin, HasBody: m.HasBody, Inline: m.Inline, Parts: m.Parts != nil, Params: []capabilities.Param{}}
		for _, p := range m.Params {
			cm.Params = append(cm.Params, capabilities.Param{Name: p.Name, Type: p.Type, Options: p.Options, Required: p.Required})
		}
		list.Macros = append(list.Macros, cm)
	}
	sort.Slice(list.Macros, func(i, j int) bool { return list.Macros[i].Name < list.Macros[j].Name })
	for _, ty := range e.app.Content.Types() {
		list.ElementTypes = append(list.ElementTypes, capabilities.ElementType{ID: ty.ID, Plugin: ty.PluginID})
	}
	sort.Slice(list.ElementTypes, func(i, j int) bool { return list.ElementTypes[i].ID < list.ElementTypes[j].ID })
	if len(list.Macros) == 0 || len(list.ElementTypes) == 0 {
		t.Fatal("the wiki reports no macros or no element types")
	}

	want, err := capabilities.Encode(list)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join("..", "..", "tools", "importhelper", "capabilities", "wiki.json")
	if os.Getenv("EWIKI_UPDATE_CAPABILITIES") != "" {
		if err := os.WriteFile(file, want, 0o644); err != nil { // #nosec G306 -- a source file of the repository
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is not up to date with the macros and element types of the wiki; run this test with EWIKI_UPDATE_CAPABILITIES=1 and commit the file", file)
	}
}
