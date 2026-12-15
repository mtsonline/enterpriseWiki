package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckWorkflowTriggers: triggers with their service, names once each
// with an English label, settings that describe an object, and an interval
// from a minute to a day (none, the plugin starting cases itself, is not
// offered).
func TestCheckWorkflowTriggers(t *testing.T) {
	def := func(name string, secs int64) *pluginv1.WorkflowTriggerDef {
		return &pluginv1.WorkflowTriggerDef{PollSeconds: secs, Trigger: &pluginv1.NamedDef{Name: name, Label: &pluginv1.LocalizedText{Text: map[string]string{"en": name}},
			Config: &pluginv1.Schema{Json: `{"type": "object", "properties": {"x": {"type": "string"}}}`}}}
	}
	mf := func(f func(*pluginv1.Manifest)) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Id: "example.test", Serves: []string{ServesWorkflowTriggers}, WorkflowTriggers: []*pluginv1.WorkflowTriggerDef{def("tickets", 60)},
			Grants: []*pluginv1.Grant{{Key: GrantWorkflowRun}}}
		if f != nil {
			f(m)
		}
		return m
	}
	got, err := checkWorkflowTriggers(mf(nil))
	if err != nil || got["tickets"] == nil {
		t.Fatalf("a good trigger: %v %v", got, err)
	}
	for name, c := range map[string]struct {
		mf   *pluginv1.Manifest
		want string
	}{
		"not served":  {mf(func(m *pluginv1.Manifest) { m.Serves = nil }), "WorkflowTriggers"},
		"no grant":    {mf(func(m *pluginv1.Manifest) { m.Grants = nil }), "workflow.run"},
		"no label":    {mf(func(m *pluginv1.Manifest) { m.WorkflowTriggers[0].Trigger.Label = nil }), "label in English"},
		"bad name":    {mf(func(m *pluginv1.Manifest) { m.WorkflowTriggers[0].Trigger.Name = "Tickets" }), "a name of"},
		"no interval": {mf(func(m *pluginv1.Manifest) { m.WorkflowTriggers[0].PollSeconds = 0 }), "not offered yet"},
		"too often":   {mf(func(m *pluginv1.Manifest) { m.WorkflowTriggers[0].PollSeconds = 59 }), "from 60"},
		"too rare":    {mf(func(m *pluginv1.Manifest) { m.WorkflowTriggers[0].PollSeconds = 86401 }), "from 60"},
		"not object": {mf(func(m *pluginv1.Manifest) {
			m.WorkflowTriggers[0].Trigger.Config = &pluginv1.Schema{Json: `{"type": "string"}`}
		}), "describe an object"},
		"icon":  {mf(func(m *pluginv1.Manifest) { m.WorkflowTriggers[0].Trigger.Icon = "x.svg" }), "not offered"},
		"twice": {mf(func(m *pluginv1.Manifest) { m.WorkflowTriggers = append(m.WorkflowTriggers, def("tickets", 120)) }), "twice"},
	} {
		if _, err := checkWorkflowTriggers(c.mf); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
