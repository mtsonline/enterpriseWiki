package wordpress

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/report"
)

// buildWXR builds the import file of an export made of the given items.
func buildWXR(t *testing.T, items string) (*importfile.Manifest, []importfile.Line) {
	t.Helper()
	m, lines, _ := buildWXRWith(t, items, "")
	return m, lines
}

// wxrDocument puts items into an export file.
func wxrDocument(items string) string {
	return `<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:excerpt="http://wordpress.org/export/1.2/excerpt/" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:wp="http://wordpress.org/export/1.2/">
<channel><title>Site</title><link>https://old.example.org</link><language>de-AT</language><wp:wxr_version>1.2</wp:wxr_version>
<wp:base_site_url>https://old.example.org</wp:base_site_url>
<wp:author><wp:author_id>5</wp:author_id><wp:author_login>` + cdata("secret.editor") + `</wp:author_login><wp:author_email>` + cdata("editor@example.org") + `</wp:author_email><wp:author_display_name>` + cdata("Editor") + `</wp:author_display_name></wp:author>
` + items + `</channel></rss>`
}

// buildWXRWith does the same with a folder of tables of the database
// beside the export, and returns the report as well.
func buildWXRWith(t *testing.T, items, tables string) (*importfile.Manifest, []importfile.Line, *report.Report) {
	t.Helper()
	xml := wxrDocument(items)
	name := filepath.Join(t.TempDir(), "export.xml")
	if err := os.WriteFile(name, []byte(xml), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := Open(name, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if tables != "" {
		if err := e.UsePluginTables(tables); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := Analyze(e)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out.ewikiimport")
	if _, err := Build(e, out, true); err != nil {
		t.Fatal(err)
	}
	m, lines, _ := readImport(t, out)
	return m, lines, rep
}

func lost(m *importfile.Manifest, part string) int {
	for _, l := range m.Losses {
		if strings.Contains(l.What, part) {
			return l.Count
		}
	}
	return 0
}

const weekly = `a:3:{s:5:"rules";a:1:{i:0;a:4:{s:4:"type";s:6:"Custom";s:6:"custom";a:3:{s:8:"interval";s:1:"2";s:4:"type";s:6:"Weekly";s:4:"week";a:1:{s:3:"day";a:2:{i:0;s:1:"1";i:1;s:1:"3";}}}s:8:"end-type";s:5:"After";s:9:"end-count";s:1:"6";}}s:10:"exclusions";a:1:{i:0;a:2:{s:4:"type";s:6:"Custom";s:6:"custom";a:2:{s:4:"type";s:4:"Date";s:4:"date";a:1:{s:4:"date";s:10:"2026-07-15";}}}}s:11:"description";N;}`

// An event of the events plugin arrives as a page and as an event of a
// calendar: with place, organizer, whole days, a series the program
// understands, and never a series it does not.
func TestEventsBecomeEventsOfACalendar(t *testing.T) {
	cat := `<category domain="tribe_events_cat" nicename="talks">` + cdata("Talks") + `</category>`
	ev := func(id, status, extra string) string {
		return wxrItem(id, "tribe_events", status, "0", "Event "+id, "event/e"+id, "<p>text of the event</p>", extra)
	}
	times := meta("_EventStartDate", "2026-07-01 18:00:00") + meta("_EventEndDate", "2026-07-01 20:00:00") +
		meta("_EventStartDateUTC", "2026-07-01 16:00:00") + meta("_EventEndDateUTC", "2026-07-01 18:00:00") + meta("_EventTimezone", "Europe/Vienna")
	m, lines := buildWXR(t,
		wxrItem("70", "tribe_venue", "publish", "0", "Main Hall", "venue/main", "", meta("_VenueAddress", "Example Street 1")+meta("_VenueCity", "Sampletown")+meta("_VenueZip", "1234")+meta("_VenueCountry", "Austria"))+
			wxrItem("71", "tribe_organizer", "publish", "0", "Office", "organizer/office", "", meta("_OrganizerPhone", "+43 000")+meta("_OrganizerWebsite", "https://office.example.org/"))+
			wxrItem("72", "tribe_organizer", "publish", "0", "Club", "organizer/club", "", "")+
			ev("80", "publish", cat+times+meta("_EventVenueID", "70")+meta("_EventOrganizerID", "71")+meta("_EventOrganizerID", "72")+meta("_EventURL", "https://tickets.example.org/")+meta("_EventCost", "5")+meta("_EventCurrencySymbol", "€")+meta("_EventRecurrence", weekly))+
			ev("81", "publish", meta("_EventAllDay", "yes")+meta("_EventStartDate", "2026-08-03 00:00:00")+meta("_EventEndDate", "2026-08-04 23:59:59")+meta("_EventStartDateUTC", "2026-08-02 22:00:00")+meta("_EventEndDateUTC", "2026-08-04 21:59:59"))+
			ev("82", "draft", times)+
			ev("83", "publish", times+meta("_EventRecurrence", strings.Replace(weekly, `s:6:"Weekly"`, `s:6:"Hourly"`, 1)))+
			ev("84", "publish", ""))
	if !contains(m.Needs, "kind:calendar") || !contains(m.Questions, "calendars") {
		t.Errorf("needs %v questions %v", m.Needs, m.Questions)
	}
	// every event is a page as before
	pages := 0
	for _, l := range ofKind(lines, "element") {
		if l.Source != nil && l.Source.Kind == "tribe_events" {
			pages++
		}
	}
	if pages != 5 {
		t.Errorf("pages of events: %d", pages)
	}
	cals := ofKind(lines, "calendar")
	if len(cals) != 3 || cals[0].Type != "calendar" || cals[0].TimeZone != "Europe/Vienna" || cals[1].Parent != cals[0].Ref {
		t.Fatalf("calendars: %+v", cals)
	}
	events := map[string]importfile.Line{}
	for _, l := range ofKind(lines, "event") {
		events[l.Source.ID] = l
	}
	if len(events) != 3 {
		t.Fatalf("events: %d", len(events))
	}
	e := events["80"]
	if e.Start != "2026-07-01T16:00:00Z" || e.End != "2026-07-01T18:00:00Z" || e.AllDay || e.URL != "https://tickets.example.org/" {
		t.Errorf("times of the event: %+v", e)
	}
	if e.Location != "Main Hall, Example Street 1, 1234 Sampletown, Austria" {
		t.Errorf("place: %q", e.Location)
	}
	for _, want := range []string{"](" + importfile.RefPrefix + "ref/e-80)", "Organizer: Office, +43 000, https://office.example.org/", "Organizer: Club", "Cost: € 5"} {
		if !strings.Contains(e.Description, want) {
			t.Errorf("description lacks %q: %q", want, e.Description)
		}
	}
	if e.Recurrence != "FREQ=WEEKLY;BYDAY=MO,WE;INTERVAL=2;COUNT=6" {
		t.Errorf("rule: %q", e.Recurrence)
	}
	// the day left out, at the local time of the event (summer time)
	if len(e.Exclusions) != 1 || e.Exclusions[0] != "2026-07-15T16:00:00Z" {
		t.Errorf("exclusions: %v", e.Exclusions)
	}
	if !strings.HasSuffix(e.Calendar, shortHash("talks")) {
		t.Errorf("calendar of the event: %q", e.Calendar)
	}
	if d := events["81"]; !d.AllDay || d.Start != "2026-08-03T00:00:00Z" || d.End != "2026-08-05T00:00:00Z" {
		t.Errorf("whole days: %+v", d)
	}
	if x := events["83"]; x.Recurrence != "" || lost(m, "series of an event whose rule is not understood") != 1 {
		t.Errorf("a rule that is not understood must not be simplified: %q", x.Recurrence)
	}
	if lost(m, "event that is not public") != 1 || lost(m, "event without a readable start") != 1 {
		t.Errorf("losses: %+v", m.Losses)
	}
}

// Older versions of the plugin store each event of a series as an item of
// its own; the rule on each of them must not show them again.
func TestSeriesStoredAsItemsIsNotRepeated(t *testing.T) {
	at := func(day string) string {
		return meta("_EventStartDateUTC", "2026-07-"+day+" 16:00:00") + meta("_EventEndDateUTC", "2026-07-"+day+" 18:00:00") + meta("_EventRecurrence", weekly)
	}
	_, lines := buildWXR(t, wxrItem("90", "tribe_events", "publish", "0", "First", "event/first", "x", at("01"))+
		wxrItem("91", "tribe_events", "publish", "90", "Second", "event/first/2026-07-08", "x", at("08")))
	events := ofKind(lines, "event")
	if len(events) != 2 || events[0].Recurrence != "" || events[1].Recurrence != "" {
		t.Fatalf("events: %+v", events)
	}
}

func TestRuleOfASeries(t *testing.T) {
	start := time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)
	rule := func(inner string) string {
		return `a:1:{s:5:"rules";a:1:{i:0;a:` + itoa(1+strings.Count(inner, `s:4:"type"`)+strings.Count(inner, `s:6:"custom"`)-strings.Count(inner, `s:8:"interval"`)) + `:{` + inner + `s:8:"end-type";s:5:"Never";}}}`
	}
	str := func(s string) string { return `s:` + itoa(len(s)) + `:"` + s + `";` }
	custom := func(typ, rest string) string {
		return str("type") + str("Custom") + str("custom") + `a:` + itoa(2+strings.Count(rest, "\x00")) + `:{` + str("interval") + str("1") + str("type") + str(typ) + strings.ReplaceAll(rest, "\x00", "") + `}`
	}
	for _, c := range []struct {
		name, raw, want string
		known, has      bool
	}{
		{"every day", rule(str("type") + str("Every Day")), "FREQ=DAILY", true, true},
		{"no series", rule(str("type") + str("None")), "", true, false},
		{"first Monday", rule(custom("Monthly", "\x00"+str("month")+`a:2:{`+str("number")+str("First")+str("day")+str("1")+`}`)), "FREQ=MONTHLY;BYDAY=1MO", true, true},
		{"day of the month", rule(custom("Monthly", "\x00"+str("month")+`a:1:{`+str("number")+str("15")+`}`)), "FREQ=MONTHLY;BYMONTHDAY=15", true, true},
		{"yearly in another month", rule(custom("Yearly", "\x00"+str("year")+`a:1:{`+str("month")+`a:1:{i:0;`+str("7")+`}}`)), "", false, true},
		{"broken", `a:1:{s:5:"rules";a:1:{`, "", false, true},
		{"an object is never read", `O:8:"stdClass":0:{}`, "", false, false},
	} {
		got, _, known, has := tribeRule(c.raw, start, nil, false)
		if got != c.want || known != c.known || has != c.has {
			t.Errorf("%s: %q known %v has %v", c.name, got, known, has)
		}
	}
}

func itoa(n int) string {
	if n >= 10 {
		return itoa(n/10) + string(rune('0'+n%10))
	}
	return string(rune('0' + n))
}

func TestPHPValueIsReadWithLimits(t *testing.T) {
	v, ok := phpValue(`a:2:{s:1:"a";i:5;i:0;a:1:{s:2:"ä";b:1;}}`)
	if !ok || phpText(phpAt(v, "a")) != "5" || phpAt(v, "0", "ä") != true {
		t.Fatalf("value: %v %v", v, ok)
	}
	for _, bad := range []string{``, `s:5:"ab";`, `a:1:{s:1:"a";}`, `a:99999999:{}`, `i:5;x`, `s:-1:"";`, strings.Repeat(`a:1:{i:0;`, 40) + `N;` + strings.Repeat(`}`, 40)} {
		if _, ok := phpValue(bad); ok {
			t.Errorf("read: %q", bad)
		}
	}
}
