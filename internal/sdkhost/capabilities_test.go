//go:build linux

package sdkhost

import (
	"context"
	"slices"
	"testing"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestHelloCapabilities: the handshake tells the plugin the capabilities
// the host offers, exactly the list the host checks requires against.
func TestHelloCapabilities(t *testing.T) {
	sum := []byte("manifest")
	hello := make(chan helloResult, 1)
	s := &hostService{p: &Plugin{spec: Spec{ID: "acme.x", Version: "1.0.0", ManifestSHA256: sum}}, secret: "s",
		session: &sessionBox{}, hello: hello, refuse: make(chan error, 1)}
	res, err := s.Hello(context.Background(), &pluginv1.HelloRequest{StartSecret: "s", Protocols: []string{plugin.Protocol},
		Transport: plugin.Transport, PluginId: "acme.x", PluginVersion: "1.0.0", ManifestSha256: sum})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.GetCapabilities(); !slices.Equal(got, Capabilities()) || len(got) == 0 || !slices.IsSorted(got) {
		t.Fatalf("capabilities: %v", got)
	}
	for _, c := range res.GetCapabilities() {
		if !Offers(c) {
			t.Fatalf("%s is told but not offered", c)
		}
	}
	if Offers("kv@1") {
		t.Fatal("kv@1 is offered, but the host has no KeyValue service")
	}
	if !Offers("media@1") {
		t.Fatal("media@1 is not offered, but the host has the Media service")
	}
}
