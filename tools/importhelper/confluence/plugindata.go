package confluence

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/importfile"
)

// What the import file takes from the tables of plugins: the calendars of
// the calendar plugin with their events, and the links people added to
// the navigation of a space. Every other plugin table is counted in the
// report and not carried over.

const (
	tableCalendars    = "AO_950DC3_TC_SUBCALS"
	tableCalProps     = "AO_950DC3_TC_SUBCALS_PROPS"
	tableCalSpaces    = "AO_950DC3_TC_SUBCALS_IN_SPACE"
	tableCalUsers     = "AO_950DC3_TC_SUBCALS_PRIV_USR"
	tableCalGroups    = "AO_950DC3_TC_SUBCALS_PRIV_GRP"
	tableEvents       = "AO_950DC3_TC_EVENTS"
	tableEventInvited = "AO_950DC3_TC_EVENTS_INVITEES"
	tableEventExcl    = "AO_950DC3_TC_EVENTS_EXCL"
	tableSidebarLinks = "AO_187CCC_SIDEBAR_LINK"
)

type bCalendar struct {
	id, name, description, parent, spaceKey, store, colour, zone, creator, created, subscription string
}

type bEvent struct {
	id, calendar, title, description, location, url, start, end, rule, recurrenceID, organiser, uid string
	allDay                                                                                          bool
}

type bCalRight struct{ calendar, kind, user, group string }

type bShortcut struct {
	spaceKey, title, url, page string
	position                   int
	hidden                     bool
}

// pluginData is what the builder collects from the plugin tables.
type pluginData struct {
	calendars []bCalendar
	props     map[string]map[string]string // calendar -> name -> value
	shownIn   map[string][]string          // calendar -> keys of spaces
	rights    []bCalRight
	events    []bEvent
	invited   map[string][]string // event -> people
	excluded  map[string][]string // event -> times
	shortcuts []bShortcut
	statuses  statusSets
}

// statusSets is what the tables of the app Handy Macros say about its
// statuses: the colours of every status, and which status a macro in a
// page shows. The tables are not part of an export of a space; they are
// read when the export holds them or the operator adds them (option
// -plugin-tables). The public documentation of the app names the tables
// and their keys, not the columns with name and colours: those are found
// by their names, and a table without such columns is counted as a loss.
type statusSets struct {
	byID    map[string]statusLook   // id of a status
	byName  map[string][]statusLook // name of a status (lower case), over all sets
	ofMacro map[string]string       // id of a macro in a page -> id or name of its status
	unread  map[string]bool         // tables whose columns were not understood
	columns map[string][]string     // their columns, for the message
}

type statusLook struct{ name, background, text string }

// The tables of the app (documented by its vendor for moving between servers).
const (
	tableHandyStatus = "AO_9437C1_STATUS_ENTITY"
	tableHandyMacro  = "AO_9437C1_STATUS_MACRO_ENTITY"
)

var cssColour = regexp.MustCompile(`^(#[0-9a-fA-F]{3}|#[0-9a-fA-F]{6}|rgb\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}\s*\))$`)

func (s *statusSets) init() {
	if s.byID == nil {
		s.byID, s.byName, s.ofMacro = map[string]statusLook{}, map[string][]statusLook{}, map[string]string{}
		s.unread, s.columns = map[string]bool{}, map[string][]string{}
	}
}

// handyStatus reads one row of the table of statuses.
func (s *statusSets) handyStatus(rec map[string]string) {
	s.init()
	var look statusLook
	for _, c := range []string{"NAME", "TITLE", "STATUS_NAME", "TEXT", "VALUE", "LABEL"} {
		if v := strings.TrimSpace(rec[c]); v != "" {
			look.name = v
			break
		}
	}
	for c, v := range rec {
		v = strings.TrimSpace(v)
		if !cssColour.MatchString(v) {
			continue
		}
		switch {
		case strings.Contains(c, "BACKGROUND") || strings.Contains(c, "BG"):
			look.background = v
		case strings.Contains(c, "TEXT") || strings.Contains(c, "FONT") || strings.Contains(c, "FOREGROUND"):
			look.text = v
		case strings.Contains(c, "COLOR") || strings.Contains(c, "COLOUR"):
			if look.background == "" {
				look.background = v
			}
		}
	}
	if look.name == "" || look.background == "" {
		s.unread[tableHandyStatus] = true
		if s.columns[tableHandyStatus] == nil {
			for c := range rec {
				s.columns[tableHandyStatus] = append(s.columns[tableHandyStatus], identifier(kToken, c))
			}
			sort.Strings(s.columns[tableHandyStatus])
		}
		return
	}
	if id := rec["ID"]; id != "" {
		s.byID[id] = look
	}
	key := strings.ToLower(look.name)
	s.byName[key] = append(s.byName[key], look)
}

// look returns the colours of the status a macro shows: by the id of the
// macro when the tables know it, else by the text when every status with
// this text has the same colours.
func (s *statusSets) look(macroID, text string) (statusLook, bool) {
	if st := s.ofMacro[macroID]; st != "" {
		if l, ok := s.byID[st]; ok && (text == "" || strings.EqualFold(l.name, text)) {
			return l, true
		}
	}
	same := s.byName[strings.ToLower(strings.TrimSpace(text))]
	if len(same) == 0 {
		return statusLook{}, false
	}
	for _, l := range same[1:] {
		if !strings.EqualFold(l.background, same[0].background) || !strings.EqualFold(l.text, same[0].text) {
			return statusLook{}, false // the same text in different colours: not decided here
		}
	}
	return same[0], true
}

// pluginRow collects one row of a plugin table.
func (b *builder) pluginRow(table string, rec map[string]string) error {
	p := &b.plugins
	switch table {
	case tableHandyStatus:
		p.statuses.handyStatus(rec)
	case tableHandyMacro:
		p.statuses.init()
		if id, st := rec["ID"], rec["STATUS"]; id != "" && st != "" {
			p.statuses.ofMacro[id] = st
		}
	case tableCalendars:
		c := bCalendar{id: rec["ID"], name: rec["NAME"], description: rec["DESCRIPTION"], parent: rec["PARENT_ID"], spaceKey: rec["SPACE_KEY"],
			store: rec["STORE_KEY"], colour: rec["COLOUR"], zone: rec["TIME_ZONE_ID"], created: rec["CREATED"], subscription: rec["SUBSCRIPTION_ID"]}
		if c.id == "" {
			return nil
		}
		if rec["CREATOR"] != "" {
			c.creator = b.userRef(rec["CREATOR"], "")
		}
		p.calendars = append(p.calendars, c)
	case tableCalProps:
		if id, key := rec["SUB_CALENDAR_ID"], rec["KEY"]; id != "" && keepShape[kToken].MatchString(key) {
			if p.props[id] == nil {
				p.props[id] = map[string]string{}
			}
			p.props[id][key] = rec["VALUE"]
		}
	case tableCalSpaces:
		if id := rec["SUB_CALENDAR_ID"]; id != "" && rec["SPACE_KEY"] != "" {
			p.shownIn[id] = append(p.shownIn[id], rec["SPACE_KEY"])
		}
	case tableCalUsers:
		r := bCalRight{calendar: rec["SUB_CALENDAR_ID"], kind: rec["TYPE"]}
		if rec["USER_KEY"] != "" {
			r.user = rec["USER_KEY"]
			b.userRef(r.user, "")
		}
		p.rights = append(p.rights, r)
	case tableCalGroups:
		r := bCalRight{calendar: rec["SUB_CALENDAR_ID"], kind: rec["TYPE"], group: rec["GROUP_NAME"]}
		if r.group != "" {
			b.groups[r.group] = true
		}
		p.rights = append(p.rights, r)
	case tableEvents:
		ev := bEvent{id: rec["ID"], calendar: rec["SUB_CALENDAR_ID"], title: rec["SUMMARY"], description: rec["DESCRIPTION"], location: rec["LOCATION"],
			url: rec["URL"], start: rec["UTC_START"], end: rec["UTC_END"], rule: rec["RECURRENCE_RULE"], recurrenceID: rec["RECURRENCE_ID_TIMESTAMP"],
			uid: rec["VEVENT_UID"], allDay: rec["ALL_DAY"] == "true"}
		if ev.start == "" {
			ev.start, ev.end = rec["START"], rec["END"]
		}
		if ev.id == "" {
			return nil
		}
		if rec["ORGANISER"] != "" {
			ev.organiser = b.userRef(rec["ORGANISER"], "")
		}
		p.events = append(p.events, ev)
	case tableEventInvited:
		if id, who := rec["EVENT_ID"], rec["INVITEE_ID"]; id != "" && who != "" {
			p.invited[id] = append(p.invited[id], b.userRef(who, ""))
		}
	case tableEventExcl:
		if id := rec["EVENT_ID"]; id != "" && rec["EXCLUSION"] != "" {
			p.excluded[id] = append(p.excluded[id], rec["EXCLUSION"])
		}
	case tableSidebarLinks:
		// the entries the system puts into the navigation itself (type
		// WEB_ITEM) are no content; a link of a person names a page or an
		// address
		s := bShortcut{spaceKey: rec["SPACE_KEY"], title: rec["CUSTOM_TITLE"], url: rec["HARDCODED_URL"], hidden: rec["HIDDEN"] == "true"}
		if id := rec["DEST_PAGE_ID"]; keepShape[kInt].MatchString(id) && !strings.HasPrefix(id, "-") && id != "0" {
			s.page = id
		}
		s.position, _ = atoi(rec["POSITION"])
		if s.spaceKey != "" && (s.page != "" || s.url != "") {
			p.shortcuts = append(p.shortcuts, s)
		}
	}
	return nil
}

// moment turns a time of a plugin table into the notation of the import
// file. The calendar tables write milliseconds since 1970.
func (b *builder) moment(v string) string {
	if ms, err := strconv.ParseInt(v, 10, 64); err == nil && len(v) >= 10 {
		if ms < -62135596800000 || ms > 253402300799000 { // outside the years 1 to 9999
			return ""
		}
		return time.UnixMilli(ms).UTC().Format(time.RFC3339)
	}
	return b.when(v)
}

// calendarType names the kind of a calendar by the store the source
// keeps it in.
func calendarType(store string) string {
	switch {
	case strings.HasSuffix(store, ".GenericSubCalendarDataStore"):
		return "calendar"
	case strings.HasSuffix(store, ".GenericLocalSubCalendarDataStore"):
		return "events"
	case strings.Contains(store, "Subscription"):
		return "subscription"
	case strings.HasPrefix(store, "JIRA_"), strings.HasPrefix(store, "AGILE_"):
		return "external"
	}
	return "other"
}

func calendarRef(id string) string { return "cal-" + shortHash(id) }

// writePlugins writes calendars, events and the links of the navigation.
// isElement names the pages that are elements of the import file.
func (b *builder) writePlugins(add func(importfile.Line) error, isElement map[string]bool) error {
	p := &b.plugins
	spaceOf := map[string]string{} // key -> category
	for id, s := range b.spaces {
		spaceOf[strings.ToLower(s.key)] = "c-s" + id
	}
	// calendars, a calendar before the calendars inside it
	byID := map[string]*bCalendar{}
	for i := range p.calendars {
		byID[p.calendars[i].id] = &p.calendars[i]
	}
	depth := func(c *bCalendar) int {
		n := 0
		for c.parent != "" && byID[c.parent] != nil && n < 20 {
			c, n = byID[c.parent], n+1
		}
		return n
	}
	sort.SliceStable(p.calendars, func(i, j int) bool { return depth(&p.calendars[i]) < depth(&p.calendars[j]) })
	written := map[string]bool{}
	for i := range p.calendars {
		c := &p.calendars[i]
		l := importfile.Line{Kind: "calendar", Ref: calendarRef(c.id), Name: c.name, Description: c.description, Type: calendarType(c.store),
			Category: spaceOf[strings.ToLower(c.spaceKey)], Color: identifier(kPluginKey, c.colour), TimeZone: c.zone, CreatedBy: c.creator, CreatedAt: b.moment(c.created),
			Source: &importfile.Source{Kind: identifier(kPluginKey, c.store), ID: c.id, Space: c.spaceKey}}
		if l.Name == "" {
			l.Name = l.Type
		}
		if written[c.parent] && depth(c) < 20 {
			l.Parent = calendarRef(c.parent)
		}
		for _, key := range p.shownIn[c.id] {
			if cat := spaceOf[strings.ToLower(key)]; cat != "" && cat != l.Category {
				l.ShownIn = appendOnce(l.ShownIn, cat)
			}
		}
		if props := p.props[c.id]; len(props) > 0 || c.subscription != "" {
			l.Settings = map[string]string{}
			for k, v := range props {
				l.Settings[k] = v
			}
			if byID[c.subscription] != nil {
				l.Settings["subscribes_to"] = calendarRef(c.subscription)
			}
		}
		if err := add(l); err != nil {
			return err
		}
		written[c.id] = true
		b.calendarKinds[l.Type] = true
		b.conv.needs["kind:calendar"] = true
	}
	// events
	for _, ev := range p.events {
		start := b.moment(ev.start)
		if !written[ev.calendar] || start == "" {
			b.skip("event", ev.id, "", "the event belongs to no calendar of the export, or has no readable start")
			continue
		}
		l := importfile.Line{Kind: "event", Ref: "ev-" + shortHash(ev.id), Calendar: calendarRef(ev.calendar), Title: ev.title, Description: ev.description,
			Location: ev.location, Start: start, End: b.moment(ev.end), AllDay: ev.allDay, Recurrence: ev.rule, RecurrenceID: b.moment(ev.recurrenceID),
			Author: ev.organiser, UID: ev.uid, Invitees: p.invited[ev.id], Source: &importfile.Source{Kind: "event", ID: ev.id}}
		// an address is only carried over as one when the wiki keeps it
		if safeURL(ev.url) {
			l.URL = ev.url
		} else if ev.url != "" {
			b.conv.lose("address of an event (not an address the wiki keeps)")
		}
		for _, x := range p.excluded[ev.id] {
			if t := b.moment(x); t != "" {
				l.Exclusions = append(l.Exclusions, t)
			}
		}
		if err := add(l); err != nil {
			return err
		}
	}
	// links of the navigation
	sort.SliceStable(p.shortcuts, func(i, j int) bool { return p.shortcuts[i].position < p.shortcuts[j].position })
	for _, s := range p.shortcuts {
		cat := spaceOf[strings.ToLower(s.spaceKey)]
		if cat == "" {
			continue // a space that is not in the export
		}
		l := importfile.Line{Kind: "shortcut", Category: cat, Title: s.title, Position: s.position, Hidden: s.hidden}
		switch page := b.stable(s.page); {
		case s.page != "" && isElement[page]:
			l.To = "e-" + page
		case s.page == "" && safeURL(s.url):
			l.URL = s.url
		default:
			b.skip("shortcut", "", "", "the link names a page that is not imported, or an address the wiki does not keep")
			continue
		}
		b.conv.needs["kind:shortcut"] = true
		if err := add(l); err != nil {
			return err
		}
	}
	return nil
}

// writeCalendarRights writes who may see or change a calendar.
//
// Security: such a line restricts the calendar to its subjects. A right
// whose subject or kind cannot be read grants nothing and is written
// down as skipped.
func (b *builder) writeCalendarRights(add func(importfile.Line) error, groupRef func(string) string) error {
	known := map[string]bool{}
	for _, c := range b.plugins.calendars {
		known[c.id] = true
	}
	for _, r := range b.plugins.rights {
		if !known[r.calendar] {
			continue
		}
		subject := b.userByKey[r.user]
		if r.group != "" {
			subject = groupRef(r.group)
		}
		kind := identifier(kToken, r.kind)
		if subject == "" || !keepShape[kToken].MatchString(r.kind) {
			b.skip("calendar right", r.calendar, "", "the right names nobody the export describes, or no kind")
			continue
		}
		if err := add(importfile.Line{Kind: "permission", Calendar: calendarRef(r.calendar), Subject: subject, SourceRights: []string{kind}, Restrict: true}); err != nil {
			return err
		}
	}
	return nil
}
