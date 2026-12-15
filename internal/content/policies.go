package content

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Content policies (plan plan-sdk-inhaltsrichtlinien-technik.md): checks
// of extensions before the title and body of a page or a comment are saved.
// They are asked before the transaction; a refusal stops the save (the
// editor keeps the text, a draft stays a draft), a warning stops it until
// the person sends it again accepting the warnings, and only an
// administrator may override a refusal, with a reason. Both are noted in
// the audit log in the transaction of the save.

// PolicyCheck is what the policies are asked about.
type PolicyCheck struct {
	// Kind is "element" or "comment".
	Kind       string
	ElementID  int64 // 0: a page not created yet
	CategoryID int64
	Type       string // the element type (of the page a comment is on)
	Lang       string
	Title      string
	// Body is the normalised body of the page, or {"text": …} of a comment.
	Body json.RawMessage
}

// PolicyFinding is the answer of one policy that did not simply allow.
type PolicyFinding struct {
	Plugin string            `json:"plugin"`
	Policy string            `json:"policy"`
	Labels map[string]string `json:"labels"`
	// Refuse: the change is refused (by the policy, or because it did not
	// answer and the administration refuses then); else a warning.
	Refuse bool `json:"refuse"`
	// Failed: the policy did not answer (in time or validly).
	Failed   bool     `json:"failed,omitempty"`
	Messages []string `json:"messages"`
}

// PolicySource asks the content policies of extensions (SDK plugins).
type PolicySource interface {
	CheckPolicies(ctx context.Context, c PolicyCheck) []PolicyFinding
}

// SetPolicySource sets the source of content policies (the app, nil: none).
func (s *Service) SetPolicySource(src PolicySource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policies = src
}

// PolicyDecision is how the person who saves answers the policies: send
// again accepting the warnings, or (administrators) override a refusal
// with a reason. The API takes them as "accept_warnings" and
// "override_policy" with a save.
type PolicyDecision struct {
	AcceptWarnings bool   `json:"accept_warnings,omitempty"`
	OverrideReason string `json:"override_policy,omitempty"`
}

type policyDecisionKey struct{}

// WithPolicyDecision returns ctx carrying d for the saves made with it.
func WithPolicyDecision(ctx context.Context, d PolicyDecision) context.Context {
	return context.WithValue(ctx, policyDecisionKey{}, d)
}

// withDecision adds the decision of an input to ctx (one given with the
// input wins over one of ctx).
func withDecision(ctx context.Context, d PolicyDecision) context.Context {
	if d == (PolicyDecision{}) {
		return ctx
	}
	return WithPolicyDecision(ctx, d)
}

func policyDecisionFrom(ctx context.Context) PolicyDecision {
	d, _ := ctx.Value(policyDecisionKey{}).(PolicyDecision)
	return d
}

// minOverrideReason is the shortest reason to override a refusal.
const minOverrideReason = 10

// PolicyNote is what a save that passed the policies writes to the audit
// log in its transaction (nothing when all allowed).
type PolicyNote struct {
	findings []PolicyFinding
	override string
}

// Log writes the note for the object saved (entity, id) with q, inside
// the transaction of the save.
func (n PolicyNote) Log(ctx context.Context, q db.Querier, entity string, id int64) error {
	if len(n.findings) == 0 {
		return nil
	}
	action := "content.policy_warning_accepted"
	if n.override != "" {
		action = "content.policy_overridden"
	}
	return audit.Log(ctx, q, action, entity, id, nil, map[string]any{"findings": n.findings, "reason": n.override})
}

// policyErrorStatus: a refusal is 422 (the request is understood, the
// content is not accepted), a warning 409 (send again to accept).
const (
	policyRefusedStatus = http.StatusUnprocessableEntity
	policyWarningStatus = http.StatusConflict
)

// CheckPolicies asks the content policies about c and applies the
// decision of ctx: an error with the findings (as JSON in its detail) if
// the save must stop, else the note for the audit log of the save.
func (s *Service) CheckPolicies(ctx context.Context, c PolicyCheck) (PolicyNote, error) {
	s.mu.Lock()
	src := s.policies
	s.mu.Unlock()
	if src == nil {
		return PolicyNote{}, nil
	}
	findings := src.CheckPolicies(ctx, c)
	if len(findings) == 0 {
		return PolicyNote{}, nil
	}
	d := policyDecisionFrom(ctx)
	refused := false
	for _, f := range findings {
		refused = refused || f.Refuse
	}
	detail, _ := json.Marshal(map[string]any{"findings": findings})
	switch {
	case refused && d.OverrideReason != "":
		if !identity.From(ctx).Admin() {
			return PolicyNote{}, apperr.Forbidden("only an administrator can override a content policy")
		}
		reason := strings.TrimSpace(d.OverrideReason)
		if utf8.RuneCountInString(reason) < minOverrideReason || utf8.RuneCountInString(reason) > 1000 {
			return PolicyNote{}, apperr.BadRequest("give a reason of %d to 1000 characters to override a content policy", minOverrideReason)
		}
		return PolicyNote{findings: findings, override: reason}, nil
	case refused:
		return PolicyNote{}, &apperr.Error{Status: policyRefusedStatus, Code: "policy_refused", Msg: "a content policy refuses this change", Detail: string(detail)}
	case !d.AcceptWarnings && d.OverrideReason == "":
		return PolicyNote{}, &apperr.Error{Status: policyWarningStatus, Code: "policy_warning", Msg: "a content policy warns about this change; send it again to save it anyway", Detail: string(detail)}
	}
	return PolicyNote{findings: findings}, nil
}

// IsPolicyStop reports whether err is a content policy stopping a save
// (a refusal or a warning not accepted).
func IsPolicyStop(err error) bool {
	var e *apperr.Error
	return errors.As(err, &e) && (e.Code == "policy_refused" || e.Code == "policy_warning")
}

// elementPolicyCheck is the check of the title and body of a page.
func elementPolicyCheck(id, category int64, typ, lang, title string, body json.RawMessage) PolicyCheck {
	return PolicyCheck{Kind: "element", ElementID: id, CategoryID: category, Type: typ, Lang: lang, Title: title, Body: body}
}
