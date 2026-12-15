package sdkplugins

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Workflow triggers of SDK plugins (manifest: workflow_triggers, serves
// WorkflowTriggers). A workflow chooses such a trigger like its own ones;
// the workflow plugin asks the plugin (Poll) at the declared interval, on
// one node, and starts one case per new match with the rights of the
// person who saved the workflow. Each match starts a case, so the plugin
// needs the grant workflow.run (contract), confirmed at the installation
// (or in plugins.sdk_dev); without it its triggers are not offered and not
// asked. A trigger without an interval (the plugin starts cases itself
// with its own account) is refused: the plugin account has no rights to
// start cases yet.

// ServesWorkflowTriggers is the extension service of workflow triggers.
const ServesWorkflowTriggers = "WorkflowTriggers"

// GrantWorkflowRun is the grant a plugin needs for workflow triggers: its
// matches start cases.
const GrantWorkflowRun = "workflow.run"

// Bounds of the interval at which the host asks a plugin for matches: not
// more often than once a minute (each poll may start cases), at least once
// a day.
const (
	workflowPollMin = 60
	workflowPollMax = 86400
)

// WorkflowTrigger is a declared trigger of a usable plugin.
type WorkflowTrigger struct {
	Plugin string
	Def    *pluginv1.WorkflowTriggerDef
	// Schema checks its configuration (nil: it has none).
	Schema *jsonschema.Schema
}

// ID is the type of the trigger in a workflow.
func (w WorkflowTrigger) ID() string { return w.Plugin + "." + w.Def.GetTrigger().GetName() }

// checkWorkflowTriggers: like steps (names once each, an English label,
// config the schema of an object, no patterns, icon or preview), the
// service is served, and each trigger is polled at 60 s to one day.
func checkWorkflowTriggers(mf *pluginv1.Manifest) (map[string]*jsonschema.Schema, error) {
	defs := mf.GetWorkflowTriggers()
	if len(defs) == 0 {
		return nil, nil
	}
	if len(defs) > workflowExtMax {
		return nil, fmt.Errorf("workflow_triggers: at most %d", workflowExtMax)
	}
	if !slices.Contains(mf.GetServes(), ServesWorkflowTriggers) {
		return nil, fmt.Errorf("workflow_triggers need serves: [%s]", ServesWorkflowTriggers)
	}
	if !slices.ContainsFunc(mf.GetGrants(), func(g *pluginv1.Grant) bool { return g.GetKey() == GrantWorkflowRun }) {
		return nil, fmt.Errorf("workflow_triggers need the grant %s (their matches start cases)", GrantWorkflowRun)
	}
	out := map[string]*jsonschema.Schema{}
	seen := map[string]bool{}
	for _, t := range defs {
		d := t.GetTrigger()
		name := d.GetName()
		switch {
		case !propertyTypeRe.MatchString(name):
			return nil, fmt.Errorf("workflow_triggers %q: a name of lower-case letters, digits and _ (at most 40)", name)
		case seen[name]:
			return nil, fmt.Errorf("workflow_triggers %s is listed twice", name)
		case d.GetLabel().GetText()["en"] == "":
			return nil, fmt.Errorf("workflow_triggers %s: a label in English is required", name)
		case len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetPreview():
			return nil, fmt.Errorf("workflow_triggers %s: patterns, icon and preview are not offered", name)
		case t.GetPollSeconds() == 0:
			return nil, fmt.Errorf("workflow_triggers %s: poll_seconds is required; starting cases from the plugin itself is not offered yet", name)
		case t.GetPollSeconds() < workflowPollMin || t.GetPollSeconds() > workflowPollMax:
			return nil, fmt.Errorf("workflow_triggers %s: poll_seconds from %d to %d", name, workflowPollMin, workflowPollMax)
		}
		text := d.GetConfig().GetJson()
		s, err := compileSchema(text)
		if err != nil {
			return nil, fmt.Errorf("workflow_triggers %s: config: %w", name, err)
		}
		if s != nil {
			var top struct {
				Type string `json:"type"`
			}
			if json.Unmarshal([]byte(text), &top) != nil || top.Type != "object" {
				return nil, fmt.Errorf("workflow_triggers %s: config must describe an object", name)
			}
		}
		seen[name] = true
		out[name] = s
	}
	return out, nil
}

// WorkflowTriggers lists the workflow triggers of the usable plugins whose
// grant workflow.run was confirmed.
func (m *Manager) WorkflowTriggers() []WorkflowTrigger {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []WorkflowTrigger
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || !slices.Contains(e.info.Grants, GrantWorkflowRun) {
			continue
		}
		for _, d := range e.manifest.GetWorkflowTriggers() {
			out = append(out, WorkflowTrigger{Plugin: e.info.ID, Def: d, Schema: e.workflowTrigs[d.GetTrigger().GetName()]})
		}
	}
	return out
}

// Poll asks the plugin for new matches of one of its workflow triggers.
func (m *Manager) Poll(ctx context.Context, pluginID string, req *pluginv1.PollRequest) (*pluginv1.PollResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.Poll(ctx, req)
}
