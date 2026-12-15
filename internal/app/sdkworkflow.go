package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Workflow steps and conditions of SDK plugins (content.WorkflowExtSource):
// the workflow plugin runs them in its worker with the rights of the step;
// the plugin gets the configuration (texts of the workflow editor typed by
// the block's schema and checked against it), the data of the case and a
// call token of the person the step acts for. Waiting for something
// outside is not offered yet: a step that answers so fails.

const (
	// workflowExtTimeout is the time for one step or condition (it runs
	// in the transaction of the case, like a webhook).
	workflowExtTimeout = 10 * time.Second
	// workflowExtOutput is the largest output of a step.
	workflowExtOutput = 64 << 10
)

// errWorkflowExtRetry: the plugin asked to try again (or did not answer).
var errWorkflowExtRetry = errors.New("the extension asks to try again later")

type sdkWorkflow struct{ a *App }

func (s sdkWorkflow) ext(id string) (sdkplugins.WorkflowExt, bool) {
	if s.a.Instance == nil || s.a.Instance.SDK == nil {
		return sdkplugins.WorkflowExt{}, false
	}
	for _, w := range s.a.Instance.SDK.WorkflowExts() {
		if w.ID() == id {
			return w, true
		}
	}
	return sdkplugins.WorkflowExt{}, false
}

// WorkflowExtTypes lists the steps and conditions of the usable SDK plugins.
func (s sdkWorkflow) WorkflowExtTypes() []content.WorkflowExtType {
	out := []content.WorkflowExtType{}
	if s.a.Instance == nil || s.a.Instance.SDK == nil {
		return out
	}
	for _, w := range s.a.Instance.SDK.WorkflowExts() {
		kind := "step"
		if w.Condition {
			kind = "condition"
		}
		out = append(out, content.WorkflowExtType{ID: w.ID(), Kind: kind, Labels: w.Def.GetLabel().GetText(), Params: schemaParams(w.Def.GetConfig().GetJson())})
	}
	return out
}

// config types the texts of the editor by the schema and checks them.
func (s sdkWorkflow) config(w sdkplugins.WorkflowExt, texts map[string]string) (string, error) {
	if w.Schema == nil {
		if len(texts) > 0 {
			return "", fmt.Errorf("%s has no settings", w.ID())
		}
		return "{}", nil
	}
	raw, err := paramsJSON(w.Def.GetConfig().GetJson(), texts)
	if err != nil {
		return "", err
	}
	var v any
	if json.Unmarshal(raw, &v) != nil || w.Schema.Validate(v) != nil {
		return "", fmt.Errorf("the settings of %s do not fit its form", w.ID())
	}
	return string(raw), nil
}

// RunWorkflowExt runs a step or condition of an SDK plugin.
func (s sdkWorkflow) RunWorkflowExt(ctx context.Context, c content.WorkflowExtCall) (content.WorkflowExtResult, error) {
	w, ok := s.ext(c.Type)
	if !ok {
		return content.WorkflowExtResult{}, fmt.Errorf("no usable extension offers %s", c.Type)
	}
	cfg, err := s.config(w, c.Config)
	if err != nil {
		return content.WorkflowExtResult{Failed: true, Message: err.Error()}, nil
	}
	data, _ := json.Marshal(c.Data)
	p := identity.From(ctx)
	wf := &pluginv1.WorkflowContext{Case: &pluginv1.ObjectRef{Kind: "workflow.process.case", Id: strconv.FormatInt(c.CaseID, 10)}, Workflow: elementRef(c.WorkflowID), DataJson: string(data)}
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: s.a.Site, Language: policyLanguage(p, ""), Identity: p}
	tctx, cancel := context.WithTimeout(ctx, workflowExtTimeout)
	defer cancel()
	if w.Condition {
		res, err := s.a.Instance.SDK.Evaluate(tctx, w.Plugin, &pluginv1.EvaluateRequest{Workflow: wf, Condition: w.Def.GetName(), ConfigJson: cfg}, call)
		if err != nil {
			return content.WorkflowExtResult{}, fmt.Errorf("%w: %v", errWorkflowExtRetry, err)
		}
		return content.WorkflowExtResult{Result: res.GetResult()}, nil
	}
	res, err := s.a.Instance.SDK.RunStep(tctx, w.Plugin, &pluginv1.RunStepRequest{Workflow: wf, Step: w.Def.GetName(), ConfigJson: cfg,
		IdempotencyKey: c.Key, Attempt: int32(min(c.Attempt, 1000))}, call) // #nosec G115 -- bounded
	if err != nil {
		return content.WorkflowExtResult{}, fmt.Errorf("%w: %v", errWorkflowExtRetry, err)
	}
	msg := cutRunes(strings.TrimSpace(strings.ToValidUTF8(res.GetMessage(), "")), 300)
	switch res.GetResult() {
	case pluginv1.RunStepResponse_RESULT_DONE:
		out := map[string]any{}
		if o := res.GetOutputJson(); o != "" {
			if len(o) > workflowExtOutput || json.Unmarshal([]byte(o), &out) != nil {
				return content.WorkflowExtResult{Failed: true, Message: "the extension answered with output that is not a JSON object of at most 64 KB"}, nil
			}
		}
		return content.WorkflowExtResult{Output: out, Message: msg}, nil
	case pluginv1.RunStepResponse_RESULT_FAILED:
		return content.WorkflowExtResult{Failed: true, Message: msg}, nil
	case pluginv1.RunStepResponse_RESULT_WAITING:
		return content.WorkflowExtResult{Failed: true, Message: "waiting for something outside is not offered for steps of extensions yet"}, nil
	}
	if msg == "" {
		return content.WorkflowExtResult{}, errWorkflowExtRetry
	}
	return content.WorkflowExtResult{}, fmt.Errorf("%w: %s", errWorkflowExtRetry, msg)
}
