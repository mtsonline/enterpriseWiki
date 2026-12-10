package sdkplugins

import (
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

// TestLimitsFrom: the expert settings set memory, file size and open
// files of every plugin; the rest are the host's defaults.
func TestLimitsFrom(t *testing.T) {
	c := &config.Config{Limits: map[string]int64{limits.SDKMemoryMB: 300, limits.SDKFileMB: 7, limits.SDKOpenFiles: 200, limits.SDKProcesses: 300}}
	l := LimitsFrom(c)
	if l.MemoryBytes != 300<<20 || l.FileBytes != 7<<20 || l.OpenFiles != 200 || l.Processes != 300 {
		t.Fatalf("limits %+v", l)
	}
	if d := sdkhost.DefaultLimits(); l.CallTimeout != d.CallTimeout || l.MaxMessage != d.MaxMessage {
		t.Fatalf("the other limits are not the defaults: %+v", l)
	}
	if d := LimitsFrom(&config.Config{}); d.MemoryBytes != 1024<<20 || d.FileBytes != 1024<<20 || d.OpenFiles != 1024 || d.Processes != 4096 {
		t.Fatalf("defaults %+v", d)
	}
}
