package app

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Templates of SDK plugins (decision of the project owner of 16.12.2026):
// a person who may create in a category chooses a template, answers its
// questions and gets new categories and elements below the category. The
// plugin is asked with a call token of the person; its answer is checked
// here (sizes, places, types) and then by the content service exactly as
// if the person created each part (rights, element types, blocks of
// plugins, properties, content policies), all in one transaction or
// nothing (content.CreateTree).

const (
	// templateTimeout is the time for one question to the plugin.
	templateTimeout = 10 * time.Second
	// templateAnswerRunes is the longest answer to one question, and
	// templateAnswers the most answers.
	templateAnswerRunes = 2000
	templateAnswers     = 50
	// templateUses is how often a person may use templates in a minute.
	templateUses = 10
)

var templateRate = &minuteRate{limit: templateUses, n: map[string]int{}}

// TemplateInfo is a template of an SDK plugin as the person chooses it.
type TemplateInfo struct {
	ID           string            `json:"id"`
	Plugin       string            `json:"plugin"`
	PluginNames  map[string]string `json:"plugin_names"`
	Labels       map[string]string `json:"labels"`
	Descriptions map[string]string `json:"descriptions"`
}

// ExtensionTemplates lists the templates of SDK plugins for the category
// (none when the person may not create there).
func (a *App) ExtensionTemplates(ctx context.Context, category int64) ([]TemplateInfo, error) {
	if err := a.Content.Require(ctx, category, acl.Create); err != nil {
		return nil, err
	}
	out := []TemplateInfo{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out, nil
	}
	names := map[string]map[string]string{}
	for _, p := range a.Instance.SDK.List() {
		names[p.ID] = p.Name
	}
	for _, t := range a.Instance.SDK.Templates() {
		desc := t.Def.GetDescription().GetText()
		if desc == nil {
			desc = map[string]string{}
		}
		out = append(out, TemplateInfo{ID: t.ID(), Plugin: t.Plugin, PluginNames: names[t.Plugin], Labels: t.Def.GetLabel().GetText(), Descriptions: desc})
	}
	slices.SortFunc(out, func(x, y TemplateInfo) int { return strings.Compare(x.ID, y.ID) })
	return out, nil
}

// template finds a template of a usable plugin by its id.
func (a *App) template(id string) (sdkplugins.Template, error) {
	if a.Instance != nil && a.Instance.SDK != nil {
		for _, t := range a.Instance.SDK.Templates() {
			if t.ID() == id {
				return t, nil
			}
		}
	}
	return sdkplugins.Template{}, apperr.NotFound("template")
}

// templateCall is the call of the person to the plugin of a template.
func (a *App) templateCall(ctx context.Context) sdkhost.Call {
	p := identity.From(ctx)
	return sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: p.Language, Identity: p}
}

// templateQuestions asks the plugin for the questions of t: their schema
// text and the compiled schema (nil: none).
func (a *App) templateQuestions(ctx context.Context, t sdkplugins.Template) (string, *jsonschema.Schema, error) {
	tctx, cancel := context.WithTimeout(ctx, templateTimeout)
	defer cancel()
	res, err := a.Instance.SDK.TemplateQuestions(tctx, t.Plugin, &pluginv1.TemplateQuestionsRequest{Template: t.Def.GetName()}, a.templateCall(ctx))
	if err != nil {
		a.Log.Info("SDK plugin: a template did not answer", "template", t.ID(), "err", err)
		return "", nil, apperr.Busy("the extension of the template did not answer; try again later")
	}
	text := res.GetForm().GetJson()
	s, err := sdkplugins.CompileQuestions(text)
	if err != nil {
		a.Log.Warn("SDK plugin: the questions of a template are not valid", "template", t.ID(), "err", err)
		return "", nil, apperr.Busy("the extension of the template answered with questions that are not valid")
	}
	return text, s, nil
}

// TemplateQuestions returns the questions of a template for the category
// as a form.
func (a *App) TemplateQuestions(ctx context.Context, category int64, id string) ([]content.MacroParam, error) {
	if err := a.Content.Require(ctx, category, acl.Create); err != nil {
		return nil, err
	}
	t, err := a.template(id)
	if err != nil {
		return nil, err
	}
	text, _, err := a.templateQuestions(ctx, t)
	if err != nil {
		return nil, err
	}
	return schemaParams(text), nil
}

// UseTemplate makes what a template makes from the answers in the
// category (see above). The decision answers content policies, as for a
// save.
func (a *App) UseTemplate(ctx context.Context, category int64, id string, answers map[string]string, decision content.PolicyDecision) (*content.TreeResult, error) {
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	if err := a.Content.Require(ctx, category, acl.Create); err != nil {
		return nil, err
	}
	t, err := a.template(id)
	if err != nil {
		return nil, err
	}
	if len(answers) > templateAnswers {
		return nil, apperr.BadRequest("at most %d answers", templateAnswers)
	}
	for k, v := range answers {
		if len(k) > 64 || utf8.RuneCountInString(v) > templateAnswerRunes {
			return nil, apperr.BadRequest("the answers are not valid")
		}
	}
	if !templateRate.allow(a.Site + "\x00" + strconv.FormatInt(p.UserID, 10)) {
		return nil, apperr.TooMany("too many templates used; try again in a minute")
	}
	// the answers fit the questions, typed by their schema
	text, schema, err := a.templateQuestions(ctx, t)
	if err != nil {
		return nil, err
	}
	raw := []byte("{}")
	if schema != nil {
		if raw, err = paramsJSON(text, answers); err != nil {
			return nil, apperr.BadRequest("the answers are not valid: %s", err.Error())
		}
		var v any
		if json.Unmarshal(raw, &v) != nil || schema.Validate(v) != nil {
			return nil, apperr.BadRequest("the answers do not fit the questions")
		}
	} else if len(answers) > 0 {
		return nil, apperr.BadRequest("this template has no questions")
	}
	tctx, cancel := context.WithTimeout(ctx, templateTimeout)
	defer cancel()
	res, err := a.Instance.SDK.Instantiate(tctx, t.Plugin, &pluginv1.InstantiateRequest{Template: t.Def.GetName(), AnswersJson: string(raw),
		Category: &pluginv1.ObjectRef{Kind: "category", Id: strconv.FormatInt(category, 10)}}, a.templateCall(ctx))
	if err != nil {
		a.Log.Info("SDK plugin: a template did not answer", "template", t.ID(), "err", err)
		return nil, apperr.Busy("the extension of the template did not answer; try again later")
	}
	tree, err := templateTree(res, category, p.Language, t.ID())
	if err != nil {
		return nil, err
	}
	return a.Content.CreateTree(content.WithPolicyDecision(ctx, decision), tree)
}

// templateTree turns the answer of a template into a tree: titles in the
// language of the person (else English, else the first), bodies and
// properties as JSON, the places by index (checked by CreateTree).
func templateTree(res *pluginv1.InstantiateResponse, category int64, lang, source string) (content.Tree, error) {
	t := content.Tree{CategoryID: category, Source: source}
	if len(res.GetCategories()) > content.TreeMaxCategories || len(res.GetElements()) > content.TreeMaxElements {
		return t, apperr.BadRequest("the template makes more than %d categories or %d elements", content.TreeMaxCategories, content.TreeMaxElements)
	}
	for i, c := range res.GetCategories() {
		titles := c.GetTitle().GetText()
		if len(titles) == 0 {
			return t, apperr.BadRequest("category %d of the template has no title", i+1)
		}
		t.Categories = append(t.Categories, content.TreeCategory{Titles: titles, Parent: int(c.GetParentIndex())})
	}
	for i, e := range res.GetElements() {
		l, title := pickText(e.GetTitle().GetText(), lang)
		if title == "" {
			return t, apperr.BadRequest("element %d of the template has no title", i+1)
		}
		in := content.ElementInput{Type: e.GetType(), Lang: l, Title: title, Tags: e.GetTags()}
		if b := e.GetBodyJson(); b != "" {
			if !json.Valid([]byte(b)) {
				return t, apperr.BadRequest("element %d of the template has a body that is not JSON", i+1)
			}
			in.Body = json.RawMessage(b)
		}
		if pj := e.GetPropertiesJson(); pj != "" {
			var vals map[string]json.RawMessage
			if json.Unmarshal([]byte(pj), &vals) != nil {
				return t, apperr.BadRequest("element %d of the template has properties that are no JSON object", i+1)
			}
			field, _ := json.Marshal(map[string]any{"values": vals})
			in.Fields = map[string]json.RawMessage{"core.properties": field}
		}
		t.Elements = append(t.Elements, content.TreeElement{Input: in, Category: int(e.GetCategoryIndex())})
	}
	return t, nil
}

// pickText picks a text in lang, else English, else the first language
// in order; it returns the language and the text.
func pickText(texts map[string]string, lang string) (string, string) {
	for _, l := range []string{lang, "en"} {
		if v := strings.TrimSpace(texts[l]); l != "" && v != "" {
			return l, v
		}
	}
	keys := make([]string, 0, len(texts))
	for k := range texts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if v := strings.TrimSpace(texts[k]); v != "" {
			return k, v
		}
	}
	return "", ""
}
