package sdkplugins

import (
	"context"
	"fmt"
	"slices"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Audit sinks of SDK plugins (manifest: audit_sink, serves AuditSink):
// copies of the audit log for other systems (SIEM, archive). A plugin
// receives every entry of every site, so it needs the provider grant
// audit.export, which the administration confirms when it installs the
// plugin (decision of the project owner of 16.12.2026). The wiki sends the
// entries in order, at least once, and keeps its place per site
// (internal/app/sdkauditsink.go).

// ServesAuditSink is the extension service of audit sinks.
const ServesAuditSink = "AuditSink"

// GrantAuditExport is the provider grant an audit sink needs.
const GrantAuditExport = "audit.export"

// checkAuditSink: audit_sink needs serves AuditSink and the grant
// audit.export in the manifest, and the other way round.
func checkAuditSink(mf *pluginv1.Manifest) error {
	serves := slices.Contains(mf.GetServes(), ServesAuditSink)
	switch {
	case mf.GetAuditSink() && !serves:
		return fmt.Errorf("audit_sink needs serves: [%s]", ServesAuditSink)
	case serves && !mf.GetAuditSink():
		return fmt.Errorf("serves %s needs audit_sink: true", ServesAuditSink)
	case mf.GetAuditSink() && !slices.ContainsFunc(mf.GetGrants(), func(g *pluginv1.Grant) bool { return g.GetKey() == GrantAuditExport }):
		return fmt.Errorf("audit_sink needs the grant %s (it receives every entry of the audit log)", GrantAuditExport)
	}
	return nil
}

// AuditSinks lists the usable plugins that receive the audit log: audit_sink
// with the grant audit.export confirmed.
func (m *Manager) AuditSinks() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || !e.manifest.GetAuditSink() || !slices.Contains(e.info.Grants, GrantAuditExport) {
			continue
		}
		out = append(out, e.info.ID)
	}
	return out
}

// WriteAudit hands a batch of the audit log to the plugin, starting it if
// needed; the deadline of ctx applies.
func (m *Manager) WriteAudit(ctx context.Context, pluginID string, batch *pluginv1.AuditBatch) (*pluginv1.AuditBatchResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.WriteAudit(ctx, batch)
}
