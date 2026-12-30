package content

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// ErrNoEvents is the answer of ImportEvent without the plugin of calendars
// (content.events) on.
var ErrNoEvents = errors.New("calendars are not available in this wiki")

// ImportedEvent is an event of the full import in an imported calendar
// (decision of the project owner of 22.12.2026, plan-import-kalender-technik).
type ImportedEvent struct {
	Run int64
	// CalendarID: the calendar element (0 in the test run)
	CalendarID int64
	// CategoryID: where the calendar is (the test run checks the rights there)
	CategoryID  int64
	Title       string
	Description string // Markdown, with the addresses of the wiki
	Location    string
	URL         string
	Start, End  time.Time // the end is exclusive
	AllDay      bool
	TimeZone    string
	// Recurrence: a rule in the notation of iCalendar; refused when the
	// calendar does not know it (never simplified)
	Recurrence string
	// Exclusions: occurrences that do not take place (local dates)
	Exclusions []string
	// UID: kept when it is free, else a new one (UIDChanged in the answer)
	UID string
	// Author: the account (nil: who imports, AuthorName at the end of the
	// description)
	Author     *int64
	AuthorName string
	// Invitees: accounts entered as interested in the first occurrence,
	// without notification or reminder
	Invitees []int64
	Test     bool
	InTx     func(ctx context.Context, tx pgx.Tx, id int64) error
}

// ImportedOccurrence changes one occurrence of an imported series (a line
// with recurrence_id): Original is the start it replaces.
type ImportedOccurrence struct {
	Run         int64
	EventID     int64
	Original    time.Time
	Title       string
	Description string
	Location    string
	Start, End  time.Time
	Test        bool
	InTx        func(ctx context.Context, tx pgx.Tx, id int64) error
}

// ImportedEventResult says what the import made of an event.
type ImportedEventResult struct {
	ID int64
	// UIDChanged: the UID of the source was taken, the event got a new one
	UIDChanged bool
	// UIDInTrash: it was taken by an event of a calendar in the trash
	// (restored, the event is there twice)
	UIDInTrash bool
}

// EventImporter writes events of the full import; the plugin of calendars
// sets it.
type EventImporter struct {
	Event      func(ctx context.Context, in ImportedEvent) (ImportedEventResult, error)
	Occurrence func(ctx context.Context, in ImportedOccurrence) error
	// Relink puts the addresses of the wiki in place in the description,
	// address and changed occurrences of an event the run wrote (the
	// second pass of the import, importlinks.go); true when it changed.
	Relink func(ctx context.Context, run, id int64, rewrite func(string) string) (bool, error)
}

type eventImporter struct {
	pluginID string
	fns      EventImporter
}

// SetEventImporter sets the writer of imported events (the plugin
// content.events, when it starts).
func (s *Service) SetEventImporter(pluginID string, f EventImporter) {
	s.eventImporter.Store(&eventImporter{pluginID: pluginID, fns: f})
}

// ImportEvent writes an event of the full import through the plugin of
// calendars, with the checks of a new event and without notifications.
func (s *Service) ImportEvent(ctx context.Context, in ImportedEvent) (ImportedEventResult, error) {
	ei := s.eventImporter.Load()
	if ei == nil || ei.fns.Event == nil || !s.pluginOn(ei.pluginID) {
		return ImportedEventResult{}, ErrNoEvents
	}
	if in.Run == 0 {
		return ImportedEventResult{}, apperr.BadRequest("an imported event needs its run")
	}
	return ei.fns.Event(WithImporting(ctx, in.Run), in)
}

// ImportOccurrence changes one occurrence of an imported series through
// the plugin of calendars.
func (s *Service) ImportOccurrence(ctx context.Context, in ImportedOccurrence) error {
	ei := s.eventImporter.Load()
	if ei == nil || ei.fns.Occurrence == nil || !s.pluginOn(ei.pluginID) {
		return ErrNoEvents
	}
	if in.Run == 0 {
		return apperr.BadRequest("an imported event needs its run")
	}
	return ei.fns.Occurrence(WithImporting(ctx, in.Run), in)
}

// ImportRelinkEvent puts the addresses of the wiki in place in an event the
// run wrote, through the plugin of calendars.
func (s *Service) ImportRelinkEvent(ctx context.Context, run, id int64, rewrite func(string) string) (bool, error) {
	ei := s.eventImporter.Load()
	if ei == nil || ei.fns.Relink == nil || !s.pluginOn(ei.pluginID) {
		return false, ErrNoEvents
	}
	if run == 0 {
		return false, apperr.BadRequest("an imported event needs its run")
	}
	return ei.fns.Relink(WithImporting(ctx, run), run, id, rewrite)
}

// EventsAvailable says whether the plugin of calendars is on and writes
// imported events.
func (s *Service) EventsAvailable() bool {
	ei := s.eventImporter.Load()
	return ei != nil && ei.fns.Event != nil && s.pluginOn(ei.pluginID)
}
