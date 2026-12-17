package coreplugin

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// AnalyticsHit is a page view, search or download that the statistics
// (site.stats) counted, for the analytics of SDK plugins
// (plan-sdk-analytics-technik.md). The statistics decides what goes into
// it: a person only with the reader's consent and the setting for named
// readers, never a guest; a search term only where the statistics counts
// them. The time is rounded to the minute.
type AnalyticsHit struct {
	At time.Time
	// Kind is "view", "search" or "download".
	Kind string
	// ObjectKind and ObjectID name what was seen ("element", "category",
	// "attachment", "medium"); none for a search.
	ObjectKind string
	ObjectID   int64
	// UserID is 0 unless the reader is named (see above); then
	// ConsentKind and ConsentVersion name the consent it rests on, checked
	// again when the hit is delivered (withdrawn: delivered without them).
	UserID         int64
	ConsentKind    string
	ConsentVersion int
	Query          string
}

// AnalyticsReport names a report of the analytics of a plugin.
type AnalyticsReport struct {
	Plugin      string            `json:"plugin"`
	Report      string            `json:"report"`
	Label       map[string]string `json:"label"`
	Description map[string]string `json:"description,omitempty"`
}

// AnalyticsTable is a report as the statistics page shows it: the columns
// and the rows, each value text or a number (checked by the app).
type AnalyticsTable struct {
	Columns []string         `json:"columns"`
	Rows    []map[string]any `json:"rows"`
}

// Analytics passes the hits of the statistics on to the analytics of SDK
// plugins and lets the statistics show their reports. The app sets the
// sink (SetSink) and the reports (SetReports); without a sink, Wanted is
// false and the statistics keeps no hits.
type Analytics struct {
	mu      sync.RWMutex
	wanted  func() bool
	record  func(ctx context.Context, tx pgx.Tx, hits []AnalyticsHit) error
	reports func() []AnalyticsReport
	report  func(ctx context.Context, plugin, report string, from, to time.Time) (*AnalyticsTable, error)
}

// SetReports sets how the reports are listed and asked for.
func (a *Analytics) SetReports(list func() []AnalyticsReport, ask func(ctx context.Context, plugin, report string, from, to time.Time) (*AnalyticsTable, error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reports, a.report = list, ask
}

// Reports lists the reports of the plugins that receive hits.
func (a *Analytics) Reports() []AnalyticsReport {
	if a == nil {
		return []AnalyticsReport{}
	}
	a.mu.RLock()
	list := a.reports
	a.mu.RUnlock()
	if list == nil {
		return []AnalyticsReport{}
	}
	return list()
}

// Report asks a plugin for a report over the span from-to.
func (a *Analytics) Report(ctx context.Context, plugin, report string, from, to time.Time) (*AnalyticsTable, error) {
	var ask func(ctx context.Context, plugin, report string, from, to time.Time) (*AnalyticsTable, error)
	if a != nil {
		a.mu.RLock()
		ask = a.report
		a.mu.RUnlock()
	}
	if ask == nil {
		return &AnalyticsTable{Columns: []string{}, Rows: []map[string]any{}}, nil
	}
	return ask(ctx, plugin, report, from, to)
}

// SetSink sets who wants hits (wanted) and how they are kept in the
// transaction of the counts (record: the outbox of the deliveries).
func (a *Analytics) SetSink(wanted func() bool, record func(ctx context.Context, tx pgx.Tx, hits []AnalyticsHit) error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.wanted, a.record = wanted, record
}

// Wanted reports whether any plugin receives hits now.
func (a *Analytics) Wanted() bool {
	if a == nil {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.wanted != nil && a.wanted()
}

// RecordTx keeps hits for delivery in tx, the transaction that writes the
// counts: both are kept, or neither.
func (a *Analytics) RecordTx(ctx context.Context, tx pgx.Tx, hits []AnalyticsHit) error {
	if a == nil || len(hits) == 0 {
		return nil
	}
	a.mu.RLock()
	record := a.record
	a.mu.RUnlock()
	if record == nil {
		return nil
	}
	return record(ctx, tx, hits)
}
