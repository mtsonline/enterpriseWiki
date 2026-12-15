package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckWorkflowExt: steps and conditions with their services, names
// once each with an English label, settings that describe an object.
func TestCheckWorkflowExt(t *testing.T) {
	def := func(name string) *pluginv1.NamedDef {
		return &pluginv1.NamedDef{Name: name, Label: &pluginv1.LocalizedText{Text: map[string]string{"en": name}},
			Config: &pluginv1.Schema{Json: `{"type": "object", "properties": {"x": {"type": "string"}}}`}}
	}
	mf := func(f func(*pluginv1.Manifest)) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Id: "example.test", Serves: []string{ServesWorkflowSteps, ServesWorkflowConditions},
			WorkflowSteps: []*pluginv1.NamedDef{def("stamp")}, WorkflowConditions: []*pluginv1.NamedDef{def("valid")}}
		if f != nil {
			f(m)
		}
		return m
	}
	steps, conds, err := checkWorkflowExt(mf(nil))
	if err != nil || steps["stamp"] == nil || conds["valid"] == nil {
		t.Fatalf("good blocks: %v %v %v", steps, conds, err)
	}
	for name, c := range map[string]struct {
		mf   *pluginv1.Manifest
		want string
	}{
		"steps not served": {mf(func(m *pluginv1.Manifest) { m.Serves = []string{ServesWorkflowConditions} }), "WorkflowSteps"},
		"conds not served": {mf(func(m *pluginv1.Manifest) { m.Serves = []string{ServesWorkflowSteps} }), "WorkflowConditions"},
		"no label":         {mf(func(m *pluginv1.Manifest) { m.WorkflowSteps[0].Label = nil }), "label in English"},
		"bad name":         {mf(func(m *pluginv1.Manifest) { m.WorkflowSteps[0].Name = "Stamp" }), "a name of"},
		"not object": {mf(func(m *pluginv1.Manifest) {
			m.WorkflowConditions[0].Config = &pluginv1.Schema{Json: `{"type": "string"}`}
		}), "describe an object"},
		"icon":  {mf(func(m *pluginv1.Manifest) { m.WorkflowSteps[0].Icon = "x.svg" }), "not offered"},
		"twice": {mf(func(m *pluginv1.Manifest) { m.WorkflowSteps = append(m.WorkflowSteps, def("stamp")) }), "twice"},
	} {
		if _, _, err := checkWorkflowExt(c.mf); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
