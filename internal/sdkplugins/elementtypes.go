package sdkplugins

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Element types of SDK plugins (plan-sdk-content.md, step 2, way 1): the
// plugin lists them in its manifest (element_types). A type builds on a
// type of the core (extends; for now core.html), whose editor, search,
// versions and export it reuses, and adds fields described by its schema
// (body); the host builds the form of the fields, so no code of the plugin
// runs in the browser. Before saving, the host may ask the plugin to check
// the element (validate) and to render it (render, without a person); the
// cleaned result is stored with the version, so reading never asks the
// plugin and pages stay readable when it is switched off.

// ServesElementTypes is the extension service of element types.
const ServesElementTypes = "ElementTypes"

// ExtendsHTML is the only type of the core SDK types may build on yet.
const ExtendsHTML = "core.html"

var typeLocalRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)

// ElementType is an element type of an SDK plugin, with its checked fields.
type ElementType struct {
	Plugin  string
	Version string
	Def     *pluginv1.ElementTypeDef
	// Fields is the compiled schema of the fields (nil: none).
	Fields *jsonschema.Schema
}

// checkElementTypes: names in the plugin's namespace, a type of the core
// to build on, a compilable schema, serves: [ElementTypes] exactly when
// the plugin checks or renders, and only what the host supports now.
func checkElementTypes(mf *pluginv1.Manifest) (map[string]*jsonschema.Schema, error) {
	defs := mf.GetElementTypes()
	serves := slices.Contains(mf.GetServes(), ServesElementTypes)
	needs := slices.ContainsFunc(defs, func(d *pluginv1.ElementTypeDef) bool { return d.GetValidate() || d.GetRender() })
	switch {
	case needs && !serves:
		return nil, errors.New("element types that validate or render need serves: [ElementTypes]")
	case serves && !needs:
		return nil, errors.New("serves ElementTypes, but no element type validates or renders")
	}
	out := map[string]*jsonschema.Schema{}
	for _, d := range defs {
		name := d.GetType()
		local, ok := strings.CutPrefix(name, mf.GetId()+".")
		switch {
		case name != mf.GetId() && (!ok || !typeLocalRe.MatchString(local)):
			return nil, fmt.Errorf("element type %q: the plugin id, or the plugin id, a dot and a name of lower-case letters, digits, - and _", name)
		case len(name) > 64:
			return nil, fmt.Errorf("element type %s: longer than 64 characters", name)
		case out[name] != nil:
			return nil, fmt.Errorf("element type %s is listed twice", name)
		case d.GetExtends() != ExtendsHTML:
			return nil, fmt.Errorf("element type %s: extends %q; SDK types build on %s for now", name, d.GetExtends(), ExtendsHTML)
		case len(d.GetInstanceLabels()) > 0:
			return nil, fmt.Errorf("element type %s: instance labels are not supported for SDK plugins yet", name)
		case d.GetLabel().GetText()["en"] == "":
			return nil, fmt.Errorf("element type %s: a label in English is required", name)
		}
		s, err := compileSchema(d.GetBody().GetJson())
		if err != nil {
			return nil, fmt.Errorf("element type %s: fields: %w", name, err)
		}
		if s == nil {
			s, _ = compileSchema(`{"type": "object", "additionalProperties": false}`)
		}
		out[name] = s
	}
	return out, nil
}

// ElementTypes are the element types of the plugins that are usable,
// running or not: pages of a plugin that is stopped stay readable.
func (m *Manager) ElementTypes() []ElementType {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ElementType
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetElementTypes() {
			out = append(out, ElementType{Plugin: e.info.ID, Version: e.info.Version, Def: d, Fields: e.types[d.GetType()]})
		}
	}
	return out
}

// running returns the plugin, starting it if needed and waiting for it
// within the deadline of ctx.
func (m *Manager) running(ctx context.Context, pluginID string) (runner, error) {
	if m == nil {
		return nil, errors.New("no SDK plugins")
	}
	m.mu.Lock()
	var e *entry
	for _, x := range m.entries {
		if x.info.ID == pluginID && x.info.Error == "" {
			e = x
		}
	}
	if e != nil {
		m.startLocked(e)
	}
	m.mu.Unlock()
	if e == nil {
		return nil, fmt.Errorf("no usable SDK plugin %s", pluginID)
	}
	if err := m.WaitRunning(ctx, pluginID); err != nil {
		return nil, err
	}
	m.mu.Lock()
	p := e.plugin
	m.mu.Unlock()
	if p == nil {
		return nil, errors.New("the plugin is not running")
	}
	return p, nil
}

// ValidateElement asks the plugin to check an element of its type.
func (m *Manager) ValidateElement(ctx context.Context, pluginID string, req *pluginv1.ValidateElementRequest) (*pluginv1.ValidateElementResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.ValidateElement(ctx, req)
}

// RenderElement asks the plugin to render an element of its type; the
// answer is not cleaned yet.
func (m *Manager) RenderElement(ctx context.Context, pluginID string, req *pluginv1.RenderElementRequest) (*pluginv1.RenderElementResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.RenderElement(ctx, req)
}
