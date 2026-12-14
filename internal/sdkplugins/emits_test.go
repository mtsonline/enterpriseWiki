package sdkplugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckEmits: each event a plugin emits is named in its namespace,
// with an English label and a schema of its payload, listed once, and
// only from a plugin with its own database (the outbox).
func TestCheckEmits(t *testing.T) {
	ev := func(name string) *pluginv1.NamedDef {
		return &pluginv1.NamedDef{Name: name, Label: &pluginv1.LocalizedText{Text: map[string]string{"en": "Booked"}},
			Output: &pluginv1.Schema{Json: `{"type": "object"}`}}
	}
	ok := &pluginv1.Manifest{Id: "acme.rooms", Database: true, Emits: []*pluginv1.NamedDef{ev("acme.rooms.room.booked")}}
	if s, err := checkEmits(ok); err != nil || s["acme.rooms.room.booked"] == nil {
		t.Fatalf("a good event: %v %v", s, err)
	}
	noLabel, noSchema, badSchema := ev("acme.rooms.a"), ev("acme.rooms.b"), ev("acme.rooms.c")
	noLabel.Label = nil
	noSchema.Output = nil
	badSchema.Output = &pluginv1.Schema{Json: `{"type": 7}`}
	many := []*pluginv1.NamedDef{}
	for i := 0; i <= maxEmits; i++ {
		many = append(many, ev("acme.rooms.e"+strings.Repeat("x", i)))
	}
	for name, mf := range map[string]*pluginv1.Manifest{
		"no database":       {Id: "acme.rooms", Emits: []*pluginv1.NamedDef{ev("acme.rooms.room.booked")}},
		"another namespace": {Id: "acme.rooms", Database: true, Emits: []*pluginv1.NamedDef{ev("acme.other.booked")}},
		"core":              {Id: "acme.rooms", Database: true, Emits: []*pluginv1.NamedDef{ev("core.element.created")}},
		"only the id":       {Id: "acme.rooms", Database: true, Emits: []*pluginv1.NamedDef{ev("acme.rooms.")}},
		"upper case":        {Id: "acme.rooms", Database: true, Emits: []*pluginv1.NamedDef{ev("acme.rooms.Booked")}},
		"twice":             {Id: "acme.rooms", Database: true, Emits: []*pluginv1.NamedDef{ev("acme.rooms.a"), ev("acme.rooms.a")}},
		"no label":          {Id: "acme.rooms", Database: true, Emits: []*pluginv1.NamedDef{noLabel}},
		"no schema":         {Id: "acme.rooms", Database: true, Emits: []*pluginv1.NamedDef{noSchema}},
		"bad schema":        {Id: "acme.rooms", Database: true, Emits: []*pluginv1.NamedDef{badSchema}},
		"too many":          {Id: "acme.rooms", Database: true, Emits: many},
	} {
		if _, err := checkEmits(mf); err == nil {
			t.Errorf("%s is refused", name)
		}
	}
}

// TestCheckPluginEvent: a plugin subscribes to another plugin's event by
// its exact name, never to its own and never with "*".
func TestCheckPluginEvent(t *testing.T) {
	mf := &pluginv1.Manifest{Id: "acme.desk"}
	if err := checkPluginEvent(mf, "acme.rooms.room.booked"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"acme.desk.moved", "acme.rooms.*", "acme.rooms.room.*", "core.element.created", "rooms", "Acme.rooms.x", "acme..x"} {
		if err := checkPluginEvent(mf, bad); err == nil {
			t.Errorf("%s is refused", bad)
		}
	}
	// in the load check: with a filter refused, without accepted
	sub := &pluginv1.Manifest{Id: "acme.desk", Events: []*pluginv1.EventSubscription{{Type: "acme.rooms.room.booked"}}}
	if err := checkEvents(sub, nil); err != nil {
		t.Fatal(err)
	}
	sub.Events[0].FilterJson = `{"x": 1}`
	if err := checkEvents(sub, nil); err == nil {
		t.Error("a filter is refused")
	}
}

// TestCheckEmitted: the wiki takes an event from a plugin's outbox only
// if the manifest declares it and the payload matches its schema.
func TestCheckEmitted(t *testing.T) {
	mf, err := filepath.Abs("../../sdk/examples/notes/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := New(nil)
	m.Load([]config.SDKDevPlugin{{Program: self, Manifest: mf, Grants: []string{"audit.write", "notify.send", "mail.send", "content.read", "content.write", "users.read", "emails.read"}}},
		Options{Dir: filepath.Join(t.TempDir(), "sdk-plugins"), Launcher: self, HostVersion: "test"})
	if l := m.List(); len(l) != 1 || l[0].Error != "" {
		t.Fatalf("the example plugin: %+v", l)
	}
	if err := m.CheckEmitted("example.notes", "example.notes.note.added", []byte(`{"id": 4, "for_people": 2}`)); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ typ, payload string }{
		"not declared":    {"example.notes.note.deleted", `{"id": 4, "for_people": 0}`},
		"more than said":  {"example.notes.note.added", `{"id": 4, "for_people": 0, "text": "secret plans"}`},
		"missing a field": {"example.notes.note.added", `{"id": 4}`},
		"wrong type":      {"example.notes.note.added", `{"id": "4", "for_people": 0}`},
		"not JSON":        {"example.notes.note.added", `{"id": `},
	} {
		if err := m.CheckEmitted("example.notes", c.typ, []byte(c.payload)); err == nil {
			t.Errorf("%s is refused", name)
		}
	}
	if err := m.CheckEmitted("example.none", "example.none.x", []byte(`{}`)); err == nil {
		t.Error("an unknown plugin is refused")
	}
	if names := m.PluginEvents(); len(names) != 1 || names[0].Plugin != "example.notes" {
		t.Errorf("the events of the plugins: %+v", names)
	}
}
