package confluence

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
)

// The mapping of a site adds the macros of that site and replaces
// built-in entries; a file that does not fit the wiki is refused.
func TestSiteMapping(t *testing.T) {
	wiki, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { siteMacros = nil })
	write := func(content string) string {
		name := filepath.Join(t.TempDir(), "site.json")
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	for name, bad := range map[string]string{
		"unknown target":    `{"macros":[{"source":"acme-box","state":"partial","target":"no-such-block","params":{}}]}`,
		"unknown parameter": `{"macros":[{"source":"acme-box","state":"partial","target":"expand","params":{"t":"no-such-setting"}}]}`,
		"unknown field":     `{"macros":[{"source":"acme-box","state":"partial","target":"expand","parms":{}}]}`,
		"no JSON":           `macros: acme-box`,
	} {
		if err := UseSiteMapping(write(bad), wiki); err == nil {
			t.Errorf("%s: the file was accepted", name)
		}
		if len(siteMacros) != 0 {
			t.Errorf("%s: a refused file changed the mapping", name)
		}
	}
	good := `{"macros":[{"source":"acme-box","state":"partial","target":"expand","params":{"heading":"title"},"note":"n"},
		{"source":"expand","state":"partial","target":"expand","params":{"title":"title"},"note":"site"}]}`
	if err := UseSiteMapping(write(good), wiki); err != nil {
		t.Fatal(err)
	}
	m, err := LoadMapping()
	if err != nil {
		t.Fatal(err)
	}
	by := m.bySource()
	if by["acme-box"] == nil || by["expand"].Note != "site" || !strings.HasSuffix(m.Version, "+site") {
		t.Errorf("the mapping of the site is not in force: %v %v %s", by["acme-box"], by["expand"], m.Version)
	}
	n := 0
	for _, mm := range m.Macros {
		if mm.Source == "expand" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("expand is mapped %d times", n)
	}
	c := newConverter(wiki, m, fakeResolver{})
	if got, err := c.convert(mac("acme-box", par("heading", "Hi"), `<p>x</p>`)); err != nil || !strings.Contains(got, `data-macro="expand"`) || !strings.Contains(got, `Hi`) {
		t.Errorf("a macro of the site is not converted: %s", got)
	}
}
