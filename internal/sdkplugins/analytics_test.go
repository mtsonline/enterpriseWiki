package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckAnalytics: serves Analytics needs the grant analytics.read;
// reports need serves Analytics, a valid unique name and an English label,
// and nothing the host does not offer.
func TestCheckAnalytics(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "Top"}}
	grant := []*pluginv1.Grant{{Key: GrantAnalyticsRead}}
	mf := func(serves bool, grants []*pluginv1.Grant, reports ...*pluginv1.NamedDef) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Grants: grants, AnalyticsReports: reports}
		if serves {
			m.Serves = []string{ServesAnalytics}
		}
		return m
	}
	for name, m := range map[string]*pluginv1.Manifest{
		"no analytics":   mf(false, nil),
		"receiving only": mf(true, grant),
		"with a report":  mf(true, grant, &pluginv1.NamedDef{Name: "top-pages", Label: label}),
	} {
		if err := checkAnalytics(m); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]struct {
		m    *pluginv1.Manifest
		want string
	}{
		"no grant":            {mf(true, nil), "needs the grant analytics.read"},
		"reports, no service": {mf(false, grant, &pluginv1.NamedDef{Name: "top", Label: label}), "need serves"},
		"a bad name":          {mf(true, grant, &pluginv1.NamedDef{Name: "Top Pages", Label: label}), "not valid"},
		"twice":               {mf(true, grant, &pluginv1.NamedDef{Name: "top", Label: label}, &pluginv1.NamedDef{Name: "top", Label: label}), "not unique"},
		"no English label":    {mf(true, grant, &pluginv1.NamedDef{Name: "top", Label: &pluginv1.LocalizedText{Text: map[string]string{"de": "Top"}}}), "in English"},
		"a config":            {mf(true, grant, &pluginv1.NamedDef{Name: "top", Label: label, Config: &pluginv1.Schema{Json: `{"type": "object"}`}}), "only name, label and description"},
	} {
		if err := checkAnalytics(c.m); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
