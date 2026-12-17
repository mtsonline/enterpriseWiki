package sdkplugins

import (
	"maps"
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckInboundMail: addresses for e-mail need serves InboundMail, the
// grant mail.inbound, and per entry an address starting with the plugin id
// (fixed parts or placeholders), an English label; two addresses may not
// match the same mail.
func TestCheckInboundMail(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "Board"}}
	mf := func(change func(*pluginv1.Manifest)) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Id: "acme.kanban", Serves: []string{ServesInboundMail}, Grants: []*pluginv1.Grant{{Key: GrantMailInbound}},
			InboundMail: []*pluginv1.InboundMailDef{{Address: "acme.kanban+{board}", Label: label}, {Address: "acme.kanban+card+{card}", Label: label, MaxKb: 512}}}
		if change != nil {
			change(m)
		}
		return m
	}
	if err := checkInboundMail(mf(nil)); err != nil {
		t.Fatalf("two addresses of a board: %v", err)
	}
	add := func(addr string) func(*pluginv1.Manifest) {
		return func(m *pluginv1.Manifest) {
			m.InboundMail = append(m.InboundMail, &pluginv1.InboundMailDef{Address: addr, Label: label})
		}
	}
	for name, c := range map[string]struct {
		change func(*pluginv1.Manifest)
		want   string
	}{
		"no service":     {func(m *pluginv1.Manifest) { m.Serves = nil }, "needs serves"},
		"service, none":  {func(m *pluginv1.Manifest) { m.InboundMail = nil }, "needs inbound_mail"},
		"no grant":       {func(m *pluginv1.Manifest) { m.Grants = nil }, "mail.inbound"},
		"another id":     {add("acme.other+{x}"), "start with the plugin id"},
		"no id at all":   {add("{x}+acme.kanban"), "start with the plugin id"},
		"upper case":     {add("acme.kanban+Board"), "neither a placeholder"},
		"a dot":          {add("acme.kanban+a.b"), "neither a placeholder"},
		"empty part":     {add("acme.kanban++x"), "neither a placeholder"},
		"placeholder 2x": {add("acme.kanban+x+{a}+{a}"), "stands twice"},
		"too long":       {add("acme.kanban+a+b+c+d+e"), "at most"},
		"overlap":        {add("acme.kanban+card+{other}"), "same addresses"},
		"overlap fixed":  {add("acme.kanban+inbox"), "same addresses"},
		"no label":       {func(m *pluginv1.Manifest) { m.InboundMail[0].Label = nil }, "in English"},
		"negative size":  {func(m *pluginv1.Manifest) { m.InboundMail[0].MaxKb = -1 }, "negative"},
	} {
		err := checkInboundMail(mf(c.change))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	if err := checkInboundMail(mf(add("acme.kanban"))); err != nil {
		t.Errorf("the plugin id alone is an address: %v", err)
	}
}

// TestMatchAddress: a sub-address matches with the values of its
// placeholders; anything else does not.
func TestMatchAddress(t *testing.T) {
	for _, c := range []struct {
		address, sub string
		values       map[string]string
	}{
		{"acme.kanban+{board}", "acme.kanban+42", map[string]string{"board": "42"}},
		{"acme.kanban+card+{card}", "acme.kanban+card+x_1-2", map[string]string{"card": "x_1-2"}},
		{"acme.kanban", "acme.kanban", map[string]string{}},
		{"acme.kanban+{board}", "acme.kanban", nil},
		{"acme.kanban+{board}", "acme.kanban+4+2", nil},
		{"acme.kanban+{board}", "acme.kanban+a.b", nil},
		{"acme.kanban+{board}", "acme.kanbanx+42", nil},
		{"acme.kanban+card+{card}", "acme.kanban+cards+1", nil},
		{"acme.kanban+{board}", "acme.kanban+" + strings.Repeat("a", 65), nil},
	} {
		got, ok := MatchAddress("acme.kanban", c.address, c.sub)
		if ok != (c.values != nil) || (ok && !maps.Equal(got, c.values)) {
			t.Errorf("%s ~ %s: %v %v, want %v", c.address, c.sub, got, ok, c.values)
		}
	}
	if _, ok := MatchAddress("acme.other", "acme.kanban+{board}", "acme.kanban+1"); ok {
		t.Error("an address of another plugin matches")
	}
}
