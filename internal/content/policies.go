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

// PolicyKindPlugin is the kind of a check of content a plugin keeps
// itself; Type is its content kind ("<plugin>.<name>").
const PolicyKindPlugin = "plugin_content"

// PolicyKindForm is the kind of a check of the answers to a form (core
// plugin content.forms); Type is the element type of the form, ElementID
// the form, Body {"text": …} the answers as "label: value" lines.
const PolicyKindForm = "form_answers"

// PolicyKindRegistration is the kind of a check of the note of a
// registration for an event (core plugin content.events); ElementID is the
// calendar, Title the event, Body {"text": …} the note.
const PolicyKindRegistration = "event_registration"

// PolicyCheck is what the policies are asked about.
type PolicyCheck struct {
	// Kind is "element", "comment", PolicyKindForm, PolicyKindRegistration or PolicyKindPlugin; "properties" when only the
	// properties of a page change (the policies are asked for the
	// properties they set, their verdict on the unchanged content stops
	// nothing).
	Kind       string
	ElementID  int64 // 0: a page not created yet
	CategoryID int64
	Type       string // the element type (of the page a comment is on)
	Lang       string
	Title      string
	// Body is the normalised body of the page, or {"text": …} of a comment.
	Body json.RawMessage
	// Properties are the values of the properties of the page after the
	// save (stored values with what the save changes), for policies that
	// set properties (each policy sees only the keys it may set).
	Properties map[string]json.RawMessage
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

// PolicySet is a value of a property a policy sets (sets_properties) and
// the administration lets it set.
type PolicySet struct {
	Plugin      string            `json:"plugin"`
	PluginNames map[string]string `json:"plugin_names"`
	Policy      string            `json:"policy"`
	Labels      map[string]string `json:"labels"`
	Key         string            `json:"key"`
	Value       json.RawMessage   `json:"value"`
	// Create: the property may be defined in the category of the page if
	// it is missing there.
	Create bool `json:"-"`
}

// PolicyAnswer is what the policies answer about a change: the answers
// that did not simply allow, and the properties they set.
type PolicyAnswer struct {
	Findings []PolicyFinding
	Sets     []PolicySet
}

// PolicySource asks the content policies of extensions (SDK plugins).
type PolicySource interface {
	CheckPolicies(ctx context.Context, c PolicyCheck) PolicyAnswer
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
// log in its transaction (nothing when all allowed), and the properties
// the policies set.
type PolicyNote struct {
	findings []PolicyFinding
	override string
	sets     []PolicySet
	// applied: the properties set and skipped, filled by the field of the
	// properties when the save is checked (see PolicyPropertiesFrom).
	applied *PolicyProperties
}

// Log writes the note for the object saved (entity, id) with q, inside
// the transaction of the save.
func (n PolicyNote) Log(ctx context.Context, q db.Querier, entity string, id int64) error {
	if n.applied != nil && (len(n.applied.Changed) > 0 || len(n.applied.Skipped) > 0) {
		if err := audit.Log(ctx, q, "content.policy_properties", entity, id, nil, map[string]any{"changed": n.applied.Changed, "skipped": n.applied.Skipped}); err != nil {
			return err
		}
	}
	return n.logFindings(ctx, q, entity, id, nil)
}

// LogPluginContent writes the note for content of a plugin (its content
// kind and the plugin's object it belongs to, "" if none), outside a
// transaction of the wiki: the plugin stores the content itself.
func (n PolicyNote) LogPluginContent(ctx context.Context, q db.Querier, kind, object string) error {
	return n.logFindings(ctx, q, kind, 0, map[string]any{"object": object})
}

// logFindings writes the accepted warnings or the override (nothing when
// all allowed), with extra details.
func (n PolicyNote) logFindings(ctx context.Context, q db.Querier, entity string, id int64, extra map[string]any) error {
	if len(n.findings) == 0 {
		return nil
	}
	action := "content.policy_warning_accepted"
	if n.override != "" {
		action = "content.policy_overridden"
	}
	details := map[string]any{"findings": n.findings, "reason": n.override}
	for k, v := range extra {
		details[k] = v
	}
	return audit.Log(ctx, q, action, entity, id, nil, details)
}

// Properties are the properties the policies set or skipped in the save
// (nil: none).
func (n PolicyNote) Properties() *PolicyProperties {
	if n.applied == nil || (len(n.applied.Changed) == 0 && len(n.applied.Skipped) == 0) {
		return nil
	}
	return n.applied
}

// PolicyPropertyChange is a property a policy set in a save: the value
// before (stored or entered by the person; null: none) and after.
type PolicyPropertyChange struct {
	Key         string            `json:"key"`
	Label       string            `json:"label"`
	Old         json.RawMessage   `json:"old"`
	New         json.RawMessage   `json:"new"`
	Plugin      string            `json:"plugin"`
	PluginNames map[string]string `json:"plugin_names"`
	Policy      string            `json:"policy"`
	Labels      map[string]string `json:"labels"`
}

// PolicyPropertySkip is a property a policy wanted to set that was not
// set: "missing" (not defined for the page), "invalid" (the value does not
// fit the property) or "computed".
type PolicyPropertySkip struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
	Plugin string `json:"plugin"`
	Policy string `json:"policy"`
}

// PolicyProperties collects what the policies did to the properties of a
// save.
type PolicyProperties struct {
	Sets    []PolicySet            `json:"-"`
	Changed []PolicyPropertyChange `json:"changed"`
	Skipped []PolicyPropertySkip   `json:"skipped"`
}

type policyPropertiesKey struct{}

// withPolicyProperties gives the field of the properties the values the
// policies set (and where to note what it did with them).
func withPolicyProperties(ctx context.Context, n *PolicyNote) context.Context {
	if len(n.sets) == 0 {
		return ctx
	}
	n.applied = &PolicyProperties{Sets: n.sets, Changed: []PolicyPropertyChange{}, Skipped: []PolicyPropertySkip{}}
	return context.WithValue(ctx, policyPropertiesKey{}, n.applied)
}

// PolicyPropertiesFrom returns the values the content policies set in the
// save of ctx (nil: none). The field of the properties applies them over
// what the person entered, without the person's rights on the property
// (the administration let the plugin set it), and notes each change and
// each value it skipped.
func PolicyPropertiesFrom(ctx context.Context) *PolicyProperties {
	p, _ := ctx.Value(policyPropertiesKey{}).(*PolicyProperties)
	return p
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
	answer := src.CheckPolicies(ctx, c)
	findings := answer.Findings
	if c.Kind != "element" {
		answer.Sets = nil // only pages have properties
	}
	if len(findings) == 0 {
		return PolicyNote{sets: answer.Sets}, nil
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
		return PolicyNote{findings: findings, override: reason, sets: answer.Sets}, nil
	case refused:
		return PolicyNote{}, &apperr.Error{Status: policyRefusedStatus, Code: "policy_refused", Msg: "a content policy refuses this change", Detail: string(detail)}
	case !d.AcceptWarnings && d.OverrideReason == "":
		return PolicyNote{}, &apperr.Error{Status: policyWarningStatus, Code: "policy_warning", Msg: "a content policy warns about this change; send it again to save it anyway", Detail: string(detail)}
	}
	return PolicyNote{findings: findings, sets: answer.Sets}, nil
}

// IsPolicyStop reports whether err is a content policy stopping a save
// (a refusal or a warning not accepted).
func IsPolicyStop(err error) bool {
	var e *apperr.Error
	return errors.As(err, &e) && (e.Code == "policy_refused" || e.Code == "policy_warning")
}

// PolicyPropertiesFor asks the content policies that set properties
// about a change of only the properties of a page (sent: the value of the
// field of the properties), with the stored title and body. The returned
// ctx carries their values for the field of the properties, which applies
// them over what the person entered; the note writes them to the audit
// log in the transaction of the change. The content does not change, so
// nothing is refused or warned about here.
func (s *Service) PolicyPropertiesFor(ctx context.Context, elementID int64, sent json.RawMessage) (context.Context, *PolicyNote, error) {
	s.mu.Lock()
	src := s.policies
	s.mu.Unlock()
	note := &PolicyNote{}
	if src == nil {
		return ctx, note, nil
	}
	c := PolicyCheck{Kind: "properties", ElementID: elementID}
	// acl: the caller checked the right to edit the page
	err := s.pool.QueryRow(ctx, `SELECT e.category_id, e.type, r.lang, r.title, r.body FROM elements e
		JOIN element_revisions r ON r.element_id=e.id AND r.lang=e.original_lang
		WHERE e.id=$1 AND e.deleted_at IS NULL ORDER BY r.rev DESC LIMIT 1`, elementID).Scan(&c.CategoryID, &c.Type, &c.Lang, &c.Title, &c.Body)
	if err != nil {
		return nil, nil, apperr.NotFound("element")
	}
	c.Properties = s.policyProperties(ctx, elementID, map[string]json.RawMessage{policyPropertyField: sent})
	note.sets = src.CheckPolicies(ctx, c).Sets
	return withPolicyProperties(ctx, note), note, nil
}

// PolicyPropertyReader is an ElementField that tells the content policies
// the values of the properties of a page after a save: the stored values
// (elementID 0: none yet) with what the save sends (sent, the value of
// the field; nil: nothing).
type PolicyPropertyReader interface {
	PolicyPropertyValues(ctx context.Context, elementID int64, sent json.RawMessage) (map[string]json.RawMessage, error)
}

// policyProperties are the values of the properties of a page after a
// save, for the policies (nil when no field tells them).
func (s *Service) policyProperties(ctx context.Context, elementID int64, fields map[string]json.RawMessage) map[string]json.RawMessage {
	s.mu.Lock()
	src := s.policies
	f, ok := s.fields[policyPropertyField]
	s.mu.Unlock()
	if src == nil || !ok || (s.enabled != nil && !s.enabled(f.plugin)) {
		return nil
	}
	r, ok := f.f.(PolicyPropertyReader)
	if !ok {
		return nil
	}
	vals, err := r.PolicyPropertyValues(ctx, elementID, fields[policyPropertyField])
	if err != nil {
		return nil
	}
	return vals
}

// withPolicyView adds to a view returned by a save what the policies did
// to the properties.
func withPolicyView(v *ElementView, err error, n PolicyNote) (*ElementView, error) {
	if err == nil && v != nil {
		v.PolicyProperties = n.Properties()
	}
	return v, err
}

// hasField reports whether the field id is registered and its plugin on.
func (s *Service) hasField(id string) bool {
	s.mu.Lock()
	f, ok := s.fields[id]
	s.mu.Unlock()
	return ok && (s.enabled == nil || s.enabled(f.plugin))
}

// policyPropertyField is the field of the properties of pages.
const policyPropertyField = "core.properties"

// elementPolicyCheck is the check of the title, body and properties of a page.
func elementPolicyCheck(id, category int64, typ, lang, title string, body json.RawMessage, props map[string]json.RawMessage) PolicyCheck {
	return PolicyCheck{Kind: "element", ElementID: id, CategoryID: category, Type: typ, Lang: lang, Title: title, Body: body, Properties: props}
}
