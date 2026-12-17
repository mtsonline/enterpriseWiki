package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckAuditSink: audit_sink with serves AuditSink and the grant
// audit.export, each only with the others.
func TestCheckAuditSink(t *testing.T) {
	good := func() *pluginv1.Manifest {
		return &pluginv1.Manifest{Id: "example.test", AuditSink: true, Serves: []string{ServesAuditSink}, Grants: []*pluginv1.Grant{{Key: GrantAuditExport, Optional: true}}}
	}
	if err := checkAuditSink(good()); err != nil {
		t.Fatal(err)
	}
	if err := checkAuditSink(&pluginv1.Manifest{Id: "example.test"}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		f    func(*pluginv1.Manifest)
		want string
	}{
		"not served":   {func(m *pluginv1.Manifest) { m.Serves = nil }, "serves: [AuditSink]"},
		"served alone": {func(m *pluginv1.Manifest) { m.AuditSink = false }, "needs audit_sink"},
		"no grant":     {func(m *pluginv1.Manifest) { m.Grants = nil }, "audit.export"},
	} {
		m := good()
		c.f(m)
		if err := checkAuditSink(m); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
