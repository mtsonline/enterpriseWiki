package sdkplugins

import (
	"fmt"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// withResources are the limits of one plugin: the host's limits (the
// expert settings and the host's defaults), made tighter where the
// manifest asks for less (resources). Memory and the time of a call are
// what the plugin needs: asking for more than the host allows refuses the
// plugin, naming the limit, rather than giving it less than it says it
// needs. Concurrent calls (and the size of a request, MaxRequest) only
// protect the plugin: the tighter value applies. What the host cannot
// enforce yet (a share of the CPU, quotas of files and of a key-value
// store) is refused rather than promised.
func withResources(mf *pluginv1.Manifest, l sdkhost.Limits) (sdkhost.Limits, error) {
	r := mf.GetResources()
	if r == nil {
		return l, nil
	}
	if l == (sdkhost.Limits{}) {
		l = sdkhost.DefaultLimits() // what the host would take for "none set"
	}
	switch {
	case r.GetCpuPercent() != 0:
		return l, fmt.Errorf("resources: cpu_percent is not enforced for SDK plugins yet")
	case r.GetFilesQuotaMb() != 0:
		return l, fmt.Errorf("resources: files_quota_mb is not enforced for SDK plugins yet")
	case r.GetKvQuotaKb() != 0:
		return l, fmt.Errorf("resources: kv_quota_kb is not enforced for SDK plugins yet")
	case r.GetMemoryMb() < 0 || r.GetMaxConcurrentCalls() < 0 || r.GetCallTimeoutMs() < 0 || r.GetMaxRequestKb() < 0:
		return l, fmt.Errorf("resources: values are positive (0: the host's limit)")
	}
	if mb := r.GetMemoryMb(); mb > 0 {
		b := uint64(mb) << 20 // #nosec G115 -- positive, checked above
		if mb > 1<<20 || (l.MemoryBytes != 0 && b > l.MemoryBytes) {
			return l, fmt.Errorf("resources: memory_mb %d is more than this wiki allows (%d MB, expert setting core.plugins.sdk_memory_mb)", mb, l.MemoryBytes>>20)
		}
		l.MemoryBytes = b
	}
	if n := int(r.GetMaxConcurrentCalls()); n > 0 && n < l.MaxConcurrent {
		l.MaxConcurrent = n
	}
	if ms := r.GetCallTimeoutMs(); ms > 0 {
		d := time.Duration(ms) * time.Millisecond
		if ms > int64(l.CallTimeout/time.Millisecond) {
			return l, fmt.Errorf("resources: call_timeout_ms %d is more than this wiki allows (%d)", ms, l.CallTimeout.Milliseconds())
		}
		l.CallTimeout = d
	}
	return l, nil
}

// MaxBody is the largest request body of the action a of the plugin id:
// the plugin's own limit of the action (safety.body_limit, as the expert
// settings set it) up to the ceiling of the administration, or else the
// limit for calls of plugins; lowered by the manifest (MaxRequest).
func (m *Manager) MaxBody(id string, a *pluginv1.Action, configured map[string]int64, general, ceiling int64) int64 {
	max := general
	if key := a.GetSafety().GetBodyLimit(); key != "" {
		if e := m.entry(id); e != nil && e.manifest != nil {
			if l := limitDef(e.manifest, key); l != nil {
				max = min(limitBytes(l, m.Limits(id, configured)[key]), ceiling)
			}
		}
	}
	return m.MaxRequest(id, max)
}

// MaxRequest is the largest request body for the plugin id: the expert
// setting maxBody, or less where its manifest asks for less
// (resources.max_request_kb).
func (m *Manager) MaxRequest(id string, maxBody int64) int64 {
	e := m.entry(id)
	if e == nil || e.manifest == nil {
		return maxBody
	}
	if kb := e.manifest.GetResources().GetMaxRequestKb(); kb > 0 && kb<<10 < maxBody {
		return kb << 10
	}
	return maxBody
}
