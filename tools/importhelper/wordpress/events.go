package wordpress

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the program runs on hosts without a database of time zones too

	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// Events of the events plugins whose dates are in the export.
//
// An event of such a plugin is an item of its own type with a text for
// readers; its dates are settings of the item. It arrives twice, so that
// nothing is lost: as a page (text, pictures, comments, old address) and
// as an event of a calendar that points to that page. Events that are not
// public stay pages (drafts) only: a calendar has no drafts.
//
// Confirmed against the code and the documentation of the plugins, not yet
// against an export of a real site.

// eventType says how one plugin stores an event.
type eventType struct {
	typ      string
	taxonomy string // its categories of events become calendars
	read     func(b *builder, it *item) (ev eventData, ok bool)
}

type eventData struct {
	start, end time.Time // end is exclusive
	allDay     bool
	zone       string
	location   string
	url        string
	notes      []string // lines added to the description
	rule       string
	exclusions []time.Time
	lostRule   bool
}

var eventTypes = map[string]*eventType{
	"tribe_events": {typ: "tribe_events", taxonomy: "tribe_events_cat", read: tribeEvent},
	"event":        {typ: "event", taxonomy: "event-categories", read: managerEvent},
	// these two store local times only; they need the time zone of the site
	"mec-events":    {typ: "mec-events", taxonomy: "mec_category", read: modernEvent},
	"event_listing": {typ: "event_listing", taxonomy: "event_listing_category", read: listingEvent},
}

const calendarQuestion = "calendars"

func eventCalendarRef(typ, slug string) string {
	if slug == "" {
		return "cal-" + typ
	}
	return "cal-" + typ + "-" + shortHash(slug)
}

// utcTime reads "2026-05-01 14:00:00" as UTC.
func utcTime(v string) (time.Time, bool) {
	t, err := time.Parse("2006-01-02 15:04:05", strings.TrimSpace(v))
	return t, err == nil
}

// zoneOf returns the time zone a plugin names, when it is one of the
// database of time zones ("Europe/Vienna"); offsets like "UTC+1" are not.
func zoneOf(name string) *time.Location {
	name = strings.TrimSpace(name)
	if !strings.Contains(name, "/") || len(name) > 64 {
		return nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil
	}
	return loc
}

// place joins the parts of an address that are set.
func place(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return clip(strings.Join(out, ", "), 500)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 { // not inside a character
		n--
	}
	return s[:n]
}

// tribeEvent reads an event of The Events Calendar.
func tribeEvent(b *builder, it *item) (eventData, bool) {
	var ev eventData
	start, ok1 := utcTime(it.meta["_EventStartDateUTC"])
	end, ok2 := utcTime(it.meta["_EventEndDateUTC"])
	if !ok1 {
		return ev, false
	}
	if !ok2 || end.Before(start) {
		end = start
	}
	ev.zone = strings.TrimSpace(it.meta["_EventTimezone"])
	loc := zoneOf(ev.zone)
	if v := it.meta["_EventAllDay"]; v == "yes" || v == "1" {
		// whole days: the days of the local dates, the end is the day after
		ls, ok3 := utcTime(it.meta["_EventStartDate"])
		le, ok4 := utcTime(it.meta["_EventEndDate"])
		if !ok3 {
			ls = start
		}
		if !ok4 || le.Before(ls) {
			le = ls
		}
		ev.allDay = true
		start = time.Date(ls.Year(), ls.Month(), ls.Day(), 0, 0, 0, 0, time.UTC)
		end = time.Date(le.Year(), le.Month(), le.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	}
	ev.start, ev.end = start, end
	if v := strings.TrimSpace(it.meta["_EventURL"]); safeURL(v) {
		ev.url = v
	}
	if v := b.s.byID[strings.TrimSpace(it.meta["_EventVenueID"])]; v != nil && v.typ == "tribe_venue" {
		region := v.first("_VenueStateProvince", "_VenueProvince", "_VenueState")
		ev.location = place(v.title, v.meta["_VenueAddress"], strings.TrimSpace(v.meta["_VenueZip"]+" "+v.meta["_VenueCity"]), region, v.meta["_VenueCountry"])
	}
	for _, id := range strings.Split(it.meta["_EventOrganizerID"], ",") {
		if o := b.s.byID[strings.TrimSpace(id)]; o != nil && o.typ == "tribe_organizer" {
			line := "Organizer: " + place(o.title, o.meta["_OrganizerPhone"], o.meta["_OrganizerEmail"])
			if w := strings.TrimSpace(o.meta["_OrganizerWebsite"]); safeURL(w) {
				line += ", " + w
			}
			ev.notes = append(ev.notes, line)
		}
	}
	if cost := strings.TrimSpace(it.meta["_EventCost"]); cost != "" && len(cost) <= 60 {
		ev.notes = append(ev.notes, "Cost: "+strings.TrimSpace(clip(it.meta["_EventCurrencySymbol"], 8)+" "+cost))
	}
	if raw := it.meta["_EventRecurrence"]; raw != "" && !b.oneOfMany[it.id] {
		localStart := start
		if ls, ok := utcTime(it.meta["_EventStartDate"]); ok && !ev.allDay {
			localStart = ls
		}
		rule, excl, known, has := tribeRule(raw, localStart, loc, ev.allDay)
		switch {
		case has && known:
			ev.rule, ev.exclusions = rule, excl
		case has:
			ev.lostRule = true
		}
	}
	return ev, true
}

var weekdays = []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}

var ordinals = map[string]string{"first": "1", "second": "2", "third": "3", "fourth": "4", "fifth": "5", "last": "-1"}

// tribeRule turns the stored rule of a series of The Events Calendar Pro
// into a rule of iCalendar. has says the event is a series; known is false
// when any part of the rule is not understood: then no rule is returned,
// because a simplified series would show events that do not take place.
// localStart is the local start of the first event; loc its time zone (nil
// when unknown).
func tribeRule(raw string, localStart time.Time, loc *time.Location, allDay bool) (rule string, exclusions []time.Time, known, has bool) {
	v, ok := phpValue(raw)
	if !ok {
		return "", nil, false, strings.Contains(raw, `"rules"`)
	}
	rules := phpList(phpAt(v, "rules"))
	if rules == nil {
		if m, _ := phpAt(v, "rules").(map[string]any); len(m) > 0 {
			return "", nil, false, true
		}
		return "", nil, true, false
	}
	if len(rules) == 0 {
		return "", nil, true, false
	}
	if len(rules) != 1 {
		return "", nil, false, true
	}
	r := rules[0]
	typ := strings.ToLower(phpText(phpAt(r, "type")))
	if typ == "" || typ == "none" {
		return "", nil, true, false
	}
	var parts []string
	switch typ {
	case "every day":
		parts = []string{"FREQ=DAILY"}
	case "every week":
		parts = []string{"FREQ=WEEKLY"}
	case "every month":
		parts = []string{"FREQ=MONTHLY"}
	case "every year":
		parts = []string{"FREQ=YEARLY"}
	case "custom":
		c := phpAt(r, "custom")
		interval := 1
		if raw := phpText(phpAt(c, "interval")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 999 {
				return "", nil, false, true
			}
			interval = n
		}
		switch strings.ToLower(phpText(phpAt(c, "type"))) {
		case "daily":
			parts = []string{"FREQ=DAILY"}
		case "weekly":
			parts = []string{"FREQ=WEEKLY"}
			var days []string
			list := phpList(phpAt(c, "week", "day"))
			for _, d := range list {
				n, err := strconv.Atoi(phpText(d))
				if err != nil || n < 1 || n > 7 {
					return "", nil, false, true
				}
				days = append(days, weekdays[n-1])
			}
			if phpAt(c, "week", "day") != nil && list == nil {
				return "", nil, false, true
			}
			if len(days) > 0 {
				parts = append(parts, "BYDAY="+strings.Join(days, ","))
			}
		case "monthly":
			parts = []string{"FREQ=MONTHLY"}
			number := strings.ToLower(phpText(phpAt(c, "month", "number")))
			day := phpText(phpAt(c, "month", "day"))
			same := strings.ToLower(phpText(phpAt(c, "month", "same-day")))
			switch {
			case number == "" || same == "yes":
			case ordinals[number] != "":
				n, err := strconv.Atoi(day)
				if err != nil || n < 1 || n > 7 {
					return "", nil, false, true
				}
				parts = append(parts, "BYDAY="+ordinals[number]+weekdays[n-1])
			default:
				n, err := strconv.Atoi(number)
				if err != nil || n < 1 || n > 31 {
					return "", nil, false, true
				}
				parts = append(parts, "BYMONTHDAY="+strconv.Itoa(n))
			}
		case "yearly":
			parts = []string{"FREQ=YEARLY"}
			// months or days other than those of the first event are not understood
			if months := phpList(phpAt(c, "year", "month")); len(months) > 1 ||
				(len(months) == 1 && phpText(months[0]) != strconv.Itoa(int(localStart.Month()))) {
				return "", nil, false, true
			}
			if n := strings.ToLower(phpText(phpAt(c, "year", "number"))); n != "" && strings.ToLower(phpText(phpAt(c, "year", "same-day"))) != "yes" {
				return "", nil, false, true
			}
		default:
			return "", nil, false, true // a single date, or a kind this program does not know
		}
		if interval > 1 {
			parts = append(parts, "INTERVAL="+strconv.Itoa(interval))
		}
	default:
		return "", nil, false, true
	}
	switch strings.ToLower(phpText(phpAt(r, "end-type"))) {
	case "never", "":
	case "after":
		n, err := strconv.Atoi(phpText(phpAt(r, "end-count")))
		if err != nil || n < 1 || n > 5000 {
			return "", nil, false, true
		}
		parts = append(parts, "COUNT="+strconv.Itoa(n))
	case "on":
		d, err := time.Parse("2006-01-02", clip(phpText(phpAt(r, "end")), 10))
		if err != nil {
			return "", nil, false, true
		}
		parts = append(parts, "UNTIL="+d.Format("20060102")+"T235959Z")
	default:
		return "", nil, false, true
	}
	// days left out: only single dates are understood
	if x := phpAt(v, "exclusions"); x != nil {
		list := phpList(x)
		if list == nil {
			if m, _ := x.(map[string]any); len(m) > 0 {
				return "", nil, false, true
			}
		}
		for _, e := range list {
			if strings.ToLower(phpText(phpAt(e, "custom", "type"))) != "date" {
				return "", nil, false, true
			}
			d, err := time.Parse("2006-01-02", clip(phpText(phpAt(e, "custom", "date", "date")), 10))
			if err != nil {
				return "", nil, false, true
			}
			if allDay {
				exclusions = append(exclusions, d)
				continue
			}
			if loc == nil {
				return "", nil, false, true // without the time zone the moment of that day is not known
			}
			exclusions = append(exclusions, time.Date(d.Year(), d.Month(), d.Day(), localStart.Hour(), localStart.Minute(), localStart.Second(), 0, loc).UTC())
		}
	}
	return strings.Join(parts, ";"), exclusions, true, true
}

// managerEvent reads an event of Events Manager (from version 5.9, which
// stores the moments in UTC as well).
func managerEvent(b *builder, it *item) (eventData, bool) {
	var ev eventData
	start, ok1 := utcTime(it.meta["_event_start"])
	end, ok2 := utcTime(it.meta["_event_end"])
	if !ok1 {
		return ev, false
	}
	if !ok2 || end.Before(start) {
		end = start
	}
	ev.zone = strings.TrimSpace(it.meta["_event_timezone"])
	if it.meta["_event_all_day"] == "1" {
		ds, err1 := time.Parse("2006-01-02", strings.TrimSpace(it.meta["_event_start_date"]))
		de, err2 := time.Parse("2006-01-02", strings.TrimSpace(it.meta["_event_end_date"]))
		if err1 != nil {
			return ev, false
		}
		if err2 != nil || de.Before(ds) {
			de = ds
		}
		ev.allDay, start, end = true, ds, de.AddDate(0, 0, 1)
	}
	ev.start, ev.end = start, end
	if id := strings.TrimSpace(it.meta["_location_id"]); id != "" && id != "0" {
		if l := b.locations[id]; l != nil {
			ev.location = place(l.title, l.meta["_location_address"], strings.TrimSpace(l.meta["_location_postcode"]+" "+l.meta["_location_town"]), l.meta["_location_region"], l.meta["_location_country"])
		}
	}
	return ev, true
}

// siteZone returns the time zone local times of the site are in: the one
// the event names, else the one of the site from the tables of the
// database. Without one a local time cannot become a moment.
func (b *builder) siteZone(own string) (*time.Location, string) {
	if loc := zoneOf(own); loc != nil {
		return loc, strings.TrimSpace(own)
	}
	if b.e.db != nil {
		if loc := zoneOf(b.e.db.zone); loc != nil {
			return loc, b.e.db.zone
		}
	}
	return nil, ""
}

// clock reads an hour of a twelve-hour clock with "AM" or "PM".
func clock(hour, minutes, half string) (h, m int, ok bool) {
	h, err1 := strconv.Atoi(strings.TrimSpace(hour))
	m, err2 := strconv.Atoi(strings.TrimSpace(minutes))
	if minutes == "" {
		m, err2 = 0, nil
	}
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	switch strings.ToUpper(strings.TrimSpace(half)) {
	case "PM":
		if h < 12 {
			h += 12
		}
	case "AM":
		if h == 12 {
			h = 0
		}
	}
	return h, m, true
}

// modernEvent reads an event of Modern Events Calendar: a date and a time
// on a twelve-hour clock, in the local time of the site.
func modernEvent(b *builder, it *item) (eventData, bool) {
	var ev eventData
	ds, err1 := time.Parse("2006-01-02", strings.TrimSpace(it.meta["mec_start_date"]))
	de, err2 := time.Parse("2006-01-02", strings.TrimSpace(it.meta["mec_end_date"]))
	if err1 != nil {
		return ev, false
	}
	if err2 != nil || de.Before(ds) {
		de = ds
	}
	for _, t := range it.terms {
		if t.domain == "mec_location" && ev.location == "" {
			ev.location = clip(t.name, 500)
		}
	}
	if v := strings.TrimSpace(it.meta["mec_read_more"]); safeURL(v) {
		ev.url = v
	}
	if it.meta["mec_allday"] == "1" {
		ev.allDay, ev.start, ev.end = true, ds, de.AddDate(0, 0, 1)
		return ev, true
	}
	loc, zone := b.siteZone("")
	sh, sm, ok1 := clock(it.meta["mec_start_time_hour"], it.meta["mec_start_time_minutes"], it.meta["mec_start_time_ampm"])
	eh, em, ok2 := clock(it.meta["mec_end_time_hour"], it.meta["mec_end_time_minutes"], it.meta["mec_end_time_ampm"])
	if loc == nil || !ok1 {
		return ev, false
	}
	if !ok2 {
		eh, em = sh, sm
	}
	ev.zone = zone
	ev.start = time.Date(ds.Year(), ds.Month(), ds.Day(), sh, sm, 0, 0, loc).UTC()
	ev.end = time.Date(de.Year(), de.Month(), de.Day(), eh, em, 0, 0, loc).UTC()
	if ev.end.Before(ev.start) {
		ev.end = ev.start
	}
	return ev, true
}

// localMoment reads "2026-05-01 14:00:00" or a date with a separate time
// ("14:00", "14:00:00") in a time zone.
func localMoment(date, clockTime string, loc *time.Location) (time.Time, bool) {
	date, clockTime = strings.TrimSpace(date), strings.TrimSpace(clockTime)
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, date, loc); err == nil {
			return t.UTC(), true
		}
	}
	d, err := time.ParseInLocation("2006-01-02", date, loc)
	if err != nil {
		return time.Time{}, false
	}
	for _, layout := range []string{"15:04:05", "15:04"} {
		if c, err := time.Parse(layout, clockTime); err == nil {
			return time.Date(d.Year(), d.Month(), d.Day(), c.Hour(), c.Minute(), c.Second(), 0, loc).UTC(), true
		}
	}
	return time.Time{}, false
}

// listingEvent reads an event of WP Event Manager: local start and end,
// with the time zone of the event or of the site.
func listingEvent(b *builder, it *item) (eventData, bool) {
	var ev eventData
	loc, zone := b.siteZone(it.meta["_event_timezone"])
	if loc == nil {
		return ev, false
	}
	start, ok := localMoment(it.meta["_event_start_date"], it.meta["_event_start_time"], loc)
	if !ok {
		return ev, false
	}
	end, ok := localMoment(it.meta["_event_end_date"], it.meta["_event_end_time"], loc)
	if !ok || end.Before(start) {
		end = start
	}
	ev.start, ev.end, ev.zone = start, end, zone
	ev.location = place(it.meta["_event_venue_name"], it.meta["_event_location"])
	return ev, true
}

// planEvents finds what the events need before the lines are written.
func (b *builder) planEvents() {
	b.oneOfMany, b.locations = map[string]bool{}, map[string]*item{}
	for _, it := range b.s.items {
		switch {
		case it.typ == "location" && it.meta["_location_id"] != "":
			b.locations[strings.TrimSpace(it.meta["_location_id"])] = it
		case it.typ == "tribe_events" && it.parent != "" && it.parent != "0":
			// older versions store every event of a series as an item of its
			// own under the first one: then each has its dates, and the rule
			// would show them twice
			if p := b.s.byID[it.parent]; p != nil && p.typ == "tribe_events" {
				b.oneOfMany[it.id], b.oneOfMany[p.id] = true, true
			}
		}
	}
}

// events writes the calendars and events of the events plugins.
func (b *builder) events(add func(importfile.Line) error) error {
	b.planEvents()
	// the file wants every calendar before the first event
	var pending []importfile.Line
	for _, typ := range sortedKeys(eventTypes) {
		et := eventTypes[typ]
		type found struct {
			it  *item
			ev  eventData
			cal string
		}
		var list []found
		cals, zones := map[string]string{}, map[string]int{}
		for _, it := range b.s.ofType(typ) {
			if !b.isElement[it.id] || it.state() == "trash" {
				continue
			}
			ev, ok := et.read(b, it)
			if !ok {
				if it.state() == "current" {
					b.conv.lose("event without a readable start, or with a local time and no time zone of the site (stays a page, not put into the calendar)")
				}
				continue
			}
			if it.state() != "current" {
				b.conv.lose("event that is not public (stays a draft page, not put into the calendar)")
				continue
			}
			// the first category of events, by name, is the calendar
			slug, name, more := "", "", 0
			for _, t := range it.terms {
				if t.domain != et.taxonomy {
					continue
				}
				more++
				if slug == "" || t.name < name {
					slug, name = t.slug, t.name
				}
			}
			if more > 1 {
				b.conv.lose("further category of an event (an event is in one calendar; the others stay tags of its page)")
			}
			if slug != "" {
				cals[slug] = name
			}
			if zoneOf(ev.zone) != nil {
				zones[ev.zone]++
			}
			list = append(list, found{it, ev, eventCalendarRef(typ, slug)})
		}
		if len(list) == 0 {
			continue
		}
		zone := ""
		for z, n := range zones {
			if n > zones[zone] || (n == zones[zone] && z < zone) {
				zone = z
			}
		}
		if zone == "" && b.e.db != nil {
			zone = b.e.db.zone // the time zone of the site, from the tables of the database
		}
		b.conv.needs["kind:calendar"] = true
		b.questions[calendarQuestion] = true
		src := func(kind, id string) *importfile.Source { return &importfile.Source{Kind: kind, ID: id} }
		if err := add(importfile.Line{Kind: "calendar", Ref: eventCalendarRef(typ, ""), Name: "Events", Type: "calendar", Category: typeRef(typ),
			TimeZone: zone, Source: src("item type", typ)}); err != nil {
			return err
		}
		general := false
		for _, f := range list {
			general = general || f.cal == eventCalendarRef(typ, "")
		}
		if general {
			// events without a category of events
			if err := add(importfile.Line{Kind: "calendar", Ref: eventCalendarRef(typ, "") + "-all", Name: "Events", Type: "events",
				Parent: eventCalendarRef(typ, ""), Category: typeRef(typ), TimeZone: zone, Source: src("item type", typ)}); err != nil {
				return err
			}
		}
		for _, slug := range sortedKeys(cals) {
			if err := add(importfile.Line{Kind: "calendar", Ref: eventCalendarRef(typ, slug), Name: clip(cals[slug], 200), Type: "events",
				Parent: eventCalendarRef(typ, ""), Category: typeRef(typ), TimeZone: zone, Source: src(et.taxonomy, slug)}); err != nil {
				return err
			}
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].ev.start.Before(list[j].ev.start) })
		for _, f := range list {
			cal := f.cal
			if cal == eventCalendarRef(typ, "") {
				cal += "-all"
			}
			// the page of the event holds its text; the event points to it
			notes := append([]string{fmt.Sprintf("[%s](%sref/e-%s)", strings.NewReplacer("[", "(", "]", ")", "\n", " ").Replace(f.it.title), importfile.RefPrefix, f.it.id)}, f.ev.notes...)
			l := importfile.Line{Kind: "event", Ref: "ev-" + f.it.id, Calendar: cal, Title: f.it.title, Description: strings.Join(notes, "\n\n"),
				Location: f.ev.location, URL: f.ev.url, Start: f.ev.start.UTC().Format(time.RFC3339), End: f.ev.end.UTC().Format(time.RFC3339),
				AllDay: f.ev.allDay, Recurrence: f.ev.rule, Author: b.userRef(f.it.creator), Source: src(typ, f.it.id)}
			for _, x := range f.ev.exclusions {
				l.Exclusions = append(l.Exclusions, x.UTC().Format(time.RFC3339))
			}
			if f.ev.lostRule {
				b.conv.lose("series of an event whose rule is not understood (only the first event is put into the calendar; never simplified)")
			}
			if l.Title == "" {
				l.Title = typ
			}
			pending = append(pending, l)
		}
	}
	for _, l := range pending {
		if err := add(l); err != nil {
			return err
		}
	}
	return nil
}
