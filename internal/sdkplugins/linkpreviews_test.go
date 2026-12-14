package sdkplugins

import (
	"net/url"
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckLinkPreviews: patterns of the hosts of a declared connection,
// "*" for one part of the path only, http only to this computer; the
// extension service must be served.
func TestCheckLinkPreviews(t *testing.T) {
	mf := func(conn string, patterns ...string) *pluginv1.Manifest {
		return &pluginv1.Manifest{Id: "example.test", Serves: []string{ServesLinkPreviews},
			Connections:  []*pluginv1.ConnectionDef{{Name: "tracker", Hosts: []string{"tracker.example.com", "localhost:8180"}}},
			LinkPreviews: []*pluginv1.LinkPreviewDef{{Name: "issue", Connection: conn, Patterns: patterns}}}
	}
	got, err := checkLinkPreviews(mf("tracker", "https://tracker.example.com/browse/*", "http://localhost:8180/realms/x/account/*"))
	if err != nil {
		t.Fatal(err)
	}
	p, local := got["issue"][0], got["issue"][1]
	for _, c := range []struct {
		pattern linkPattern
		addr    string
		want    bool
	}{
		{p, "https://tracker.example.com/browse/X-1", true},
		{p, "https://TRACKER.example.com:443/browse/X-1", true},
		{p, "https://tracker.example.com/browse/X-1/more", false}, // "*" is one part
		{p, "https://tracker.example.com/browse/", false},
		{p, "http://tracker.example.com/browse/X-1", false},     // another scheme
		{p, "https://tracker.example.org/browse/X-1", false},    // another host
		{p, "https://u@tracker.example.com/browse/X-1", false},  // with a user
		{p, "https://tracker.example.com:8443/browse/X", false}, // another port
		{local, "http://localhost:8180/realms/x/account/profile", true},
	} {
		u, err := url.Parse(c.addr)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.pattern.match(u); got != c.want {
			t.Errorf("%s: %v, want %v", c.addr, got, c.want)
		}
	}
	for _, c := range []struct {
		m    *pluginv1.Manifest
		want string
	}{
		{mf("other", "https://tracker.example.com/*"), "not a connection"},
		{mf("tracker", "https://evil.example.com/*"), "not one of the hosts"},
		{mf("tracker", "http://tracker.example.com/*"), "http only to this computer"},
		{mf("tracker", "https://*.example.com/x"), "only in the path"},
		{mf("tracker", "https://tracker.example.com/a/**"), "one part"},
		{mf("tracker", "https://tracker.example.com/a?x=*"), "without query"},
		{mf("tracker", "https://tracker.example.com/{settings.path}/*"), "settings references"},
		{mf("tracker"), "between 1 and"},
		{&pluginv1.Manifest{Id: "example.test", LinkPreviews: []*pluginv1.LinkPreviewDef{{Name: "a"}}}, "serves"},
	} {
		if _, err := checkLinkPreviews(c.m); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.m.GetLinkPreviews(), err, c.want)
		}
	}
}
