package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Form field types of SDK plugins (content.FormFieldTypeSource): the forms
// plugin asks the plugin of a field's type to check and normalise its value
// when a form is submitted, without the person who submits and within
// formFieldTimeout; a plugin that is off or does not answer refuses the
// submission (nothing unchecked is kept; the person can send it again).

const (
	formFieldTimeout = 5 * time.Second
	// formFieldRunes is the longest value kept, formFieldProblems the most
	// reasons shown.
	formFieldRunes    = 2000
	formFieldProblems = 3
)

// errNoFieldPlugin: the plugin of a form field type is off, gone or did not
// answer validly.
var errNoFieldPlugin = errors.New("the extension of the field type is not available")

type sdkFormFields struct{ a *App }

// FormFieldTypes lists the form field types of the usable SDK plugins.
func (s sdkFormFields) FormFieldTypes() []content.FormFieldType {
	out := []content.FormFieldType{}
	if s.a.Instance == nil || s.a.Instance.SDK == nil {
		return out
	}
	for _, t := range s.a.Instance.SDK.FormFieldTypes() {
		out = append(out, content.FormFieldType{ID: t.ID(), Labels: t.Def.GetLabel().GetText()})
	}
	return out
}

// ValidateFormField asks the plugin of typ about value.
func (s sdkFormFields) ValidateFormField(ctx context.Context, typ, value, lang string) (string, []string, error) {
	if s.a.Instance == nil || s.a.Instance.SDK == nil {
		return "", nil, errNoFieldPlugin
	}
	for _, t := range s.a.Instance.SDK.FormFieldTypes() {
		if t.ID() != typ {
			continue
		}
		raw, _ := json.Marshal(value)
		tctx, cancel := context.WithTimeout(ctx, formFieldTimeout)
		defer cancel()
		res, err := s.a.Instance.SDK.ValidateField(tctx, t.Plugin, &pluginv1.ValidateFieldRequest{Type: t.Def.GetName(), ValueJson: string(raw), OptionsJson: "{}",
			Context: &pluginv1.CallContext{RequestId: newCallID(), Site: s.a.Site, Language: formLanguage(identity.From(ctx), lang)}})
		if err != nil {
			return "", nil, err
		}
		if len(res.GetProblems()) > 0 {
			var out []string
			for _, p := range res.GetProblems() {
				if len(out) == formFieldProblems {
					break
				}
				if m := strings.TrimSpace(strings.ToValidUTF8(p.GetMessage(), "")); m != "" {
					out = append(out, cutRunes(m, 300))
				}
			}
			if len(out) == 0 {
				out = []string{""}
			}
			return "", out, nil
		}
		var norm string
		if json.Unmarshal([]byte(res.GetValueJson()), &norm) != nil || !utf8.ValidString(norm) || utf8.RuneCountInString(norm) > formFieldRunes {
			return "", nil, errNoFieldPlugin
		}
		return norm, nil, nil
	}
	return "", nil, errNoFieldPlugin
}

// formLanguage is the language of the reasons: the form's, else the
// person's.
func formLanguage(p *identity.Principal, lang string) string {
	if lang != "" {
		return lang
	}
	if p != nil {
		return p.Language
	}
	return ""
}
