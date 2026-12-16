package sdkplugins

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Workflow steps and conditions of SDK plugins (manifest: workflow_steps,
// serves WorkflowSteps; workflow_conditions, serves WorkflowConditions).
// The workflow plugin runs them in its worker with the rights of the step
// (a call token of the definer or starter); their configuration is checked
// against config (the schema of an object) before the plugin sees it.
// Waiting for something outside (RESULT_WAITING) is refused until the
// wiki offers a way for the plugin to continue the case.

// Extension services of workflow building blocks.
const (
	ServesWorkflowSteps      = "WorkflowSteps"
	ServesWorkflowConditions = "WorkflowConditions"
)

// workflowExtMax is the most steps (and conditions) a plugin declares.
const workflowExtMax = 20

// WorkflowExt is a declared step or condition of a usable plugin.
type WorkflowExt struct {
	Plugin    string
	Def       *pluginv1.NamedDef
	Condition bool
	// Schema checks its configuration (nil: it has none).
	Schema *jsonschema.Schema
}

// ID is the type of the block in a workflow.
func (w WorkflowExt) ID() string { return w.Plugin + "." + w.Def.GetName() }

// checkWorkflowExt: names once each, a label in English, config the schema
// of an object; patterns, icon and preview refused; output is kept for
// documentation; each list needs its service.
func checkWorkflowExt(mf *pluginv1.Manifest) (steps, conds map[string]*jsonschema.Schema, err error) {
	check := func(field, serves string, defs []*pluginv1.NamedDef) (map[string]*jsonschema.Schema, error) {
		if len(defs) == 0 {
			return nil, nil
		}
		if len(defs) > workflowExtMax {
			return nil, fmt.Errorf("%s: at most %d", field, workflowExtMax)
		}
		if !slices.Contains(mf.GetServes(), serves) {
			return nil, fmt.Errorf("%s need serves: [%s]", field, serves)
		}
		out := map[string]*jsonschema.Schema{}
		seen := map[string]bool{}
		for _, d := range defs {
			name := d.GetName()
			switch {
			case !propertyTypeRe.MatchString(name):
				return nil, fmt.Errorf("%s %q: a name of lower-case letters, digits and _ (at most 40)", field, name)
			case seen[name]:
				return nil, fmt.Errorf("%s %s is listed twice", field, name)
			case d.GetLabel().GetText()["en"] == "":
				return nil, fmt.Errorf("%s %s: a label in English is required", field, name)
			case len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetPreview():
				return nil, fmt.Errorf("%s %s: patterns, icon and preview are not offered", field, name)
			}
			text := d.GetConfig().GetJson()
			s, err := compileSchema(text)
			if err != nil {
				return nil, fmt.Errorf("%s %s: config: %w", field, name, err)
			}
			if s != nil {
				var top struct {
					Type string `json:"type"`
				}
				if json.Unmarshal([]byte(text), &top) != nil || top.Type != "object" {
					return nil, fmt.Errorf("%s %s: config must describe an object", field, name)
				}
			}
			seen[name] = true
			out[name] = s
		}
		return out, nil
	}
	if steps, err = check("workflow_steps", ServesWorkflowSteps, mf.GetWorkflowSteps()); err != nil {
		return nil, nil, err
	}
	if conds, err = check("workflow_conditions", ServesWorkflowConditions, mf.GetWorkflowConditions()); err != nil {
		return nil, nil, err
	}
	return steps, conds, nil
}

// WorkflowExts lists the workflow steps and conditions of the usable plugins.
func (m *Manager) WorkflowExts() []WorkflowExt {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []WorkflowExt
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetWorkflowSteps() {
			out = append(out, WorkflowExt{Plugin: e.info.ID, Def: d, Schema: e.workflowSteps[d.GetName()]})
		}
		for _, d := range e.manifest.GetWorkflowConditions() {
			out = append(out, WorkflowExt{Plugin: e.info.ID, Def: d, Condition: true, Schema: e.workflowConds[d.GetName()]})
		}
	}
	return out
}

// RunStep asks the plugin to carry out one of its workflow steps, with the
// call token of the person the step acts for.
func (m *Manager) RunStep(ctx context.Context, pluginID string, req *pluginv1.RunStepRequest, c sdkhost.Call) (*pluginv1.RunStepResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.RunStep(ctx, req, c)
}

// Evaluate asks the plugin about one of its workflow conditions, with the
// call token of the person the step acts for.
func (m *Manager) Evaluate(ctx context.Context, pluginID string, req *pluginv1.EvaluateRequest, c sdkhost.Call) (*pluginv1.EvaluateResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.Evaluate(ctx, req, c)
}
