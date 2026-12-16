package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckUploadScanner: upload_scanner with serves UploadScanner and the
// grant files.inspect, each only with the others.
func TestCheckUploadScanner(t *testing.T) {
	good := func() *pluginv1.Manifest {
		return &pluginv1.Manifest{Id: "example.test", UploadScanner: true, Serves: []string{ServesUploadScanner}, Grants: []*pluginv1.Grant{{Key: GrantFilesInspect, Optional: true}}}
	}
	if err := checkUploadScanner(good()); err != nil {
		t.Fatal(err)
	}
	if err := checkUploadScanner(&pluginv1.Manifest{Id: "example.test"}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		f    func(*pluginv1.Manifest)
		want string
	}{
		"not served":   {func(m *pluginv1.Manifest) { m.Serves = nil }, "serves: [UploadScanner]"},
		"served alone": {func(m *pluginv1.Manifest) { m.UploadScanner = false }, "needs upload_scanner"},
		"no grant":     {func(m *pluginv1.Manifest) { m.Grants = nil }, "files.inspect"},
	} {
		m := good()
		c.f(m)
		if err := checkUploadScanner(m); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
