package sdkplugins

import (
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestWithResources: what a manifest asks for makes the limits tighter;
// memory or time beyond the host's limit refuses the plugin; concurrent
// calls and request sizes only ever get tighter; what the host cannot
// enforce yet is refused.
func TestWithResources(t *testing.T) {
	host := sdkhost.DefaultLimits() // 1 GiB, 32 calls, 30 s
	mf := func(r *pluginv1.Resources) *pluginv1.Manifest { return &pluginv1.Manifest{Id: "acme.x", Resources: r} }
	l, err := withResources(mf(&pluginv1.Resources{MemoryMb: 256, MaxConcurrentCalls: 4, CallTimeoutMs: 5000}), host)
	if err != nil || l.MemoryBytes != 256<<20 || l.MaxConcurrent != 4 || l.CallTimeout != 5*time.Second {
		t.Fatalf("tighter limits: %+v %v", l, err)
	}
	if l, err := withResources(mf(&pluginv1.Resources{MaxConcurrentCalls: 1000}), host); err != nil || l.MaxConcurrent != host.MaxConcurrent {
		t.Fatalf("more calls than the host allows stay at the host's: %d %v", l.MaxConcurrent, err)
	}
	if l, err := withResources(mf(nil), host); err != nil || l != host {
		t.Fatalf("no resources: %+v %v", l, err)
	}
	for name, r := range map[string]*pluginv1.Resources{
		"more memory":   {MemoryMb: 2048},
		"longer calls":  {CallTimeoutMs: 31000},
		"cpu":           {CpuPercent: 50},
		"files quota":   {FilesQuotaMb: 10},
		"kv quota":      {KvQuotaKb: 10},
		"negative":      {MemoryMb: -1},
		"huge memory":   {MemoryMb: 1 << 40},
		"negative body": {MaxRequestKb: -5},
	} {
		if _, err := withResources(mf(r), host); err == nil {
			t.Errorf("%s is refused", name)
		}
	}
}
