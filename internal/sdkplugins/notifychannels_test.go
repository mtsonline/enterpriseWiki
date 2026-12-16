package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckNotifyChannels: names once each with an English label, served
// NotificationChannel; config, output, patterns, icon and preview refused.
func TestCheckNotifyChannels(t *testing.T) {
	mf := func(f func(*pluginv1.NamedDef)) *pluginv1.Manifest {
		d := &pluginv1.NamedDef{Name: "chat", Label: &pluginv1.LocalizedText{Text: map[string]string{"en": "Chat"}}}
		if f != nil {
			f(d)
		}
		return &pluginv1.Manifest{Id: "example.test", Serves: []string{ServesNotificationChannel}, NotificationChannels: []*pluginv1.NamedDef{d}}
	}
	if err := checkNotifyChannels(mf(nil)); err != nil {
		t.Fatalf("a good channel: %v", err)
	}
	for name, c := range map[string]struct {
		mf   *pluginv1.Manifest
		want string
	}{
		"no label":   {mf(func(d *pluginv1.NamedDef) { d.Label = nil }), "label in English"},
		"bad name":   {mf(func(d *pluginv1.NamedDef) { d.Name = "Chat!" }), "a name of"},
		"config":     {mf(func(d *pluginv1.NamedDef) { d.Config = &pluginv1.Schema{Json: `{"type": "object"}`} }), "not offered"},
		"not served": {func() *pluginv1.Manifest { m := mf(nil); m.Serves = nil; return m }(), "serves"},
		"listed twice": {func() *pluginv1.Manifest {
			m := mf(nil)
			m.NotificationChannels = append(m.NotificationChannels, m.NotificationChannels[0])
			return m
		}(), "twice"},
	} {
		if err := checkNotifyChannels(c.mf); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
