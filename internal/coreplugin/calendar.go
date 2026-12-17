package coreplugin

import (
	"context"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/db"
)

// CalendarEvent is an event of a person for the calendar the person chose
// at another service (calendar_providers of SDK plugins;
// plan-sdk-kalender-technik.md). UID is stable: the same UID updates the
// same event, and Cancel removes it.
type CalendarEvent struct {
	UID         string
	Title       string
	Description string
	Location    string
	Start, End  time.Time
	AllDay      bool
	// ICal is the event as iCalendar (RFC 5545), for services that take it
	// as is; may be empty.
	ICal   string
	Cancel bool
}

// Calendars passes events of a person to the calendar the person chose.
// The app sets the sink (SetSink); without one, Queue does nothing.
type Calendars struct {
	mu    sync.RWMutex
	queue func(ctx context.Context, q db.Querier, userID int64, ev CalendarEvent) (bool, error)
}

// SetSink sets where events go (the app).
func (c *Calendars) SetSink(queue func(ctx context.Context, q db.Querier, userID int64, ev CalendarEvent) (bool, error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queue = queue
}

// Queue queues the event for the calendar of the person, with q (pass the
// transaction of the change, so the entry exists exactly when the change
// does). It reports whether the person has a calendar: then the wiki
// writes the event itself, and an invitation in an e-mail would only make
// a second entry (decision of the project owner, 17.12.2026).
func (c *Calendars) Queue(ctx context.Context, q db.Querier, userID int64, ev CalendarEvent) (bool, error) {
	if c == nil {
		return false, nil
	}
	c.mu.RLock()
	queue := c.queue
	c.mu.RUnlock()
	if queue == nil {
		return false, nil
	}
	return queue(ctx, q, userID, ev)
}
