package content

import "context"

// Workflow building blocks of extensions (SDK plugins, manifest:
// workflow_steps and workflow_conditions): automatic steps and conditions
// the workflow plugin runs in its worker, with the rights the step runs
// with (the definer's or the starter's).

// WorkflowExtType is a step or condition of an extension.
type WorkflowExtType struct {
	ID     string            `json:"id"`
	Kind   string            `json:"kind"` // step | condition
	Labels map[string]string `json:"labels"`
	// Params is the form of its configuration in the workflow editor.
	Params []MacroParam `json:"params"`
}

// WorkflowExtCall is one run of a step or condition of an extension.
type WorkflowExtCall struct {
	Type       string
	Config     map[string]string
	CaseID     int64
	WorkflowID int64
	// Data of the case (form answers, results of earlier steps).
	Data map[string]any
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

// WorkflowExtSource gives the workflow building blocks of extensions.
type WorkflowExtSource interface {
	WorkflowExtTypes() []WorkflowExtType
	RunWorkflowExt(ctx context.Context, c WorkflowExtCall) (WorkflowExtResult, error)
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
