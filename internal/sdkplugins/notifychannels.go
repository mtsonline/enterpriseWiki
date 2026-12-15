package sdkplugins

import (
	"context"
	"fmt"
	"slices"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Notification channels of SDK plugins (manifest: notification_channels;
// plan plan-sdk-benachrichtigungskanaele.md): the wiki's notifications go
// out through another service (a chat, push). The wiki decides who gets
// what (each person switches a channel on, the switches per kind apply)
// and retries; the plugin only delivers.

// ServesNotificationChannel is the extension service of notification channels.
const ServesNotificationChannel = "NotificationChannel"

// notifyChannelsMax is the most channels a plugin declares.
const notifyChannelsMax = 5

// NotifyChannel is a declared notification channel of a usable plugin.
type NotifyChannel struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// checkNotifyChannels: names once each (as editor commands), a label in
// English; config, output, patterns, icon and preview are refused; serves:
// NotificationChannel.
func checkNotifyChannels(mf *pluginv1.Manifest) error {
	defs := mf.GetNotificationChannels()
	if len(defs) == 0 {
		return nil
	}
	if len(defs) > notifyChannelsMax {
		return fmt.Errorf("notification_channels: at most %d", notifyChannelsMax)
	}
	if !slices.Contains(mf.GetServes(), ServesNotificationChannel) {
		return fmt.Errorf("notification_channels need serves: [%s]", ServesNotificationChannel)
	}
	seen := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !editorCommandRe.MatchString(name):
			return fmt.Errorf("notification channel %q: a name of lower-case letters, digits, - and _ (at most 40)", name)
		case seen[name]:
			return fmt.Errorf("notification channel %s is listed twice", name)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("notification channel %s: a label in English is required", name)
		case d.GetConfig().GetJson() != "" || d.GetOutput().GetJson() != "" || len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetPreview():
			return fmt.Errorf("notification channel %s: config, output, patterns, icon and preview are not offered for notification channels", name)
		}
		seen[name] = true
	}
	return nil
}

// NotifyChannels lists the notification channels of the usable plugins.
func (m *Manager) NotifyChannels() []NotifyChannel {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []NotifyChannel
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetNotificationChannels() {
			out = append(out, NotifyChannel{Plugin: e.info.ID, Def: d})
		}
	}
	return out
}

// Deliver asks the plugin to deliver a notification, with a call token of
// the person of c.
func (m *Manager) Deliver(ctx context.Context, pluginID string, req *pluginv1.DeliverRequest, c sdkhost.Call) (*pluginv1.DeliverResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.Deliver(ctx, req, c)
}
