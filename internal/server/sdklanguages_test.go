package server_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKLanguages: a plugin's own texts (manifest: languages) come in the
// language of the person, with English where a language lacks one, and
// the wiki's own texts in the same call; the plural form follows the
// count (sdk/examples/hello as a real process, notes adds a note).
func TestSDKLanguages(t *testing.T) {
	dir := t.TempDir()
	programs := map[string]string{}
	for _, name := range []string{"notes", "hello"} {
		programs[name] = filepath.Join(dir, name)
		build := exec.Command("go", "build", "-o", programs[name], "./examples/"+name)
		build.Dir = "../../sdk"
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, out)
		}
	}
	manifest := func(name string) string {
		p, err := filepath.Abs("../../sdk/examples/" + name + "/plugin.yaml")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{
			{Program: programs["hello"], Manifest: manifest("hello")},
			{Program: programs["notes"], Manifest: manifest("notes"), Grants: []string{"audit.write", "content.read", "mail.send"}},
		}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	greet := func() []string {
		var g struct {
			Welcome string `json:"welcome"`
			Save    string `json:"save"`
			Notes   string `json:"notes_text"`
		}
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
		out := []string{g.Welcome, g.Save}
		if g.Notes != "" {
			out = append(out, g.Notes)
		}
		return out
	}
	if got := greet(); len(got) != 2 || got[0] != "Welcome, admin!" || got[1] != "Save" {
		t.Fatalf("English: %q", got)
	}
	admin.must("PUT", "/api/v1/me", map[string]any{"language": "de"}, nil, 204)
	if got := greet(); len(got) != 2 || got[0] != "Willkommen, admin!" || got[1] != "Speichern" {
		t.Fatalf("German: %q", got)
	}
	// a language the plugin does not bring: its English texts
	admin.must("PUT", "/api/v1/me", map[string]any{"language": "fr"}, nil, 204)
	if got := greet(); len(got) < 1 || got[0] != "Welcome, admin!" {
		t.Fatalf("a language without texts of the plugin: %q", got)
	}
	// the plural form follows the count
	admin.must("PUT", "/api/v1/me", map[string]any{"language": "de"}, nil, 204)
	admin.must("POST", "/api/v1/x/example.notes/notes", map[string]string{"text": "One"}, nil, 201)
	waitFor(t, "the count of notes at hello", func() bool { return len(greet()) == 3 })
	if got := greet(); got[2] != "1 Notiz wurde im Notiz-Plugin hinzugefügt." {
		t.Fatalf("one note: %q", got)
	}
	admin.must("POST", "/api/v1/x/example.notes/notes", map[string]string{"text": "Two"}, nil, 201)
	waitFor(t, "two notes at hello", func() bool { return greet()[2] == "2 Notizen wurden im Notiz-Plugin hinzugefügt." })
}
