package tplsettings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestSuggest: the colour suggested passes and stays near the one chosen.
func TestSuggest(t *testing.T) {
	if got := Suggest("#ffee00", "#ffffff", MinTextContrast); got == "" || Contrast(got, "#ffffff") < MinTextContrast {
		t.Fatalf("suggestion %q", got)
	}
	if got := Suggest("#123456", "#ffffff", MinTextContrast); got != "#123456" {
		t.Fatalf("a colour that passes is kept: %q", got)
	}
	if got := Suggest("#777777", "#777777", 22); got != "" {
		t.Fatalf("an impossible contrast has no suggestion: %q", got)
	}
}

// TestContrastProblems: a changed colour (or the colour it is shown on)
// below 4.5:1 is named with a suggestion; unchanged pairs are left alone.
func TestContrastProblems(t *testing.T) {
	list := []Setting{
		{Key: "bg", Kind: KindColor, Default: "#ffffff"},
		{Key: "text", Kind: KindColor, Default: "#222222", ContrastOn: []string{"bg", "#f0f0f0"}},
	}
	stored := map[string]any{"text": "#ffee00"}
	p := ContrastProblems(list, Effective(list, stored), stored)
	if len(p) != 2 || p[0].On != "bg" || p[0].Suggestion == "" || Contrast(p[0].Suggestion, "#ffffff") < MinTextContrast {
		t.Fatalf("problems %+v", p)
	}
	stored = map[string]any{"bg": "#111111"}
	if p := ContrastProblems(list, Effective(list, stored), stored); len(p) != 1 || p[0].Key != "text" {
		t.Fatalf("a changed background: %+v", p)
	}
	if p := ContrastProblems(list, Effective(list, nil), nil); len(p) != 0 {
		t.Fatalf("nothing changed: %+v", p)
	}
}

// TestDefaultsContrast: the defaults of every template of the core pass
// (ContrastProblems checks only what is changed).
func TestDefaultsContrast(t *testing.T) {
	files, _ := filepath.Glob("../../plugins/*/plugin.json")
	n := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			Settings []Setting `json:"template_settings"`
		}
		if err := json.Unmarshal(raw, &m); err != nil || len(m.Settings) == 0 {
			continue
		}
		n++
		all := map[string]any{}
		for _, s := range m.Settings {
			if s.Default != nil {
				all[s.Key] = s.Default
			}
		}
		for _, p := range ContrastProblems(m.Settings, Effective(m.Settings, nil), all) {
			t.Errorf("%s: %s on %s %.2f:1", f, p.Key, p.On, p.Ratio)
		}
	}
	if n == 0 {
		t.Fatal("no template with settings found")
	}
}
