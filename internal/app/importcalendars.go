package app

// Calendars and events of the full import (decision of the project owner
// of 22.12.2026, plan-import-kalender-technik): every calendar of the
// source that holds events becomes a calendar element; a collection of
// calendars becomes a calendar element with them as further sources (with
// their name, colour and shown on opening); a restricted calendar is an
// element with rights of its own. Subscriptions of addresses outside come
// only with the answer calendar_subscriptions. The events are written by
// the plugin content.events, without notifications.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// calendarType is the element type of calendars.
const calendarType = "content.events"

var calendarColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// pendingCalendar is a calendar line kept until all calendars are read
// (a collection is written after the calendars it holds).
type pendingCalendar struct {
	line *importfile.Line
	n    int
}

// pendingOccurrence is an event that changes one occurrence of a series,
// written after all events.
type pendingOccurrence struct {
	line *importfile.Line
	n    int
}

// calendarsOff says why calendars are not written: the answer, or the
// plugin of calendars is off ("" when they are written).
func (w *importWriter) calendarsOff() string {
	switch {
	case w.answers.SkipCalendars:
		return "answer_calendars"
	case !w.a.Content.EventsAvailable():
		return "later"
	}
	return ""
}

// flushCalendars writes the calendars read: first those that hold events,
// then the collections with them as sources.
func (w *importWriter) flushCalendars() error {
	if len(w.calendars) == 0 {
		return nil
	}
	list := w.calendars
	w.calendars = nil
	if off := w.calendarsOff(); off != "" {
		for _, c := range list {
			w.calendarLeft(c, off)
		}
		return nil
	}
	children := map[string][]string{} // collection ref -> sources
	settings := map[string][]map[string]any{}
	var collections []pendingCalendar
	for _, c := range list {
		l := c.line
		switch l.Type {
		case "calendar":
			collections = append(collections, c)
		case "events":
			if err := w.writeCalendar(c, "", nil); err != nil {
				return err
			}
			if id, ok := w.written[l.Ref]; ok && l.Parent != "" {
				src := calendarSource(id)
				if w.test {
					src = "calendar:" + l.Ref // the test run has no numbers yet
				}
				children[l.Parent] = append(children[l.Parent], src)
				if calendarColor.MatchString(l.Color) {
					settings[l.Parent] = append(settings[l.Parent], map[string]any{"source": src, "color": strings.ToLower(l.Color)})
				}
			}
		case "subscription":
			src, code := w.subscriptionSource(l)
			if code != "" {
				w.item(&w.res.Skipped, ImportItem{Line: c.n, Ref: l.Ref, Kind: l.Kind, Title: l.Name, Code: code})
				continue
			}
			if l.Parent == "" {
				// a subscription on its own: a calendar that shows it
				if err := w.writeCalendar(c, src, nil); err != nil {
					return err
				}
				continue
			}
			children[l.Parent] = append(children[l.Parent], src)
			w.res.Counts["calendar_subscription"]++
		default:
			// shows data of another system, or unknown
			w.res.Later["calendar."+l.Type]++
		}
	}
	for _, c := range collections {
		if w.test {
			// the sources are checked with their numbers in the writing
			if err := w.writeCalendar(c, "", nil); err != nil {
				return err
			}
			continue
		}
		if err := w.writeCalendar(c, strings.Join(children[c.line.Ref], "; "), settings[c.line.Ref]); err != nil {
			return err
		}
	}
	return nil
}

// calendarLeft names a calendar that is not written (answer or later).
func (w *importWriter) calendarLeft(c pendingCalendar, why string) {
	if why == "later" {
		w.res.Later["calendar"]++
		return
	}
	w.item(&w.res.Skipped, ImportItem{Line: c.n, Ref: c.line.Ref, Kind: c.line.Kind, Title: c.line.Name, Code: why})
}

// calendarSource names a calendar element among the sources of another.
func calendarSource(id int64) string { return "calendar:" + strconv.FormatInt(id, 10) }

// subscriptionSource is the source a subscription becomes: another
// calendar of the file it follows, or (with the answer) its address
// outside; else the code why it is left out.
func (w *importWriter) subscriptionSource(l *importfile.Line) (string, string) {
	if to := l.Settings["subscribes_to"]; to != "" {
		id, ok := w.written[to]
		if !ok {
			return "", "no_target"
		}
		if w.test {
			return "calendar:" + to, ""
		}
		return calendarSource(id), ""
	}
	addr := strings.TrimSpace(l.Settings["sourceLocation"])
	if addr == "" {
		return "", "invalid"
	}
	if !w.answers.CalendarSubscriptions {
		return "", "answer_subscriptions"
	}
	// the address is checked as every subscribed calendar (content.events)
	return "ical:" + addr, ""
}

// writeCalendar writes a calendar element: in its category, else in that
// of the collection it belongs to, else in the category the import goes
// into. more and settings are its further sources.
func (w *importWriter) writeCalendar(c pendingCalendar, more string, settings []map[string]any) error {
	l := c.line
	if w.kinds == nil {
		w.kinds = map[string]string{}
	}
	if _, done := w.written[l.Ref]; done {
		w.res.Counts["calendar"]++
		w.kinds[l.Ref] = "element"
		return nil
	}
	cat, ok := w.calendarCategory(l)
	if !ok {
		w.item(&w.res.Skipped, ImportItem{Line: c.n, Ref: l.Ref, Kind: l.Kind, Title: l.Name, Code: "no_category"})
		return nil
	}
	if w.test && strings.Contains(more, "calendar:") {
		more = "" // refs, not numbers: the sources are checked in the writing
	}
	body := map[string]any{"view": "month"}
	if d := strings.TrimSpace(l.Description); d != "" {
		body["intro"] = map[string]string{"format": "html", "source": "<p>" + strings.ReplaceAll(html.EscapeString(d), "\n", "<br>") + "</p>"}
	}
	if more != "" {
		body["more_sources"] = more
	}
	if len(settings) > 0 {
		body["source_settings"] = settings
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	// the settings as the calendar stores them (its defaults filled in):
	// the import keeps a body only when storing does not change it
	typ := w.a.Content.Type(calendarType)
	if typ == nil {
		w.res.Later["calendar"]++
		return nil
	}
	if raw, err = typ.Normalize(raw); err != nil {
		w.refuse(c.n, l.Ref, l.Kind, l.Name, err)
		return nil
	}
	name := strings.TrimSpace(l.Name)
	if name == "" {
		name = l.Ref
	}
	at := importTime(l.CreatedAt)
	creator, authorName := w.author(l.CreatedBy)
	if w.calTZ == nil {
		w.calTZ = map[string]string{}
	}
	w.calTZ[l.Ref] = l.TimeZone
	in := content.ImportedElement{Run: w.run, CategoryID: cat, Type: calendarType, CreatedBy: &creator, CreatedAt: at, Test: w.test,
		Revisions: []content.ImportedRevision{{Lang: w.a.Content.DefaultLanguage(), Title: name, Body: raw, Author: &creator, AuthorName: authorName, At: at}}}
	if !w.test {
		in.InTx = w.keepRef(l.Ref, "element")
	}
	id, err := w.a.Content.ImportElement(w.ctx, in)
	if err != nil {
		if isFatal(err) {
			return err
		}
		w.refuse(c.n, l.Ref, l.Kind, name, err)
		return nil
	}
	w.written[l.Ref] = id
	w.kinds[l.Ref] = "element"
	if w.elemCat == nil {
		w.elemCat = map[string]string{}
	}
	w.elemCat[l.Ref] = w.calendarCategoryRef(l)
	w.res.Counts["calendar"]++
	return nil
}

// calendarCategoryRef is the ref of the category a calendar lives in ("":
// the category the import goes into).
func (w *importWriter) calendarCategoryRef(l *importfile.Line) string {
	if l.Category != "" {
		return l.Category
	}
	if l.Parent != "" {
		return w.calParentCat[l.Parent]
	}
	return ""
}

// calendarCategory is the category of the wiki a calendar goes into.
func (w *importWriter) calendarCategory(l *importfile.Line) (int64, bool) {
	if ref := w.calendarCategoryRef(l); ref != "" {
		id, ok := w.written[ref]
		if ok {
			return id, true
		}
		return 0, false
	}
	if w.target != nil && *w.target > 0 {
		return *w.target, true
	}
	return 0, false // the top level holds categories, no calendars
}

// event writes an event of an imported calendar; one that changes an
// occurrence of a series waits for all events.
func (w *importWriter) event(n int, l *importfile.Line) error {
	if off := w.calendarsOff(); off != "" {
		if off == "later" {
			w.res.Later["event"]++
		} else {
			w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Title, Code: off})
		}
		return nil
	}
	if l.RecurrenceID != "" {
		w.occurrences = append(w.occurrences, pendingOccurrence{line: l, n: n})
		return nil
	}
	if strings.TrimSpace(l.UID) != "" {
		if w.eventByUID == nil {
			w.eventByUID = map[string]string{}
		}
		w.eventByUID[strings.TrimSpace(l.UID)] = l.Ref
	}
	if _, done := w.written[l.Ref]; done {
		w.res.Counts["event"]++
		return nil
	}
	cal, ok := w.written[l.Calendar]
	if !ok || w.kinds[l.Calendar] != "element" {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Title, Code: "no_target"})
		return nil
	}
	start, err := time.Parse(time.RFC3339, l.Start)
	if err != nil {
		w.refuse(n, l.Ref, l.Kind, l.Title, apperr.BadRequest("the start %q is no time", l.Start))
		return nil
	}
	end := start.Add(time.Hour)
	if l.End != "" {
		if end, err = time.Parse(time.RFC3339, l.End); err != nil {
			w.refuse(n, l.Ref, l.Kind, l.Title, apperr.BadRequest("the end %q is no time", l.End))
			return nil
		}
	}
	in := content.ImportedEvent{Run: w.run, CalendarID: cal, Title: l.Title, Description: l.Description, Location: l.Location, URL: l.URL,
		Start: start, End: end, AllDay: l.AllDay, TimeZone: w.calTZ[l.Calendar], Recurrence: l.Recurrence, Exclusions: l.Exclusions,
		UID: l.UID, Test: w.test}
	if l.Author != "" {
		if uid, ok := w.people[l.Author]; ok && uid > 0 {
			in.Author = &uid
		} else {
			in.AuthorName = w.names[l.Author]
		}
	}
	for _, p := range l.Invitees {
		if uid, ok := w.people[p]; ok && uid > 0 {
			in.Invitees = append(in.Invitees, uid)
		} else {
			w.res.Left["invitee.no_account"]++
		}
	}
	if !w.test {
		in.InTx = w.keepRef(l.Ref, "event")
	}
	res, err := w.a.Content.ImportEvent(w.ctx, in)
	if err != nil {
		if errors.Is(err, content.ErrNoEvents) {
			w.res.Later["event"]++
			return nil
		}
		if isFatal(err) {
			return err
		}
		w.refuse(n, l.Ref, l.Kind, l.Title, err)
		return nil
	}
	if !w.test {
		w.written[l.Ref] = res.ID
	}
	if res.UIDChanged {
		code := "uid_changed"
		if res.UIDInTrash {
			code = "uid_in_trash"
		}
		w.item(&w.res.Review, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Title, Code: code, Detail: l.UID, Target: cal})
	}
	w.res.Counts["event"]++
	return nil
}

// writeOccurrences changes the occurrences of imported series that the
// source changed one by one (after all events).
func (w *importWriter) writeOccurrences() error {
	for _, o := range w.occurrences {
		l := o.line
		key := "occurrence:" + l.Ref
		if _, done := w.written[key]; done {
			w.res.Counts["event_occurrence"]++
			continue
		}
		series, ok := w.written[w.eventByUID[strings.TrimSpace(l.UID)]]
		if !ok && !w.test {
			w.item(&w.res.Skipped, ImportItem{Line: o.n, Ref: l.Ref, Kind: l.Kind, Title: l.Title, Code: "no_target"})
			continue
		}
		original, err1 := time.Parse(time.RFC3339, l.RecurrenceID)
		start, err2 := time.Parse(time.RFC3339, l.Start)
		end, err3 := time.Parse(time.RFC3339, l.End)
		if err := errors.Join(err1, err2, err3); err != nil {
			w.refuse(o.n, l.Ref, l.Kind, l.Title, apperr.BadRequest("a changed occurrence needs its original time, start and end: %v", err))
			continue
		}
		in := content.ImportedOccurrence{Run: w.run, EventID: series, Original: original, Title: l.Title, Description: l.Description,
			Location: l.Location, Start: start, End: end, Test: w.test}
		if !w.test {
			in.InTx = func(ctx context.Context, tx pgx.Tx, id int64) error { return w.keepRef(key, "event")(ctx, tx, id) }
		}
		if err := w.a.Content.ImportOccurrence(w.ctx, in); err != nil {
			if isFatal(err) {
				return err
			}
			w.refuse(o.n, l.Ref, l.Kind, l.Title, err)
			continue
		}
		if !w.test {
			w.written[key] = series
		}
		w.res.Counts["event_occurrence"]++
	}
	w.occurrences = nil
	return nil
}

// calendarRights turns a restriction of a calendar of the source (lines
// permission with calendar and restrict) into rights of its element: only
// the subjects named see it. Rights the source gives on a calendar beyond
// seeing it have no counterpart yet and are named.
func (w *importWriter) calendarRights(n int, l *importfile.Line) *importfile.Line {
	if !l.Restrict {
		w.res.Later["permission.calendar"]++
		return nil
	}
	cp := *l
	cp.Element, cp.Calendar, cp.Rights = l.Calendar, "", []string{"view"}
	if len(l.SourceRights) > 1 || (len(l.SourceRights) == 1 && !strings.EqualFold(l.SourceRights[0], "view")) {
		w.item(&w.res.Review, ImportItem{Line: n, Ref: l.Calendar, Kind: l.Kind, Title: l.Subject, Code: "calendar_rights",
			Detail: fmt.Sprint(l.SourceRights)})
	}
	return &cp
}
