package sdkplugins

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSettingsPerSiteNeedsSettings: settings per site without settings
// are refused when the manifest is loaded; with them the plugin is usable
// and says so.
func TestSettingsPerSiteNeedsSettings(t *testing.T) {
	mf, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(mf)
	if err != nil {
		t.Fatal(err)
	}
	// the same manifest without its settings (the block up to the next key)
	start := bytes.Index(raw, []byte("\nsettings:\n"))
	end := bytes.Index(raw, []byte("\n# each site may have its own greeting"))
	if start < 0 || end < start {
		t.Fatal("the example's settings were not found")
	}
	without := filepath.Join(t.TempDir(), "plugin.yaml")
	if err := os.WriteFile(without, append(append([]byte{}, raw[:start]...), raw[end:]...), 0o600); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		manifest string
		refused  bool
	}{{mf, false}, {without, true}} {
		m := New(nil)
		m.Load([]config.SDKDevPlugin{{Program: self, Manifest: c.manifest}}, Options{Dir: filepath.Join(t.TempDir(), "sdk-plugins"), Launcher: self, HostVersion: "test"})
		l := m.List()
		switch {
		case len(l) != 1:
			t.Fatalf("listed %+v", l)
		case c.refused && !strings.Contains(l[0].Error, "settings_per_site needs settings"):
			t.Errorf("settings per site without settings: %q", l[0].Error)
		case !c.refused && (l[0].Error != "" || !l[0].SettingsPerSite || !m.PerSite("example.hello")):
			t.Errorf("the example with settings per site: %+v", l[0])
		}
	}
}
