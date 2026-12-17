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
	// UserID is 0 unless the reader is named (see above).
	UserID int64
	Query  string
}

// Analytics passes the hits of the statistics on to the analytics of SDK
// plugins. The app sets the sink (SetSink); without one, Wanted is false
// and the statistics keeps no hits.
type Analytics struct {
	mu     sync.RWMutex
	wanted func() bool
	record func(ctx context.Context, tx pgx.Tx, hits []AnalyticsHit) error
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
