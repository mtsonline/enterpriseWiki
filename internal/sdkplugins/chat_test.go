package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckChatIntegrations: chat services need an English label, an
// inbound endpoint and a connection per person with account_url.
func TestCheckChatIntegrations(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "Chat"}}
	mf := func(change func(*pluginv1.Manifest)) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Id: "acme.chat",
			Actions:          []*pluginv1.Action{{Id: "acme.chat.hook", Inbound: &pluginv1.Inbound{}}},
			Connections:      []*pluginv1.ConnectionDef{{Name: "account", PerPerson: true, AccountUrl: "https://chat.example.com/me", AccountField: "/id"}},
			ChatIntegrations: []*pluginv1.NamedDef{{Name: "chat", Label: label}}}
		if change != nil {
			change(m)
		}
		return m
	}
	if err := checkChatIntegrations(mf(nil)); err != nil {
		t.Fatalf("a chat service: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*pluginv1.Manifest)
		want   string
	}{
		"no endpoint":   {func(m *pluginv1.Manifest) { m.Actions[0].Inbound = nil }, "inbound endpoint"},
		"no account":    {func(m *pluginv1.Manifest) { m.Connections[0].AccountUrl = "" }, "account_url"},
		"of the wiki":   {func(m *pluginv1.Manifest) { m.Connections[0].PerPerson = false }, "account_url"},
		"no label":      {func(m *pluginv1.Manifest) { m.ChatIntegrations[0].Label = nil }, "in English"},
		"twice":         {func(m *pluginv1.Manifest) { m.ChatIntegrations = append(m.ChatIntegrations, m.ChatIntegrations[0]) }, "unique name"},
		"with patterns": {func(m *pluginv1.Manifest) { m.ChatIntegrations[0].Patterns = []string{"text/*"} }, "only name"},
	} {
		err := checkChatIntegrations(mf(c.change))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// TestChatEndpoint: only an inbound endpoint of a usable plugin with chat
// services may ask for the person of a chat account.
func TestChatEndpoint(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "Chat"}}
	actions := []*pluginv1.Action{{Id: "acme.chat.hook", Inbound: &pluginv1.Inbound{}}, {Id: "acme.chat.list"}}
	m := &Manager{entries: []*entry{
		{info: Info{ID: "acme.chat"}, manifest: &pluginv1.Manifest{Id: "acme.chat", Actions: actions, ChatIntegrations: []*pluginv1.NamedDef{{Name: "chat", Label: label}}}},
		{info: Info{ID: "acme.other"}, manifest: &pluginv1.Manifest{Id: "acme.other", Actions: []*pluginv1.Action{{Id: "acme.other.hook", Inbound: &pluginv1.Inbound{}}}}},
		{info: Info{ID: "acme.broken", Error: "refused"}, manifest: &pluginv1.Manifest{Id: "acme.broken", Actions: actions, ChatIntegrations: []*pluginv1.NamedDef{{Name: "chat", Label: label}}}},
	}}
	for _, c := range []struct {
		plugin, action string
		want           bool
	}{
		{"acme.chat", "acme.chat.hook", true},
		{"acme.chat", "acme.chat.list", false},
		{"acme.chat", "acme.other.hook", false},
		{"acme.other", "acme.other.hook", false},
		{"acme.broken", "acme.chat.hook", false},
		{"acme.chat", "", false},
	} {
		if got := m.ChatEndpoint(c.plugin, c.action); got != c.want {
			t.Errorf("%s %s: %v, want %v", c.plugin, c.action, got, c.want)
		}
	}
}
