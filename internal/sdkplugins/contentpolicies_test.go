package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckContentPolicies: names once each with an English label, element
// types that are names, served ContentPolicy; reading files and setting
// properties are refused until the host offers them.
func TestCheckContentPolicies(t *testing.T) {
	mf := func(f func(*pluginv1.ContentPolicyDef)) *pluginv1.Manifest {
		d := &pluginv1.ContentPolicyDef{Name: "no-secrets", Label: &pluginv1.LocalizedText{Text: map[string]string{"en": "No secrets"}},
			Types: []string{"core.html", "example.test.card"}, TimeoutMs: 2000, NeedsPerson: true, SetsProperties: []string{"classification"}}
		if f != nil {
			f(d)
		}
		return &pluginv1.Manifest{Id: "example.test", Serves: []string{ServesContentPolicy}, ContentPolicies: []*pluginv1.ContentPolicyDef{d},
			Grants: []*pluginv1.Grant{{Key: GrantContentInspect}}}
	}
	if err := checkContentPolicies(mf(nil)); err != nil {
		t.Fatalf("a good policy: %v", err)
	}
	for name, c := range map[string]struct {
		mf   *pluginv1.Manifest
		want string
	}{
		"reads files":    {mf(func(d *pluginv1.ContentPolicyDef) { d.ReadsFiles = true }), "reads_files"},
		"bad property":   {mf(func(d *pluginv1.ContentPolicyDef) { d.SetsProperties = []string{"Class"} }), "sets_properties"},
		"property twice": {mf(func(d *pluginv1.ContentPolicyDef) { d.SetsProperties = []string{"class", "class"} }), "listed twice"},
		"no label":       {mf(func(d *pluginv1.ContentPolicyDef) { d.Label = nil }), "label in English"},
		"bad name":       {mf(func(d *pluginv1.ContentPolicyDef) { d.Name = "No Secrets" }), "a name of"},
		"bad type":       {mf(func(d *pluginv1.ContentPolicyDef) { d.Types = []string{"html"} }), "not the name of an element type"},
		"negative time":  {mf(func(d *pluginv1.ContentPolicyDef) { d.TimeoutMs = -1 }), "negative"},
		"not served":     {func() *pluginv1.Manifest { m := mf(nil); m.Serves = nil; return m }(), "serves"},
		"no grant":       {func() *pluginv1.Manifest { m := mf(nil); m.Grants = nil; return m }(), "content.inspect"},
		"listed twice": {func() *pluginv1.Manifest {
			m := mf(nil)
			m.ContentPolicies = append(m.ContentPolicies, m.ContentPolicies[0])
			return m
		}(), "twice"},
	} {
		if err := checkContentPolicies(c.mf); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
