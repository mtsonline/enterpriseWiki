package coreplugin

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// TestKindOrderOfTheAdministration: the administration groups plugins by
// their first kind in the order of web/src/views/pluginKinds.ts. A kind
// missing there would hide its plugins from the page (the signature
// plugins were missing until 13.12.2026), so both lists hold the same kinds.
func TestKindOrderOfTheAdministration(t *testing.T) {
	src, err := os.ReadFile("../../web/src/views/pluginKinds.ts")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`KIND_ORDER = \[([^\]]*)\]`).FindSubmatch(src)
	if list == nil {
		t.Fatal("KIND_ORDER not found")
	}
	var ui []string
	for _, m := range regexp.MustCompile(`'([a-z]+)'`).FindAllSubmatch(list[1], -1) {
		ui = append(ui, string(m[1]))
	}
	a, b := slices.Sorted(slices.Values(ui)), slices.Sorted(slices.Values(PluginKinds))
	if !slices.Equal(a, b) {
		t.Fatalf("the administration orders %v, the plugins have the kinds %v", ui, PluginKinds)
	}
}
