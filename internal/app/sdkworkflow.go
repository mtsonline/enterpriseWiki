package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Workflow steps, conditions and triggers of SDK plugins
// (content.WorkflowExtSource): the workflow plugin runs steps and
// conditions in its worker with the rights of the step; the plugin gets
// the configuration (texts of the workflow editor typed by the block's
// schema and checked against it), the data of the case and a call token of
// the person the step acts for. Waiting for something outside is not
// offered yet: a step that answers so fails. Triggers are polled without a
// person; their answer is checked here (count, ids, data, cursor) before
// the workflow plugin starts cases with the definer's rights.

const (
	// workflowExtTimeout is the time for one step or condition (it runs
	// in the transaction of the case, like a webhook).
	workflowExtTimeout = 10 * time.Second
	// workflowExtOutput is the largest output of a step and the largest
	// data of a match of a trigger.
	workflowExtOutput = 64 << 10
	// workflowPollMatches is the most matches of one poll; the rest comes
	// with the next one (the cursor).
	workflowPollMatches = 100
	// workflowPollCursor is the longest cursor a plugin keeps with the wiki.
	workflowPollCursor = 4096
	// workflowMatchID is the longest id of a match.
	workflowMatchID = 200
)

// errWorkflowExtRetry: the plugin asked to try again (or did not answer).
var errWorkflowExtRetry = errors.New("the extension asks to try again later")

type sdkWorkflow struct{ a *App }

func (s sdkWorkflow) trigger(id string) (sdkplugins.WorkflowTrigger, bool) {
	if s.a.Instance == nil || s.a.Instance.SDK == nil {
		return sdkplugins.WorkflowTrigger{}, false
	}
	for _, w := range s.a.Instance.SDK.WorkflowTriggers() {
		if w.ID() == id {
			return w, true
		}
	}
	return sdkplugins.WorkflowTrigger{}, false
}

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
	for _, w := range s.a.Instance.SDK.WorkflowTriggers() {
		d := w.Def.GetTrigger()
		out = append(out, content.WorkflowExtType{ID: w.ID(), Kind: "trigger", Labels: d.GetLabel().GetText(), Params: schemaParams(d.GetConfig().GetJson()),
			PollSeconds: w.Def.GetPollSeconds()})
	}
	return out
}

// blockConfig types the texts of the editor by the schema of a block (id, its
// schema text and the compiled schema) and checks them.
func blockConfig(id, schemaText string, schema *jsonschema.Schema, texts map[string]string) (string, error) {
	if schema == nil {
		if len(texts) > 0 {
			return "", fmt.Errorf("%s has no settings", id)
		}
		return "{}", nil
	}
	raw, err := paramsJSON(schemaText, texts)
	if err != nil {
		return "", err
	}
	var v any
	if json.Unmarshal(raw, &v) != nil || schema.Validate(v) != nil {
		return "", fmt.Errorf("the settings of %s do not fit its form", id)
	}
	return string(raw), nil
}

// PollWorkflowTrigger asks a trigger of an SDK plugin for new matches. A
// plugin that is gone or does not answer is an error (the workflow plugin
// asks again at the next interval, with the same cursor); an answer that
// breaks the rules (too many matches, an id that is empty, too long or has
// control characters, data that is not a JSON object of at most 64 KB, a
// cursor longer than 4 KB) is refused as a whole, so no case starts from
// it.
func (s sdkWorkflow) PollWorkflowTrigger(ctx context.Context, c content.WorkflowPollCall) (content.WorkflowPollResult, error) {
	w, ok := s.trigger(c.Type)
	if !ok {
		return content.WorkflowPollResult{}, fmt.Errorf("no usable extension offers the trigger %s", c.Type)
	}
	cfg, err := blockConfig(w.ID(), w.Def.GetTrigger().GetConfig().GetJson(), w.Schema, c.Config)
	if err != nil {
		return content.WorkflowPollResult{}, err
	}
	tctx, cancel := context.WithTimeout(ctx, workflowExtTimeout)
	defer cancel()
	res, err := s.a.Instance.SDK.Poll(tctx, w.Plugin, &pluginv1.PollRequest{Trigger: w.Def.GetTrigger().GetName(), ConfigJson: cfg, Cursor: c.Cursor, Site: s.a.Site, Workflow: elementRef(c.WorkflowID)})
	if err != nil {
		return content.WorkflowPollResult{}, fmt.Errorf("the extension did not answer: %w", err)
	}
	return checkPoll(res)
}

// checkPoll checks the answer of a trigger (see PollWorkflowTrigger).
func checkPoll(res *pluginv1.PollResponse) (content.WorkflowPollResult, error) {
	if len(res.GetMatches()) > workflowPollMatches {
		return content.WorkflowPollResult{}, fmt.Errorf("the extension answered with more than %d matches", workflowPollMatches)
	}
	if len(res.GetCursor()) > workflowPollCursor || !utf8.ValidString(res.GetCursor()) {
		return content.WorkflowPollResult{}, fmt.Errorf("the extension answered with a cursor that is not text of at most %d bytes", workflowPollCursor)
	}
	out := content.WorkflowPollResult{Cursor: res.GetCursor(), Matches: make([]content.WorkflowMatch, 0, len(res.GetMatches()))}
	for _, m := range res.GetMatches() {
		id := m.GetId()
		if id == "" || utf8.RuneCountInString(id) > workflowMatchID || !utf8.ValidString(id) || strings.ContainsFunc(id, unicode.IsControl) {
			return content.WorkflowPollResult{}, fmt.Errorf("the extension answered with a match without a valid id (1 to %d characters, no control characters)", workflowMatchID)
		}
		data := map[string]any{}
		if d := m.GetDataJson(); d != "" {
			if len(d) > workflowExtOutput || json.Unmarshal([]byte(d), &data) != nil || data == nil {
				return content.WorkflowPollResult{}, fmt.Errorf("the extension answered with data that is not a JSON object of at most 64 KB (match %s)", id)
			}
		}
		out.Matches = append(out.Matches, content.WorkflowMatch{ID: id, Data: data})
	}
	return out, nil
}

// RunWorkflowExt runs a step or condition of an SDK plugin.
func (s sdkWorkflow) RunWorkflowExt(ctx context.Context, c content.WorkflowExtCall) (content.WorkflowExtResult, error) {
	w, ok := s.ext(c.Type)
	if !ok {
		return content.WorkflowExtResult{}, fmt.Errorf("no usable extension offers %s", c.Type)
	}
	cfg, err := blockConfig(w.ID(), w.Def.GetConfig().GetJson(), w.Schema, c.Config)
	if err != nil {
		return content.WorkflowExtResult{Failed: true, Message: err.Error()}, nil
	}
	data, _ := json.Marshal(c.Data)
	trigger := ""
	if len(c.Trigger) > 0 {
		b, _ := json.Marshal(c.Trigger)
		trigger = string(b)
	}
	p := identity.From(ctx)
	wf := &pluginv1.WorkflowContext{Case: &pluginv1.ObjectRef{Kind: "workflow.process.case", Id: strconv.FormatInt(c.CaseID, 10)}, Workflow: elementRef(c.WorkflowID), DataJson: string(data),
		TriggerJson: trigger}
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
