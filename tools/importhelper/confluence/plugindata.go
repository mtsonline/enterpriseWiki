package confluence

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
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
	// outside says that the row came from tables next to the export (a
	// folder of CSV files, a dump of the database), which hold the
	// calendars of the whole system
	outside bool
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
	// outside is set while tables next to the export are read
	outside bool
}

// statusSets is what the tables of the app Handy Macros say about its
// statuses: the colours of every status, and which status a macro in a
// page shows. The tables are not part of an export of a space; they are
// read when the export holds them or the operator adds them (option
// -plugin-tables). The public documentation of the app names the tables
// and their keys, not the columns with name and colours: those are found
// by their names, and a table without such columns is counted as a loss.
type statusSets struct {
	byID    map[string]statusLook    // id of a status
	byName  map[string][]statusLook  // name of a status (lower case), over all sets
	ofMacro map[string]string        // id of a macro in a page -> id or name of its status
	outline map[string]bool          // id of a macro in a page -> drawn as an outline
	setOf   map[string]string        // id of a macro in a page -> id of its set of statuses
	inSet   map[[2]string]statusLook // set and name (lower case) of a status
	unread  map[string]bool          // tables whose columns were not understood
	columns map[string][]string      // their columns, for the message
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
		s.outline, s.setOf, s.inSet = map[string]bool{}, map[string]string{}, map[[2]string]statusLook{}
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
	if set := rec["STATUS_SET_ID"]; set != "" {
		s.inSet[[2]string{set, key}] = look
	}
}

// What look found out about one status in a page.
const (
	statusFound     = ""  // colours known
	statusNoTables  = "-" // no tables given: nothing to say
	statusAmbiguous = "status-handy whose text has different colours in the tables of the app (colours not taken over)"
	statusUnknown   = "status-handy whose status is not in the tables of the app (colours not taken over)"
)

// look returns the colours of the status a macro shows. The app writes
// every change of a status into the page as a new version, so the text of
// the page is what counts, also in an old version: the status of the
// tables is taken only when it has this text. Else the text is looked up
// in the set of the macro, and last over all sets when every status with
// this text has the same colours.
func (s *statusSets) look(macroID, text string) (statusLook, string) {
	if len(s.byID) == 0 {
		return statusLook{}, statusNoTables
	}
	name := strings.ToLower(strings.TrimSpace(text))
	if st := s.ofMacro[macroID]; st != "" {
		if l, ok := s.byID[st]; ok && (name == "" || strings.ToLower(l.name) == name) {
			return l, statusFound
		}
	}
	if set := s.setOf[macroID]; set != "" {
		if l, ok := s.inSet[[2]string{set, name}]; ok {
			return l, statusFound
		}
	}
	same := s.byName[name]
	if len(same) == 0 {
		return statusLook{}, statusUnknown
	}
	for _, l := range same[1:] {
		if !strings.EqualFold(l.background, same[0].background) || !strings.EqualFold(l.text, same[0].text) {
			return statusLook{}, statusAmbiguous // the same text in different colours: not decided here
		}
	}
	return same[0], statusFound
}

// isSet reads a truth value the way the databases write it.
func isSet(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "t", "true", "1", "y":
		return true
	}
	return false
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
			if isSet(rec["OUTLINE"]) {
				p.statuses.outline[id] = true
			}
		}
		if id, set := rec["ID"], rec["CATEGORY"]; id != "" && set != "" && set != "0" {
			// the set the macro takes its statuses from; it tells which
			// status an old version of the page means by a text
			p.statuses.setOf[id] = set
		}
	case tableCalendars:
		c := bCalendar{id: rec["ID"], name: rec["NAME"], description: rec["DESCRIPTION"], parent: rec["PARENT_ID"], spaceKey: rec["SPACE_KEY"],
			store: rec["STORE_KEY"], colour: rec["COLOUR"], zone: rec["TIME_ZONE_ID"], created: rec["CREATED"], subscription: rec["SUBSCRIPTION_ID"]}
		if c.id == "" {
			return nil
		}
		// people are given by their keys here; they only become people
		// of the import file for calendars that are carried over
		// (settlePlugins)
		c.creator, c.outside = rec["CREATOR"], p.outside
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
		r.user = rec["USER_KEY"]
		p.rights = append(p.rights, r)
	case tableCalGroups:
		r := bCalRight{calendar: rec["SUB_CALENDAR_ID"], kind: rec["TYPE"], group: rec["GROUP_NAME"]}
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
		ev.organiser = rec["ORGANISER"]
		p.events = append(p.events, ev)
	case tableEventInvited:
		if id, who := rec["EVENT_ID"], rec["INVITEE_ID"]; id != "" && who != "" {
			p.invited[id] = append(p.invited[id], who)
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

// settlePlugins decides, after all rows are read, which calendars are
// carried over, and makes the people and groups of those calendars people
// and groups of the import file.
//
// Security: tables next to the export (a dump of the database, a folder
// of CSV files) hold the calendars of the whole system. From them only a
// calendar that belongs to a space of the export is carried over, with
// its events, rights and people. A calendar of another space, or of no
// space (a personal one), is dropped here with everything that hangs on
// it: no name, no event, no person of it reaches the import file. When
// such a calendar is shown in a space of the export, that is counted, so
// that someone can decide to export its space as well.
func (b *builder) settlePlugins() {
	p := &b.plugins
	exported := map[string]bool{}
	for _, s := range b.spaces {
		exported[strings.ToLower(s.key)] = true
	}
	byID := map[string]*bCalendar{}
	for i := range p.calendars {
		byID[p.calendars[i].id] = &p.calendars[i]
	}
	// the space of a calendar is its own or that of the calendar it lies in
	spaceOf := func(c *bCalendar) string {
		for n := 0; c.spaceKey == "" && c.parent != "" && byID[c.parent] != nil && n < 20; n++ {
			c = byID[c.parent]
		}
		return strings.ToLower(c.spaceKey)
	}
	carried := map[string]bool{}
	for i := range p.calendars {
		c := &p.calendars[i]
		space := spaceOf(c)
		carried[c.id] = exported[space] || space == "" && !c.outside
		if carried[c.id] {
			continue
		}
		for _, key := range p.shownIn[c.id] {
			if exported[strings.ToLower(key)] {
				b.conv.lose("calendar of a space outside the export that is shown in a space of the export (not carried over)")
				break
			}
		}
		delete(p.props, c.id)
		delete(p.shownIn, c.id)
	}
	kept := p.calendars[:0]
	for _, c := range p.calendars {
		if carried[c.id] {
			if c.creator != "" {
				c.creator = b.userRef(c.creator, "")
			}
			kept = append(kept, c)
		}
	}
	clear(p.calendars[len(kept):])
	p.calendars = kept
	// rights, events and invitations of calendars that are dropped go
	// with them; those of a calendar no row describes stay and are
	// written down as skipped later
	rights := p.rights[:0]
	for _, r := range p.rights {
		if known, there := carried[r.calendar]; there && !known {
			continue
		}
		if carried[r.calendar] {
			if r.user != "" {
				b.userRef(r.user, "")
			}
			if r.group != "" {
				b.groups[r.group] = true
			}
		}
		rights = append(rights, r)
	}
	clear(p.rights[len(rights):])
	p.rights = rights
	events := p.events[:0]
	for _, ev := range p.events {
		if known, there := carried[ev.calendar]; there && !known {
			delete(p.invited, ev.id)
			delete(p.excluded, ev.id)
			continue
		}
		if carried[ev.calendar] {
			if ev.organiser != "" {
				ev.organiser = b.userRef(ev.organiser, "")
			}
			for i, who := range p.invited[ev.id] {
				p.invited[ev.id][i] = b.userRef(who, "")
			}
		} else {
			// an event of a calendar no row describes is skipped; its
			// people are not people of the import file
			ev.organiser = ""
			delete(p.invited, ev.id)
		}
		events = append(events, ev)
	}
	clear(p.events[len(events):])
	p.events = events
}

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
