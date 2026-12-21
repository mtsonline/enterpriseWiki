package server

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesCalendars: the calendar a person chose at another service
// (calendar_providers of SDK plugins; plan-sdk-kalender-technik.md) and,
// for the administration, the entries waiting for the calendars of a
// plugin. Choosing a calendar lets a plugin write with one's account: that
// is account management, never through a key (meAccount).
func (s *Server) routesCalendars() {
	// action: core.me.calendar.get (the calendars one can choose and the chosen one)
	s.handle("GET /api/v1/me/calendar", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		list, err := s.app.MyCalendars(r.Context())
		if err != nil {
			return nil, err
		}
		share, err := s.app.MyBusyShared(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"calendars": list, "share_busy": share}, nil
	})
	// action: core.me.calendar.busy_shared (let others see when one is busy, without anything about the events)
	s.handle("PUT /api/v1/me/calendar/busy", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		var in struct {
			Share bool `json:"share"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.SetMyBusyShared(r.Context(), in.Share); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	// action: core.calendar.busy (when people are busy, for finding a common free time)
	s.handle("POST /api/v1/calendar/busy", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		var in struct {
			People []int64   `json:"people"`
			From   time.Time `json:"from"`
			To     time.Time `json:"to"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		list, err := s.app.Busy(r.Context(), in.People, in.From, in.To)
		if err != nil {
			return nil, err
		}
		return map[string]any{"people": list}, nil
	})
	// action: core.me.calendar.set (write the events one is registered for into this calendar)
	s.handle("PUT /api/v1/me/calendar", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		var in struct {
			Plugin   string `json:"plugin"`
			Provider string `json:"provider"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if in.Plugin == "" || in.Provider == "" {
			return nil, apperr.BadRequest("plugin and provider are required")
		}
		if err := s.app.SetMyCalendar(r.Context(), in.Plugin, in.Provider); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	// action: core.me.calendar.remove (write no events into a calendar any more)
	s.handle("DELETE /api/v1/me/calendar", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		if err := s.app.SetMyCalendar(r.Context(), "", ""); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	// action: core.plugins.sdk.calendar.list (the events waiting for or failed at the calendars of an SDK plugin, without content)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/calendar", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		list, err := s.app.CalendarQueue(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"entries": list}, nil
	})
	// action: core.plugins.sdk.calendar.retry (a failed event is written into the calendar again)
	s.handle("POST /api/v1/admin/plugins/sdk/{id}/calendar/{entry}/retry", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, entry, err := s.calendarEntry(r)
		if err != nil {
			return nil, err
		}
		if err := s.app.RetryCalendarEntry(r.Context(), id, entry); errors.Is(err, app.ErrNoFailedEntry) {
			return nil, apperr.NotFound("failed calendar entry")
		} else if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	// action: core.plugins.sdk.calendar.discard (critical: drops a failed event for a calendar; needs a recent sign-in)
	s.handle("DELETE /api/v1/admin/plugins/sdk/{id}/calendar/{entry}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, entry, err := s.calendarEntry(r)
		if err != nil {
			return nil, err
		}
		if err := s.app.DiscardCalendarEntry(r.Context(), id, entry); errors.Is(err, app.ErrNoFailedEntry) {
			return nil, apperr.NotFound("failed calendar entry")
		} else if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
}

// calendarEntry is the plugin and the entry of the route.
func (s *Server) calendarEntry(r *http.Request) (string, int64, error) {
	id, err := s.sdkPluginID(r)
	if err != nil {
		return "", 0, err
	}
	entry, err := strconv.ParseInt(r.PathValue("entry"), 10, 64)
	if err != nil || entry <= 0 {
		return "", 0, apperr.NotFound("failed calendar entry")
	}
	return id, entry, nil
}
