package sdkplugins

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Chat services of SDK plugins (manifest: chat_integrations;
// plan-sdk-chat-technik.md). The messages of a chat service come to an
// inbound endpoint of the plugin, which the wiki verifies; the plugin
// reads the service's format and asks the wiki for the person of the chat
// account (Connections.ResolveAccount, internal/app/sdkchat.go), which
// answers only for an account a person connected (account_url) and who
// lets the plugin act in chat.

const maxChatIntegrations = 5

// checkChatIntegrations: chat services need an English label, an inbound
// endpoint (where their messages arrive) and a connection per person with
// account_url (how a chat account finds its person).
func checkChatIntegrations(mf *pluginv1.Manifest) error {
	defs := mf.GetChatIntegrations()
	if len(defs) == 0 {
		return nil
	}
	switch {
	case len(defs) > maxChatIntegrations:
		return fmt.Errorf("at most %d chat_integrations", maxChatIntegrations)
	case !slices.ContainsFunc(mf.GetActions(), func(a *pluginv1.Action) bool { return a.GetInbound() != nil }):
		return fmt.Errorf("chat_integrations need an inbound endpoint (where the messages of the service arrive)")
	case !slices.ContainsFunc(mf.GetConnections(), func(c *pluginv1.ConnectionDef) bool { return c.GetPerPerson() && c.GetAccountUrl() != "" }):
		return fmt.Errorf("chat_integrations need a connection per person with account_url (how a chat account finds its person)")
	}
	names := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !macroLocalRe.MatchString(name) || names[name]:
			return fmt.Errorf("chat_integrations %q: a unique name of lower-case letters, digits, - and _ (at most 31)", name)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("chat_integrations %s: a label in English is required", name)
		case d.GetConfig().GetJson() != "" || d.GetOutput().GetJson() != "" || d.GetIcon() != "" || d.GetPreview() || len(d.GetPatterns()) > 0:
			return fmt.Errorf("chat_integrations %s: only name, label and description are offered", name)
		}
		names[name] = true
	}
	return nil
}

// ChatIntegration is a chat service of a usable plugin.
type ChatIntegration struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// ChatIntegrations lists the chat services of the usable plugins (by
// plugin id and name, so the order is stable).
func (m *Manager) ChatIntegrations() []ChatIntegration {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ChatIntegration
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetChatIntegrations() {
			out = append(out, ChatIntegration{Plugin: e.info.ID, Def: d})
		}
	}
	slices.SortFunc(out, func(a, b ChatIntegration) int {
		return strings.Compare(a.Plugin+"\x00"+a.Def.GetName(), b.Plugin+"\x00"+b.Def.GetName())
	})
	return out
}

// ChatEndpoint reports whether actionID is an inbound endpoint of a usable
// plugin with chat services: only in a call of such an endpoint may the
// plugin ask for the person of a chat account.
func (m *Manager) ChatEndpoint(pluginID, actionID string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.info.ID != pluginID || e.info.Error != "" || e.manifest == nil || len(e.manifest.GetChatIntegrations()) == 0 {
			continue
		}
		return slices.ContainsFunc(e.manifest.GetActions(), func(a *pluginv1.Action) bool { return a.GetId() == actionID && a.GetInbound() != nil })
	}
	return false
}

// maxChatActions bounds the actions a plugin may ask for in chat.
const maxChatActions = 50

// checkChatActions: chat_actions need chat services and the grant
// chat.request; each names an action once, either one of the plugin's own
// (its id) or one of the core ("core." – the wiki checks those when the
// plugin asks: never actions of the administration, of rights or of keys).
func checkChatActions(mf *pluginv1.Manifest) error {
	list := mf.GetChatActions()
	if len(list) == 0 {
		return nil
	}
	switch {
	case len(mf.GetChatIntegrations()) == 0:
		return fmt.Errorf("chat_actions need chat_integrations")
	case !asksGrant(mf, sdkhost.GrantChatRequest):
		return fmt.Errorf("chat_actions need the grant %s", sdkhost.GrantChatRequest)
	case len(list) > maxChatActions:
		return fmt.Errorf("at most %d chat_actions", maxChatActions)
	}
	own := map[string]*pluginv1.Action{}
	for _, a := range mf.GetActions() {
		own[a.GetId()] = a
	}
	seen := map[string]bool{}
	for _, id := range list {
		if seen[id] {
			return fmt.Errorf("chat_actions: %s is listed twice", id)
		}
		seen[id] = true
		if strings.HasPrefix(id, "core.") {
			continue
		}
		a, ok := own[id]
		switch {
		case !ok:
			return fmt.Errorf("chat_actions: %s is no action of the plugin or of the core", id)
		case a.GetInbound() != nil || a.GetPublic():
			return fmt.Errorf("chat_actions: %s is an inbound endpoint or public", id)
		case !a.GetSafety().GetChanges():
			return fmt.Errorf("chat_actions: %s changes nothing (reading needs no confirmation)", id)
		}
	}
	return nil
}

// ChatActions returns the actions a usable plugin may ask for in chat and
// its own actions by id (nil when the plugin is not usable).
func (m *Manager) ChatActions(pluginID string) ([]string, map[string]*pluginv1.Action) {
	if m == nil {
		return nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.info.ID != pluginID || e.info.Error != "" || e.manifest == nil {
			continue
		}
		own := map[string]*pluginv1.Action{}
		for _, a := range e.manifest.GetActions() {
			own[a.GetId()] = a
		}
		return slices.Clone(e.manifest.GetChatActions()), own
	}
	return nil, nil
}
