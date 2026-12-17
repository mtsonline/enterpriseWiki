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
