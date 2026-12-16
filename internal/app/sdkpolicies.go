package app

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/notify"
	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The content policies of SDK plugins (plan
// plan-sdk-inhaltsrichtlinien-technik.md), asked by the content service
// before a page or a comment is saved (content.PolicySource). Every
// policy that applies is asked at the same time, each within its time
// limit; the administration's choice for a policy decides what a policy
// that does not answer means (refuse by default). The plugin sees the
// site, the language and what is saved, but not who writes, unless the
// policy needs the person and the administration confirmed it.

// sdkPolicies is the content.PolicySource of the SDK plugins.
type sdkPolicies struct{ a *App }

const (
	// policyMessages is the most messages kept of one policy, and
	// policyMessageRunes the longest one (the plugin's text, shown as text).
	policyMessages     = 3
	policyMessageRunes = 300
)

// policyRefusedKind is the notification of a scheduled publication a
// content policy stopped (e-mails can be switched off in the profile).
const policyRefusedKind = "publish_refused"

func init() { notify.RegisterKind(policyRefusedKind, "") }

// PolicyKey is the key of a policy in config.Plugins.SDKPolicies.
func PolicyKey(plugin, policy string) string { return plugin + "/" + policy }

// CheckPolicies asks the policies that apply to c and returns the answers
// that did not simply allow, and the properties they set (only those the
// administration lets each set).
func (s sdkPolicies) CheckPolicies(ctx context.Context, c content.PolicyCheck) content.PolicyAnswer {
	if s.a.Instance == nil || s.a.Instance.SDK == nil {
		return content.PolicyAnswer{}
	}
	cfg := s.a.Config.Get()
	most := time.Duration(limits.Value(cfg, limits.SDKPolicySeconds)) * time.Second
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		out  []content.PolicyFinding
		sets []content.PolicySet
	)
	for _, p := range s.a.Instance.SDK.ContentPolicies() {
		opts := cfg.Plugins.SDKPolicies[PolicyKey(p.Plugin, p.Def.GetName())]
		if opts.Off || (len(p.Def.GetTypes()) > 0 && !slices.Contains(p.Def.GetTypes(), c.Type)) {
			continue
		}
		if c.Kind == "properties" && len(policyProperties(p, opts)) == 0 {
			continue // only the properties change: only policies that set them
		}
		wg.Add(1)
		safe.Go(s.a.Log, "content policy", func() {
			defer wg.Done()
			f, set, ok := s.ask(ctx, p, opts, c, most)
			mu.Lock()
			if ok {
				out = append(out, f)
			}
			sets = append(sets, set...)
			mu.Unlock()
		})
	}
	wg.Wait()
	// a stable order for the person and the audit log
	slices.SortFunc(out, func(x, y content.PolicyFinding) int {
		return strings.Compare(PolicyKey(x.Plugin, x.Policy), PolicyKey(y.Plugin, y.Policy))
	})
	// two policies setting the same property: the last in this order wins
	slices.SortStableFunc(sets, func(x, y content.PolicySet) int {
		return strings.Compare(PolicyKey(x.Plugin, x.Policy)+"/"+x.Key, PolicyKey(y.Plugin, y.Policy)+"/"+y.Key)
	})
	return content.PolicyAnswer{Findings: out, Sets: sets}
}

// ask asks one policy; ok is false when it allows (or did not answer and
// the administration allows then). sets are the properties it sets that
// the administration lets it set (none from a policy that did not answer
// validly, or that refuses).
func (s sdkPolicies) ask(ctx context.Context, p sdkplugins.ContentPolicy, opts config.PolicyOptions, c content.PolicyCheck, most time.Duration) (f content.PolicyFinding, sets []content.PolicySet, ok bool) {
	limit := most
	if ms := p.Def.GetTimeoutMs(); ms > 0 && time.Duration(ms)*time.Millisecond < limit {
		limit = time.Duration(ms) * time.Millisecond
	}
	tctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	pr := identity.From(ctx)
	call := sdkhost.Call{RequestID: newCallID(), Site: s.a.Site, Language: policyLanguage(pr, c.Lang), Identity: pr, Principal: PluginPrincipal(pr)}
	person := p.Def.GetNeedsPerson() && opts.WithPerson && pr != nil && pr.UserID > 0
	page := c.Kind == "element" || c.Kind == "properties"
	kind := c.Kind
	if page {
		kind = "element" // the plugin checks the page either way
	}
	req := &pluginv1.CheckContentRequest{Policy: p.Def.GetName(), Kind: kind, Type: c.Type, BodyJson: string(c.Body),
		Title: &pluginv1.LocalizedText{Text: map[string]string{c.Lang: c.Title}}}
	if c.ElementID > 0 {
		req.Element = elementRef(c.ElementID)
	}
	allowed := policyProperties(p, opts)
	if len(allowed) > 0 && page {
		// the policy sees only the properties it may set
		vals := map[string]json.RawMessage{}
		for k, v := range c.Properties {
			if allowed[k] != "" {
				vals[k] = v
			}
		}
		raw, _ := json.Marshal(vals)
		req.PropertiesJson = string(raw)
	}
	f = content.PolicyFinding{Plugin: p.Plugin, Policy: p.Def.GetName(), Labels: p.Def.GetLabel().GetText()}
	res, err := s.a.Instance.SDK.CheckContent(tctx, p.Plugin, req, call, person)
	verdict := res.GetVerdict()
	if err != nil || (verdict != pluginv1.CheckContentResponse_VERDICT_ALLOW && verdict != pluginv1.CheckContentResponse_VERDICT_WARN && verdict != pluginv1.CheckContentResponse_VERDICT_REFUSE) {
		s.a.Log.Warn("SDK plugin: a content policy did not answer", "plugin", p.Plugin, "policy", p.Def.GetName(), "err", err, "allow", opts.AllowOnFailure)
		s.a.policyFailed(ctx, p.Plugin, p.Def.GetName(), err, !opts.AllowOnFailure)
		if opts.AllowOnFailure {
			return f, nil, false
		}
		f.Refuse, f.Failed, f.Messages = true, true, []string{}
		return f, nil, true
	}
	s.a.policyAnswered(ctx, p.Plugin, p.Def.GetName())
	if verdict != pluginv1.CheckContentResponse_VERDICT_REFUSE && len(allowed) > 0 && page {
		sets = s.policySets(p, allowed, res.GetSetPropertiesJson())
	}
	if verdict == pluginv1.CheckContentResponse_VERDICT_ALLOW {
		return f, sets, false
	}
	f.Refuse = verdict == pluginv1.CheckContentResponse_VERDICT_REFUSE
	f.Messages = []string{}
	for _, m := range res.GetProblems() {
		if len(f.Messages) == policyMessages {
			break
		}
		text := strings.TrimSpace(strings.ToValidUTF8(m.GetMessage(), ""))
		if utf8.RuneCountInString(text) > policyMessageRunes {
			text = string([]rune(text)[:policyMessageRunes]) + "…"
		}
		if text != "" {
			f.Messages = append(f.Messages, text)
		}
	}
	return f, sets, true
}

// policySetMax is the largest answer of properties a policy sets.
const policySetMax = 64 << 10

// policyProperties are the properties the administration lets the policy
// set, with how ("change" or "create"); only those the policy declares.
func policyProperties(p sdkplugins.ContentPolicy, opts config.PolicyOptions) map[string]string {
	out := map[string]string{}
	for _, k := range p.Def.GetSetsProperties() {
		if m := opts.Properties[k]; m == policyPropChange || m == policyPropCreate {
			out[k] = m
		}
	}
	return out
}

// Ways the administration lets a policy set a property.
const (
	policyPropChange = "change"
	policyPropCreate = "create"
)

// policySets reads the properties a policy sets: a JSON object of at most
// 64 KB; keys the administration does not let it set are dropped (and
// logged). The values are checked against the properties when the page
// is saved.
func (s sdkPolicies) policySets(p sdkplugins.ContentPolicy, allowed map[string]string, raw string) []content.PolicySet {
	if raw == "" {
		return nil
	}
	var vals map[string]json.RawMessage
	if len(raw) > policySetMax || json.Unmarshal([]byte(raw), &vals) != nil {
		s.a.Log.Warn("SDK plugin: a content policy set properties that are no JSON object of at most 64 KB", "plugin", p.Plugin, "policy", p.Def.GetName())
		return nil
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []content.PolicySet
	for _, k := range keys {
		mode := allowed[k]
		if mode == "" {
			s.a.Log.Warn("SDK plugin: a content policy set a property it may not set", "plugin", p.Plugin, "policy", p.Def.GetName(), "property", k)
			continue
		}
		out = append(out, content.PolicySet{Plugin: p.Plugin, PluginNames: p.Names, Policy: p.Def.GetName(), Labels: p.Def.GetLabel().GetText(),
			Key: k, Value: vals[k], Create: mode == policyPropCreate})
	}
	return out
}

// policyLanguage is the language the plugin answers in: the person's, else
// the language of the content.
func policyLanguage(p *identity.Principal, lang string) string {
	if p != nil && p.Language != "" {
		return p.Language
	}
	return lang
}

// publishRefused tells the person who scheduled a publication that a
// content policy stopped it; the draft stays.
func (a *App) publishRefused(ctx context.Context, d *content.Draft, _ error) {
	to := identity.From(ctx).ID()
	if to <= 0 {
		return
	}
	_ = pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		_, err := a.Notify.SendQ(ctx, tx, []int64{to}, notify.Message{Kind: policyRefusedKind, ToActor: true, EntityType: "draft", EntityID: d.ID,
			Link: "/app/d/" + strconv.FormatInt(d.ID, 10) + "/edit",
			Text: func(lang string) (string, string) {
				params := map[string]string{"title": d.Title, "draft": strconv.FormatInt(d.ID, 10)}
				return a.I18n.T(ctx, lang, "policy.publish_refused_title", params), a.I18n.T(ctx, lang, "policy.publish_refused_body", params)
			}})
		return err
	})
}

// PolicyInfo is a content policy of an SDK plugin with the
// administration's choices, as the administration shows it.
type PolicyInfo struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
	// Types it checks (empty: all).
	Types []string `json:"types"`
	// NeedsPerson: the policy asks to see who writes.
	NeedsPerson bool `json:"needs_person"`
	// SuggestRefuse: what the plugin suggests when it does not answer.
	SuggestRefuse bool `json:"suggest_refuse"`
	// SetsProperties: the properties the policy may set (manifest).
	SetsProperties []string `json:"sets_properties"`
	config.PolicyOptions
	// Failing: the policy did not answer, how often and since when (nil:
	// it answers).
	Failing *PolicyFailure `json:"failing,omitempty"`
}

// PluginPolicies lists the content policies of the SDK plugin with the
// administration's choices and, for those that did not answer, how.
func (a *App) PluginPolicies(ctx context.Context, pluginID string) ([]PolicyInfo, error) {
	out := []PolicyInfo{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out, nil
	}
	failures, err := a.policyFailures(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	cfg := a.Config.Get()
	for _, p := range a.Instance.SDK.ContentPolicies() {
		if p.Plugin != pluginID {
			continue
		}
		types := p.Def.GetTypes()
		if types == nil {
			types = []string{}
		}
		props := p.Def.GetSetsProperties()
		if props == nil {
			props = []string{}
		}
		out = append(out, PolicyInfo{Name: p.Def.GetName(), Labels: p.Def.GetLabel().GetText(), Types: types,
			NeedsPerson: p.Def.GetNeedsPerson(), SuggestRefuse: p.Def.GetRefuseOnTimeout(), SetsProperties: props,
			PolicyOptions: cfg.Plugins.SDKPolicies[PolicyKey(pluginID, p.Def.GetName())]})
		if f, ok := failures[p.Def.GetName()]; ok {
			out[len(out)-1].Failing = &f
		}
	}
	return out, nil
}

// SetPluginPolicies stores the administration's choices for content
// policies of the SDK plugin (by name; the policies not named keep
// theirs). The person is given only to a policy that asks for it; a policy
// sets only properties it declares.
func (a *App) SetPluginPolicies(ctx context.Context, pluginID string, choices map[string]config.PolicyOptions) error {
	known := map[string]PolicyInfo{}
	current, err := a.PluginPolicies(ctx, pluginID)
	if err != nil {
		return err
	}
	for _, p := range current {
		known[p.Name] = p
	}
	for name, o := range choices {
		p, ok := known[name]
		switch {
		case !ok:
			return apperr.BadRequest("the plugin has no content policy %q", name)
		case o.WithPerson && !p.NeedsPerson:
			return apperr.BadRequest("the content policy %q does not ask to see who writes", name)
		}
		for k, m := range o.Properties {
			switch {
			case !slices.Contains(p.SetsProperties, k):
				return apperr.BadRequest("the content policy %q does not set the property %q", name, k)
			case m != policyPropChange && m != policyPropCreate && m != "off":
				return apperr.BadRequest("the property %q: choose off, change or create", k)
			}
			if m == "off" {
				delete(o.Properties, k)
			}
		}
		if len(o.Properties) == 0 {
			o.Properties = nil
		}
		choices[name] = o
	}
	return a.Instance.Config.Base().Update(func(c *config.Config) error {
		if c.Plugins.SDKPolicies == nil {
			c.Plugins.SDKPolicies = map[string]config.PolicyOptions{}
		}
		for name, o := range choices {
			if o.IsZero() {
				delete(c.Plugins.SDKPolicies, PolicyKey(pluginID, name))
			} else {
				c.Plugins.SDKPolicies[PolicyKey(pluginID, name)] = o
			}
		}
		return nil
	})
}
