package sdkplugins

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Analytics of SDK plugins (manifest: analytics_reports, serves
// Analytics; plan-sdk-analytics-technik.md). The plugin receives the page
// views, searches and downloads the statistics (site.stats) counted, only
// with what the statistics may count: a person only where the reader
// consented and the administration chose named readers, never a guest;
// search terms only where the statistics counts them (decision of the
// project owner of 16.12.2026). That is data of the whole wiki, so it
// needs the provider grant analytics.read, confirmed at the installation.
// Its reports are shown as tables on the statistics page
// (internal/app/sdkanalytics.go).

// ServesAnalytics is the extension service of analytics.
const ServesAnalytics = "Analytics"

// GrantAnalyticsRead is the provider grant of analytics.
const GrantAnalyticsRead = "analytics.read"

var reportNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

const maxReports = 20

// checkAnalytics: serves Analytics needs the grant analytics.read in the
// manifest; reports need serves Analytics, a name and an English label.
func checkAnalytics(mf *pluginv1.Manifest) error {
	serves := slices.Contains(mf.GetServes(), ServesAnalytics)
	reports := mf.GetAnalyticsReports()
	switch {
	case len(reports) > 0 && !serves:
		return fmt.Errorf("analytics_reports need serves: [%s]", ServesAnalytics)
	case serves && !slices.ContainsFunc(mf.GetGrants(), func(g *pluginv1.Grant) bool { return g.GetKey() == GrantAnalyticsRead }):
		return fmt.Errorf("serves %s needs the grant %s (it receives the page views of the whole wiki)", ServesAnalytics, GrantAnalyticsRead)
	case len(reports) > maxReports:
		return fmt.Errorf("analytics_reports: at most %d", maxReports)
	}
	seen := map[string]bool{}
	for _, r := range reports {
		switch {
		case !reportNameRe.MatchString(r.GetName()) || seen[r.GetName()]:
			return fmt.Errorf("analytics_reports: the name %q is not valid or not unique", r.GetName())
		case r.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("analytics_reports %s: a label in English is required", r.GetName())
		case r.GetConfig().GetJson() != "" || r.GetOutput().GetJson() != "" || len(r.GetPatterns()) > 0 || r.GetIcon() != "" || r.GetPreview():
			return fmt.Errorf("analytics_reports %s: only name, label and description are offered", r.GetName())
		}
		seen[r.GetName()] = true
	}
	return nil
}

// Report is a report of the analytics of a plugin.
type Report struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// AnalyticsPlugins lists the usable plugins that receive the hits: serves
// Analytics with the grant analytics.read confirmed.
func (m *Manager) AnalyticsPlugins() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || !slices.Contains(e.manifest.GetServes(), ServesAnalytics) || !slices.Contains(e.info.Grants, GrantAnalyticsRead) {
			continue
		}
		out = append(out, e.info.ID)
	}
	return out
}

// Reports lists the reports of the plugins that receive the hits.
func (m *Manager) Reports() []Report {
	if m == nil {
		return nil
	}
	ids := m.AnalyticsPlugins()
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Report
	for _, e := range m.entries {
		if !slices.Contains(ids, e.info.ID) {
			continue
		}
		for _, r := range e.manifest.GetAnalyticsReports() {
			out = append(out, Report{Plugin: e.info.ID, Def: r})
		}
	}
	return out
}

// RecordAnalytics hands a batch of hits to the plugin, starting it if
// needed; the deadline of ctx applies.
func (m *Manager) RecordAnalytics(ctx context.Context, pluginID string, batch *pluginv1.AnalyticsBatch) error {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return err
	}
	return p.RecordAnalytics(ctx, batch)
}

// AnalyticsReport asks the plugin for one of its reports; the deadline of
// ctx applies. The rows are not checked yet.
func (m *Manager) AnalyticsReport(ctx context.Context, pluginID string, req *pluginv1.AnalyticsReportRequest) (*pluginv1.AnalyticsReportResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.AnalyticsReport(ctx, req)
}
