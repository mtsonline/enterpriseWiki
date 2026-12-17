package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The analytics of SDK plugins (plan-sdk-analytics-technik.md; manifest in
// internal/sdkplugins/analytics.go). The statistics (site.stats) decides
// what is counted and hands its hits over (coreplugin.Analytics); here
// they are kept in analytics_outbox, one row per plugin that receives
// them, in the transaction of the counts, and the job plugin.analytics
// delivers them at least once, in batches, waiting longer after each
// failure. What is not delivered within core.plugins.sdk_analytics_keep_days
// is removed and noted in the audit log; rows of a plugin that no longer
// receives hits are removed at once, and a person's rows go with the
// person (ON DELETE CASCADE).

// wireAnalytics connects the statistics with the plugins.
func (a *App) wireAnalytics() {
	a.Analytics.SetSink(func() bool {
		return a.Instance != nil && a.Instance.SDK != nil && len(a.Instance.SDK.AnalyticsPlugins()) > 0
	}, a.keepHits)
	a.Analytics.SetReports(a.AnalyticsReports, a.AnalyticsReport)
}

// keepHits keeps the hits for every plugin that receives them, in tx.
func (a *App) keepHits(ctx context.Context, tx pgx.Tx, hits []coreplugin.AnalyticsHit) error {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	plugins := a.Instance.SDK.AnalyticsPlugins()
	if len(plugins) == 0 || len(hits) == 0 {
		return nil
	}
	var ps, kinds, okinds, queries, ckinds []string
	var ats []time.Time
	var oids []int64
	var users []*int64
	var cvers []int32
	for _, p := range plugins {
		for _, h := range hits {
			var uid *int64
			if h.UserID > 0 {
				id := h.UserID
				uid = &id
			}
			ps, kinds, okinds, queries = append(ps, p), append(kinds, h.Kind), append(okinds, h.ObjectKind), append(queries, h.Query)
			ats, oids, users = append(ats, h.At), append(oids, h.ObjectID), append(users, uid)
			ckinds, cvers = append(ckinds, h.ConsentKind), append(cvers, int32(h.ConsentVersion)) // #nosec G115 -- a version number of a consent
		}
	}
	// a reader deleted meanwhile is left out (the hit stays without them)
	_, err := tx.Exec(ctx, `INSERT INTO analytics_outbox (plugin, at, kind, object_kind, object_id, user_id, consent_kind, consent_version, query)
		SELECT p, t, k, ok, oi, (SELECT u.id FROM users u WHERE u.id = x.uid), ck, cv, q
		FROM unnest($1::text[], $2::timestamptz[], $3::text[], $4::text[], $5::bigint[], $6::bigint[], $7::text[], $8::int[], $9::text[]) AS x(p, t, k, ok, oi, uid, ck, cv, q)`,
		ps, ats, kinds, okinds, oids, users, ckinds, cvers, queries)
	return err
}

// analyticsBatches is the most batches per run and plugin.
const analyticsBatches = 20

// deliverAnalytics hands the waiting hits to the plugins (job
// plugin.analytics).
func (a *App) deliverAnalytics(ctx context.Context) error {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	plugins := a.Instance.SDK.AnalyticsPlugins()
	cfg := a.Config.Get()
	keep := time.Duration(limits.Value(cfg, limits.SDKAnalyticsKeepDays)) * 24 * time.Hour
	if err := a.dropHits(ctx, plugins, keep); err != nil {
		return err
	}
	var errs []error
	for _, p := range plugins {
		for range analyticsBatches {
			sent, err := a.deliverHits(ctx, p, int(limits.Value(cfg, limits.SDKAnalyticsBatch)))
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", p, err))
			}
			if err != nil || sent == 0 {
				break
			}
		}
	}
	return errors.Join(errs...)
}

// dropHits removes the rows of plugins that no longer receive hits, and
// those older than keep (with an entry in the audit log per plugin).
func (a *App) dropHits(ctx context.Context, plugins []string, keep time.Duration) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM analytics_outbox WHERE NOT (plugin = ANY($1))`, plugins); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `WITH gone AS (DELETE FROM analytics_outbox WHERE created_at < now() - $1 * interval '1 second' RETURNING plugin)
			SELECT plugin, count(*) FROM gone GROUP BY plugin`, int64(keep/time.Second))
		if err != nil {
			return err
		}
		type dropped struct {
			plugin string
			n      int64
		}
		var list []dropped
		for rows.Next() {
			var d dropped
			if err := rows.Scan(&d.plugin, &d.n); err != nil {
				rows.Close()
				return err
			}
			list = append(list, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, d := range list {
			if err := audit.Log(ctx, tx, "plugin.analytics.expired", "plugin", 0, nil, map[string]any{"plugin": d.plugin, "hits": d.n}); err != nil {
				return err
			}
		}
		return nil
	})
}

// deliverHits sends one batch of the due hits of a plugin and reports how
// many it sent. The rows stay locked while the plugin is asked, so only
// one node sends them; they are removed when the plugin took them, else
// tried again later (1 minute, doubling, at most an hour).
func (a *App) deliverHits(ctx context.Context, plugin string, max int) (int, error) {
	sent := 0
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		// the reader only while the consent still holds (withdrawn: the hit
		// goes without them)
		rows, err := tx.Query(ctx, `SELECT o.id, o.at, o.kind, o.object_kind, o.object_id,
				CASE WHEN o.user_id IS NOT NULL AND EXISTS (SELECT 1 FROM consents c WHERE c.user_id = o.user_id
					AND c.kind = o.consent_kind AND c.version = o.consent_version AND c.granted) THEN o.user_id ELSE 0 END, o.query
			FROM analytics_outbox o WHERE o.plugin = $1 AND o.next_at <= now() ORDER BY o.id LIMIT $2 FOR UPDATE OF o SKIP LOCKED`, plugin, max)
		if err != nil {
			return err
		}
		var ids []int64
		batch := &pluginv1.AnalyticsBatch{}
		for rows.Next() {
			var id, oid, uid int64
			var at time.Time
			var kind, okind, query string
			if err := rows.Scan(&id, &at, &kind, &okind, &oid, &uid, &query); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
			batch.Hits = append(batch.Hits, analyticsHit(a.Site, at, kind, okind, oid, uid, query))
		}
		rows.Close()
		if err := rows.Err(); err != nil || len(ids) == 0 {
			return err
		}
		tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := a.Instance.SDK.RecordAnalytics(tctx, plugin, batch); err != nil {
			a.Log.Warn("SDK plugin: hits not delivered", "plugin", plugin, "hits", len(ids), "err", err)
			_, uerr := tx.Exec(ctx, `UPDATE analytics_outbox SET attempts = attempts + 1,
				next_at = now() + least(interval '1 hour', interval '1 minute' * power(2, least(attempts, 10)))
				WHERE id = ANY($1)`, ids)
			return uerr
		}
		sent = len(ids)
		_, err = tx.Exec(ctx, `DELETE FROM analytics_outbox WHERE id = ANY($1)`, ids)
		return err
	})
	return sent, err
}

// analyticsHit is a row of the outbox as the plugin receives it.
func analyticsHit(site string, at time.Time, kind, okind string, oid, uid int64, query string) *pluginv1.AnalyticsBatch_Hit {
	h := &pluginv1.AnalyticsBatch_Hit{At: timestamppb.New(at), Kind: kind, Query: query, Site: site}
	if okind != "" {
		h.Object = &pluginv1.ObjectRef{Kind: okind, Id: strconv.FormatInt(oid, 10)}
	}
	if uid > 0 {
		h.Person = &pluginv1.PersonRef{Id: uid}
	}
	return h
}

// AnalyticsReports lists the reports of the plugins that receive hits.
func (a *App) AnalyticsReports() []coreplugin.AnalyticsReport {
	out := []coreplugin.AnalyticsReport{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out
	}
	for _, r := range a.Instance.SDK.Reports() {
		out = append(out, coreplugin.AnalyticsReport{Plugin: r.Plugin, Report: r.Def.GetName(), Label: r.Def.GetLabel().GetText(), Description: r.Def.GetDescription().GetText()})
	}
	return out
}

// Report limits: rows, size of the answer, columns.
const (
	maxReportRows    = 1000
	maxReportBytes   = 256 << 10
	maxReportColumns = 20
)

// AnalyticsReport asks a plugin for one of its reports over the span and
// checks the answer: an array of flat objects with the same keys, values
// text or numbers, within the limits. Anything else is refused.
func (a *App) AnalyticsReport(ctx context.Context, plugin, report string, from, to time.Time) (*coreplugin.AnalyticsTable, error) {
	known := false
	for _, r := range a.AnalyticsReports() {
		known = known || (r.Plugin == plugin && r.Report == report)
	}
	if !known {
		return nil, apperr.NotFound("report")
	}
	if to.Before(from) || to.Sub(from) > 3*366*24*time.Hour {
		return nil, apperr.BadRequest("the span of a report is at most three years, from before to")
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := a.Instance.SDK.AnalyticsReport(tctx, plugin, &pluginv1.AnalyticsReportRequest{
		Context: &pluginv1.CallContext{Site: a.Site}, Report: report, From: timestamppb.New(from), To: timestamppb.New(to)})
	if err != nil {
		a.Log.Warn("SDK plugin: report not answered", "plugin", plugin, "report", report, "err", err)
		return nil, apperr.Busy("the report of the plugin is not available right now")
	}
	return checkReport(res.GetRowsJson())
}

// checkReport checks the rows of a report (see AnalyticsReport).
func checkReport(raw string) (*coreplugin.AnalyticsTable, error) {
	if len(raw) > maxReportBytes {
		return nil, apperr.BadRequest("the report of the plugin cannot be shown: it is larger than 256 KB")
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil, apperr.BadRequest("the report of the plugin cannot be shown: it is not a list of rows")
	}
	if len(rows) > maxReportRows {
		return nil, apperr.BadRequest("the report of the plugin cannot be shown: it has more than 1000 rows")
	}
	t := &coreplugin.AnalyticsTable{Columns: []string{}, Rows: []map[string]any{}}
	if len(rows) == 0 {
		return t, nil
	}
	for k := range rows[0] {
		t.Columns = append(t.Columns, k)
	}
	if len(t.Columns) > maxReportColumns {
		return nil, apperr.BadRequest("the report of the plugin cannot be shown: it has more than 20 columns")
	}
	slices.Sort(t.Columns)
	for _, r := range rows {
		if len(r) != len(t.Columns) {
			return nil, apperr.BadRequest("the report of the plugin cannot be shown: its rows have different columns")
		}
		row := map[string]any{}
		for _, c := range t.Columns {
			v, ok := r[c]
			if !ok {
				return nil, apperr.BadRequest("the report of the plugin cannot be shown: its rows have different columns")
			}
			var s string
			var n float64
			switch {
			case json.Unmarshal(v, &s) == nil:
				row[c] = s
			case json.Unmarshal(v, &n) == nil:
				row[c] = n
			default:
				return nil, apperr.BadRequest("the report of the plugin cannot be shown: a value is neither text nor a number")
			}
		}
		t.Rows = append(t.Rows, row)
	}
	return t, nil
}
