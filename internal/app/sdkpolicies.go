package app

import (
	"context"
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
// that did not simply allow.
func (s sdkPolicies) CheckPolicies(ctx context.Context, c content.PolicyCheck) []content.PolicyFinding {
	if s.a.Instance == nil || s.a.Instance.SDK == nil {
		return nil
	}
	cfg := s.a.Config.Get()
	most := time.Duration(limits.Value(cfg, limits.SDKPolicySeconds)) * time.Second
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out []content.PolicyFinding
	)
	for _, p := range s.a.Instance.SDK.ContentPolicies() {
		opts := cfg.Plugins.SDKPolicies[PolicyKey(p.Plugin, p.Def.GetName())]
		if opts.Off || (len(p.Def.GetTypes()) > 0 && !slices.Contains(p.Def.GetTypes(), c.Type)) {
			continue
		}
		wg.Add(1)
		safe.Go(s.a.Log, "content policy", func() {
			defer wg.Done()
			if f, ok := s.ask(ctx, p, opts, c, most); ok {
				mu.Lock()
				out = append(out, f)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	// a stable order for the person and the audit log
	slices.SortFunc(out, func(x, y content.PolicyFinding) int {
		return strings.Compare(PolicyKey(x.Plugin, x.Policy), PolicyKey(y.Plugin, y.Policy))
	})
	return out
}

// ask asks one policy; ok is false when it allows (or did not answer and
// the administration allows then).
func (s sdkPolicies) ask(ctx context.Context, p sdkplugins.ContentPolicy, opts config.PolicyOptions, c content.PolicyCheck, most time.Duration) (content.PolicyFinding, bool) {
	limit := most
	if ms := p.Def.GetTimeoutMs(); ms > 0 && time.Duration(ms)*time.Millisecond < limit {
		limit = time.Duration(ms) * time.Millisecond
	}
	tctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	pr := identity.From(ctx)
	call := sdkhost.Call{RequestID: newCallID(), Site: s.a.Site, Language: policyLanguage(pr, c.Lang), Identity: pr, Principal: PluginPrincipal(pr)}
	person := p.Def.GetNeedsPerson() && opts.WithPerson && pr != nil && pr.UserID > 0
	req := &pluginv1.CheckContentRequest{Policy: p.Def.GetName(), Kind: c.Kind, Type: c.Type, BodyJson: string(c.Body),
		Title: &pluginv1.LocalizedText{Text: map[string]string{c.Lang: c.Title}}}
	if c.ElementID > 0 {
		req.Element = elementRef(c.ElementID)
	}
	f := content.PolicyFinding{Plugin: p.Plugin, Policy: p.Def.GetName(), Labels: p.Def.GetLabel().GetText()}
	res, err := s.a.Instance.SDK.CheckContent(tctx, p.Plugin, req, call, person)
	verdict := res.GetVerdict()
	if err != nil || (verdict != pluginv1.CheckContentResponse_VERDICT_ALLOW && verdict != pluginv1.CheckContentResponse_VERDICT_WARN && verdict != pluginv1.CheckContentResponse_VERDICT_REFUSE) {
		s.a.Log.Warn("SDK plugin: a content policy did not answer", "plugin", p.Plugin, "policy", p.Def.GetName(), "err", err, "allow", opts.AllowOnFailure)
		if opts.AllowOnFailure {
			return f, false
		}
		f.Refuse, f.Failed, f.Messages = true, true, []string{}
		return f, true
	}
	if verdict == pluginv1.CheckContentResponse_VERDICT_ALLOW {
		return f, false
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
	return f, true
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
	config.PolicyOptions
}

// PluginPolicies lists the content policies of the SDK plugin with the
// administration's choices.
func (a *App) PluginPolicies(pluginID string) []PolicyInfo {
	out := []PolicyInfo{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out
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
		out = append(out, PolicyInfo{Name: p.Def.GetName(), Labels: p.Def.GetLabel().GetText(), Types: types,
			NeedsPerson: p.Def.GetNeedsPerson(), SuggestRefuse: p.Def.GetRefuseOnTimeout(),
			PolicyOptions: cfg.Plugins.SDKPolicies[PolicyKey(pluginID, p.Def.GetName())]})
	}
	return out
}

// SetPluginPolicies stores the administration's choices for content
// policies of the SDK plugin (by name; the policies not named keep
// theirs). The person is given only to a policy that asks for it.
func (a *App) SetPluginPolicies(ctx context.Context, pluginID string, choices map[string]config.PolicyOptions) error {
	known := map[string]PolicyInfo{}
	for _, p := range a.PluginPolicies(pluginID) {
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
	}
	return a.Instance.Config.Base().Update(func(c *config.Config) error {
		if c.Plugins.SDKPolicies == nil {
			c.Plugins.SDKPolicies = map[string]config.PolicyOptions{}
		}
		for name, o := range choices {
			if o == (config.PolicyOptions{}) {
				delete(c.Plugins.SDKPolicies, PolicyKey(pluginID, name))
			} else {
				c.Plugins.SDKPolicies[PolicyKey(pluginID, name)] = o
			}
		}
		return nil
	})
}
