package server_test

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
)

// TestImportCapabilities keeps the list of what the wiki can show, which
// the import helper carries to hosts without a wiki, in step with the wiki:
// every macro of every plugin with its parameters, every element type, the
// HTML elements and attributes the sanitizer keeps in the text of a page,
// and the rights that can be granted.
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
	policy := core_html.Policy()
	attrs := make([]string, 0, len(capabilities.ProbeAttributes))
	for a := range capabilities.ProbeAttributes {
		attrs = append(attrs, a)
	}
	sort.Strings(attrs)
	list.HTML = capabilities.HTML{Elements: []string{}, Attributes: map[string][]string{}}
	for _, el := range capabilities.ProbeElements {
		kept := strings.Contains(policy.Sanitize(capabilities.ProbeHTML(el, "")), "<"+el)
		for _, a := range attrs {
			out := policy.Sanitize(capabilities.ProbeHTML(el, a))
			if !strings.Contains(out, "<"+el) {
				continue
			}
			kept = true
			if strings.Contains(out, " "+a+`="`) {
				list.HTML.Attributes[el] = append(list.HTML.Attributes[el], a)
			}
		}
		if kept {
			list.HTML.Elements = append(list.HTML.Elements, el)
		}
	}
	list.Permissions = capabilities.Permissions{Category: []string{}, Named: []capabilities.Permission{}}
	for _, name := range acl.Names {
		list.Permissions.Category = append(list.Permissions.Category, name)
	}
	sort.Strings(list.Permissions.Category)
	for _, d := range perm.All() {
		// The right to translate exists once per language of a site, so it
		// depends on the site and on what other tests of this package
		// added, not on the program: it is no part of the list.
		if strings.HasPrefix(d.Key, "core.i18n.translate.") {
			continue
		}
		list.Permissions.Named = append(list.Permissions.Named, capabilities.Permission{Key: d.Key, Scope: d.Scope})
	}
	sort.Slice(list.Permissions.Named, func(i, j int) bool { return list.Permissions.Named[i].Key < list.Permissions.Named[j].Key })
	if len(list.Macros) == 0 || len(list.ElementTypes) == 0 || len(list.HTML.Elements) == 0 || len(list.Permissions.Named) == 0 {
		t.Fatal("the wiki reports no macros, no element types, no permissions or keeps no HTML")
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
		t.Fatalf("%s is not up to date with the macros and element types of the wiki; run this test with EWIKI_UPDATE_CAPABILITIES=1 and commit the file\n%s",
			file, lineDiff(string(got), string(want)))
	}
}

// lineDiff names the first lines only one of two texts has, so that a
// failure says what changed in the wiki.
func lineDiff(file, wiki string) string {
	in := func(text string) map[string]bool {
		set := map[string]bool{}
		for _, l := range strings.Split(text, "\n") {
			set[strings.TrimSpace(l)] = true
		}
		return set
	}
	a, b := in(file), in(wiki)
	var out []string
	for _, l := range strings.Split(wiki, "\n") {
		if l = strings.TrimSpace(l); !a[l] && len(out) < 20 {
			out = append(out, "only in the wiki: "+l)
		}
	}
	for _, l := range strings.Split(file, "\n") {
		if l = strings.TrimSpace(l); !b[l] && len(out) < 40 {
			out = append(out, "only in the file: "+l)
		}
	}
	return strings.Join(out, "\n")
}
