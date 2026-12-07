package sdkplugins

import (
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckSupported: what the contract describes but this host does not
// enforce yet is refused, so no plugin relies on a check that never runs.
func TestCheckSupported(t *testing.T) {
	mf := func(a *pluginv1.Action) *pluginv1.Manifest {
		a.Id = "acme.x.y"
		return &pluginv1.Manifest{Id: "acme.x", Actions: []*pluginv1.Action{a}}
	}
	if err := checkSupported(mf(&pluginv1.Action{Category: pluginv1.Action_CATEGORY_ACTION,
		Safety: &pluginv1.Safety{Changes: true, RecentSignIn: true}})); err != nil {
		t.Fatalf("a plain action: %v", err)
	}
	for name, a := range map[string]*pluginv1.Action{
		"protocol":   {Category: pluginv1.Action_CATEGORY_PROTOCOL},
		"inbound":    {Category: pluginv1.Action_CATEGORY_ACTION, Inbound: &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_HMAC_SHA256}},
		"body limit": {Category: pluginv1.Action_CATEGORY_ACTION, Safety: &pluginv1.Safety{BodyLimit: "acme.x.body_kb"}},
	} {
		if err := checkSupported(mf(a)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
