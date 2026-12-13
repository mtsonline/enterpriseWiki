package sdkplugins

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckSupported: what the contract describes but this host does not
// enforce yet is refused, so no plugin relies on a check that never runs.
func TestCheckSupported(t *testing.T) {
	mf := func(a *pluginv1.Action) *pluginv1.Manifest {
		a.Id = "acme.x.y"
		return &pluginv1.Manifest{Id: "acme.x", Actions: []*pluginv1.Action{a}}
	}
	if err := CheckSupported(mf(&pluginv1.Action{Category: pluginv1.Action_CATEGORY_ACTION,
		Safety: &pluginv1.Safety{Changes: true, RecentSignIn: true}})); err != nil {
		t.Fatalf("a plain action: %v", err)
	}
	for name, a := range map[string]*pluginv1.Action{
		"protocol":   {Category: pluginv1.Action_CATEGORY_PROTOCOL},
		"inbound":    {Category: pluginv1.Action_CATEGORY_ACTION, Inbound: &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_HMAC_SHA256}},
		"body limit": {Category: pluginv1.Action_CATEGORY_ACTION, Safety: &pluginv1.Safety{BodyLimit: "acme.x.body_kb"}},
	} {
		if err := CheckSupported(mf(a)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestCheckCapabilities: a plugin starts only if the host offers every
// capability it requires; optional ones never stop it, and a served
// extension service without anything it serves is refused.
func TestCheckCapabilities(t *testing.T) {
	ok := &pluginv1.Manifest{Id: "acme.x", Requires: []string{"host@1", "events@1", "actions@1"}, Optional: []string{"media@1"}}
	if err := CheckSupported(ok); err != nil {
		t.Fatalf("offered capabilities: %v", err)
	}
	for name, m := range map[string]*pluginv1.Manifest{
		"missing service": {Id: "acme.x", Requires: []string{"host@1", "media@1"}},
		"newer version":   {Id: "acme.x", Requires: []string{"host@2"}},
		"serves":          {Id: "acme.x", Serves: []string{"ElementTypes"}},
	} {
		if err := CheckSupported(m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestCheckMacros: blocks of a plugin need serves: [Macros], a name in
// the plugin's namespace, a label and a valid schema; what the host does
// not support yet (blocks with a body, live islands) and element types
// without a type of the core to build on are refused, never silently
// ignored.
func TestCheckMacros(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "Board"}}
	macro := func(change func(*pluginv1.MacroDef)) *pluginv1.Manifest {
		d := &pluginv1.MacroDef{Name: "board", Label: label, Rendering: pluginv1.MacroDef_RENDERING_STATIC,
			Params: &pluginv1.Schema{Json: `{"type": "object", "properties": {"n": {"type": "integer"}}}`}}
		if change != nil {
			change(d)
		}
		return &pluginv1.Manifest{Id: "acme.x", Serves: []string{ServesMacros}, Macros: []*pluginv1.MacroDef{d}}
	}
	if err := CheckSupported(macro(nil)); err != nil {
		t.Fatalf("a plain block: %v", err)
	}
	for name, m := range map[string]*pluginv1.Manifest{
		"no serves":     {Id: "acme.x", Macros: macro(nil).Macros},
		"no macro":      {Id: "acme.x", Serves: []string{ServesMacros}},
		"other serves":  {Id: "acme.x", Serves: []string{ServesMacros, "Importer"}, Macros: macro(nil).Macros},
		"name":          macro(func(d *pluginv1.MacroDef) { d.Name = "Board/x" }),
		"long name":     macro(func(d *pluginv1.MacroDef) { d.Name = "abcdefghijklmnopqrstuvwxyzabcde" + "f" }),
		"no label":      macro(func(d *pluginv1.MacroDef) { d.Label = nil }),
		"body":          macro(func(d *pluginv1.MacroDef) { d.HasBody = true }),
		"live":          macro(func(d *pluginv1.MacroDef) { d.Rendering = pluginv1.MacroDef_RENDERING_LIVE }),
		"schema":        macro(func(d *pluginv1.MacroDef) { d.Params = &pluginv1.Schema{Json: `{"type": 5}`} }),
		"element types": {Id: "acme.x", ElementTypes: []*pluginv1.ElementTypeDef{{Type: "acme.x.card"}}},
	} {
		if err := CheckSupported(m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	twice := macro(nil)
	twice.Macros = append(twice.Macros, twice.Macros[0])
	if err := CheckSupported(twice); err == nil {
		t.Error("a block listed twice: accepted")
	}
}

// TestCheckElementTypes: an element type of a plugin is named in its
// namespace, builds on core.html, has an English label and a valid schema
// of its fields; serves: [ElementTypes] is required exactly when a type
// checks or renders, and instance labels are refused until supported.
func TestCheckElementTypes(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "Card"}}
	typ := func(change func(*pluginv1.ElementTypeDef)) *pluginv1.Manifest {
		d := &pluginv1.ElementTypeDef{Type: "acme.x.card", Label: label, Extends: ExtendsHTML, Validate: true, Render: true,
			Body: &pluginv1.Schema{Json: `{"type": "object", "properties": {"n": {"type": "integer"}}}`}}
		if change != nil {
			change(d)
		}
		return &pluginv1.Manifest{Id: "acme.x", Serves: []string{ServesElementTypes}, ElementTypes: []*pluginv1.ElementTypeDef{d}}
	}
	if err := CheckSupported(typ(nil)); err != nil {
		t.Fatalf("a plain type: %v", err)
	}
	plain := typ(func(d *pluginv1.ElementTypeDef) { d.Validate, d.Render, d.Type = false, false, "acme.x" })
	plain.Serves = nil
	if err := CheckSupported(plain); err != nil {
		t.Fatalf("a type without checks, named like the plugin: %v", err)
	}
	served := typ(nil)
	served.Serves = []string{ServesMacros, ServesElementTypes}
	served.Macros = []*pluginv1.MacroDef{{Name: "board", Label: label, Rendering: pluginv1.MacroDef_RENDERING_STATIC}}
	if err := CheckSupported(served); err != nil {
		t.Fatalf("blocks and element types: %v", err)
	}
	noServes := typ(nil)
	noServes.Serves = nil
	for name, m := range map[string]*pluginv1.Manifest{
		"no serves":     noServes,
		"serves unused": {Id: "acme.x", Serves: []string{ServesElementTypes}, ElementTypes: plain.ElementTypes},
		"other plugin":  typ(func(d *pluginv1.ElementTypeDef) { d.Type = "other.card" }),
		"name":          typ(func(d *pluginv1.ElementTypeDef) { d.Type = "acme.x.Card" }),
		"core":          typ(func(d *pluginv1.ElementTypeDef) { d.Type = "core.html" }),
		"long name":     typ(func(d *pluginv1.ElementTypeDef) { d.Type = "acme.x." + strings.Repeat("a", 32) }),
		"extends other": typ(func(d *pluginv1.ElementTypeDef) { d.Extends = "core.page" }),
		"extends none":  typ(func(d *pluginv1.ElementTypeDef) { d.Extends = "" }),
		"labels":        typ(func(d *pluginv1.ElementTypeDef) { d.InstanceLabels = []string{"a"} }),
		"no label":      typ(func(d *pluginv1.ElementTypeDef) { d.Label = nil }),
		"german label": typ(func(d *pluginv1.ElementTypeDef) {
			d.Label = &pluginv1.LocalizedText{Text: map[string]string{"de": "Karte"}}
		}),
		"schema": typ(func(d *pluginv1.ElementTypeDef) { d.Body = &pluginv1.Schema{Json: `{"type": 5}`} }),
	} {
		if err := CheckSupported(m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	twice := typ(nil)
	twice.ElementTypes = append(twice.ElementTypes, twice.ElementTypes[0])
	if err := CheckSupported(twice); err == nil {
		t.Error("a type listed twice: accepted")
	}
}

// TestManifestFields: every field of the contract's manifest is either
// offered or refused (a new field needs a decision), and each refused one
// makes the manifest fail with its name, while the offered ones pass.
func TestManifestFields(t *testing.T) {
	fields := (&pluginv1.Manifest{}).ProtoReflect().Descriptor().Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		name := fd.Name()
		if offeredManifestFields[name] == refusedManifestFields[name] {
			t.Errorf("manifest field %s: neither or both offered and refused; decide", name)
			continue
		}
		if !refusedManifestFields[name] {
			continue
		}
		mf := &pluginv1.Manifest{Id: "acme.x"}
		m := mf.ProtoReflect()
		switch {
		case fd.IsList():
			l := m.Mutable(fd).List()
			if fd.Kind() == protoreflect.MessageKind {
				l.Append(protoreflect.ValueOfMessage(l.NewElement().Message()))
			} else {
				l.Append(protoreflect.ValueOfString("x"))
			}
		case fd.Kind() == protoreflect.MessageKind:
			m.Mutable(fd)
		case fd.Kind() == protoreflect.BoolKind:
			m.Set(fd, protoreflect.ValueOfBool(true))
		default:
			m.Set(fd, protoreflect.ValueOfString("x"))
		}
		err := CheckSupported(mf)
		if err == nil || !strings.Contains(err.Error(), string(name)) {
			t.Errorf("manifest field %s: %v", name, err)
		}
	}
	for name := range offeredManifestFields {
		if fields.ByName(name) == nil {
			t.Errorf("offered field %s is not in the contract", name)
		}
	}
	for name := range refusedManifestFields {
		if fields.ByName(name) == nil {
			t.Errorf("refused field %s is not in the contract", name)
		}
	}
}

// TestManifestKinds: the kinds of an SDK plugin are those of the core
// plugins; another is refused.
func TestManifestKinds(t *testing.T) {
	if err := CheckSupported(&pluginv1.Manifest{Id: "acme.x", Kinds: []string{"integration", "macro"}}); err != nil {
		t.Fatalf("known kinds: %v", err)
	}
	if err := CheckSupported(&pluginv1.Manifest{Id: "acme.x", Kinds: []string{"magic"}}); err == nil {
		t.Fatal("an unknown kind: accepted")
	}
}
