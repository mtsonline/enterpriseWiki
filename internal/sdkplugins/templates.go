package sdkplugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Templates of SDK plugins (manifest: templates, serves Templates): a
// person chooses one for a category, answers its questions (a form the
// plugin gives, Questions) and the plugin answers what to make from them
// (Instantiate): new categories and elements below the chosen category.
// The wiki checks all of it with the rights of the person and creates it
// in one transaction or nothing (content.CreateTree).

// ServesTemplates is the extension service of templates.
const ServesTemplates = "Templates"

// templatesMax is the most templates a plugin declares.
const templatesMax = 20

// Template is a declared template of a usable plugin.
type Template struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// ID is the template as the wiki names it ("<plugin>.<name>").
func (t Template) ID() string { return t.Plugin + "." + t.Def.GetName() }

// checkTemplates: names once each with an English label; configuration,
// output, patterns, icon and preview are not offered (the questions come
// from Questions); serves: Templates.
func checkTemplates(mf *pluginv1.Manifest) error {
	defs := mf.GetTemplates()
	if len(defs) == 0 {
		return nil
	}
	if len(defs) > templatesMax {
		return fmt.Errorf("templates: at most %d", templatesMax)
	}
	if !slices.Contains(mf.GetServes(), ServesTemplates) {
		return fmt.Errorf("templates need serves: [%s]", ServesTemplates)
	}
	seen := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !propertyTypeRe.MatchString(name):
			return fmt.Errorf("template %q: a name of lower-case letters, digits and _ (at most 40)", name)
		case seen[name]:
			return fmt.Errorf("template %s is listed twice", name)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("template %s: a label in English is required", name)
		case d.GetConfig().GetJson() != "" || d.GetOutput().GetJson() != "" || len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetPreview():
			return fmt.Errorf("template %s: config, output, patterns, icon and preview are not offered (the questions come from Questions)", name)
		}
		seen[name] = true
	}
	return nil
}

// Templates lists the templates of the usable plugins.
func (m *Manager) Templates() []Template {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Template
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetTemplates() {
			out = append(out, Template{Plugin: e.info.ID, Def: d})
		}
	}
	return out
}

// TemplateQuestions asks the plugin for the questions of a template, with
// the call token of the person.
func (m *Manager) TemplateQuestions(ctx context.Context, pluginID string, req *pluginv1.TemplateQuestionsRequest, c sdkhost.Call) (*pluginv1.TemplateQuestionsResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.TemplateQuestions(ctx, req, c)
}

// Instantiate asks the plugin what a template makes from the answers,
// with the call token of the person.
func (m *Manager) Instantiate(ctx context.Context, pluginID string, req *pluginv1.InstantiateRequest, c sdkhost.Call) (*pluginv1.InstantiateResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.Instantiate(ctx, req, c)
}

// questionsMax is the largest form of questions a plugin gives.
const questionsMax = 64 << 10

// CompileQuestions compiles the questions of a template, given by the
// plugin when it is asked (Questions): a JSON schema of an object of at
// most 64 KB that stands alone (nil for none).
func CompileQuestions(text string) (*jsonschema.Schema, error) {
	if len(text) > questionsMax {
		return nil, fmt.Errorf("the questions are larger than %d KB", questionsMax>>10)
	}
	s, err := compileSchema(text)
	if err != nil || s == nil {
		return s, err
	}
	var top struct {
		Type string `json:"type"`
	}
	if json.Unmarshal([]byte(text), &top) != nil || top.Type != "object" {
		return nil, errors.New("the questions must describe an object")
	}
	return s, nil
}
