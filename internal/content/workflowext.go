package content

import "context"

// Workflow building blocks of extensions (SDK plugins, manifest:
// workflow_steps, workflow_conditions and workflow_triggers): automatic
// steps and conditions the workflow plugin runs in its worker, with the
// rights the step runs with (the definer's or the starter's), and triggers
// it asks for new matches, each starting one case with the definer's
// rights.

// WorkflowExtType is a step or condition of an extension.
type WorkflowExtType struct {
	ID     string            `json:"id"`
	Kind   string            `json:"kind"` // step | condition | trigger
	Labels map[string]string `json:"labels"`
	// Params is the form of its configuration in the workflow editor.
	Params []MacroParam `json:"params"`
	// PollSeconds: how often a trigger is asked for new matches.
	PollSeconds int64 `json:"poll_seconds,omitempty"`
}

// WorkflowExtCall is one run of a step or condition of an extension.
type WorkflowExtCall struct {
	Type       string
	Config     map[string]string
	CaseID     int64
	WorkflowID int64
	// Data of the case (form answers, results of earlier steps).
	Data map[string]any
	// Trigger holds the variables of the trigger that started the case
	// (trigger.data.*, trigger.object.*; none for a case started by hand),
	// as the wiki kept them: no person of the case changes them.
	Trigger map[string]string
	// Key is the same for every try of the step in this case; Attempt
	// counts from 1.
	Key     string
	Attempt int
}

// WorkflowExtResult is the answer: a step is done (with output for later
// steps) or failed for good; a condition is true or false. A step that
// should be tried again returns an error instead.
type WorkflowExtResult struct {
	Failed  bool
	Result  bool
	Output  map[string]any
	Message string
}

// WorkflowPollCall asks a trigger of an extension for new matches.
type WorkflowPollCall struct {
	Type string
	// WorkflowID is the workflow whose trigger asks
	WorkflowID int64
	Config     map[string]string
	// Cursor is what the extension answered last time ("" at first).
	Cursor string
}

// WorkflowMatch is one new match of a trigger: ID is unique for the
// trigger (a match starts a case only once), Data goes into the case as
// trigger.data.*.
type WorkflowMatch struct {
	ID   string
	Data map[string]any
}

// WorkflowPollResult holds the new matches and the cursor for next time.
type WorkflowPollResult struct {
	Matches []WorkflowMatch
	Cursor  string
}

// WorkflowExtSource gives the workflow building blocks of extensions.
type WorkflowExtSource interface {
	WorkflowExtTypes() []WorkflowExtType
	RunWorkflowExt(ctx context.Context, c WorkflowExtCall) (WorkflowExtResult, error)
	PollWorkflowTrigger(ctx context.Context, c WorkflowPollCall) (WorkflowPollResult, error)
}

// SetWorkflowExtSource sets the source of workflow building blocks of
// extensions.
func (s *Service) SetWorkflowExtSource(src WorkflowExtSource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workflowExt = src
}

// WorkflowExtSource returns the source of workflow building blocks of
// extensions (nil: none).
func (s *Service) WorkflowExtSource() WorkflowExtSource {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workflowExt
}
