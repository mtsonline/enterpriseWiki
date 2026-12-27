package wordpress

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTables(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The tables of the database say what the export leaves out: which
// plugins are active, the language of each post, and which posts a plugin
// limits. A limited post never becomes public; nothing else of the tables
// is read, least of all a secret of the options.
func TestTablesOfTheDatabase(t *testing.T) {
	dir := writeTables(t, map[string]string{
		"options.tsv": "option_name\toption_value\n" +
			"active_plugins\ta:2:{i:0;s:43:\"the-events-calendar/the-events-calendar.php\";i:1;s:19:\"acme-thing/acme.php\";}\n" +
			"mailserver_pass\tSECRETPASSWORD\n" +
			"timezone_string\tEurope/Vienna\n",
		"icl_translations.tsv": "element_type\telement_id\ttrid\tlanguage_code\tsource_language_code\n" +
			"post_page\t10\t7\tde\tNULL\npost_page\t11\t7\ten\tde\ntax_category\t10\t9\tfr\tNULL\n",
		"posts_tree.tsv":    "ID\tpost_parent\tpost_type\n30\t0\tpage\n31\t30\tpage\n32\t31\tpage\n",
		"term_taxonomy.tsv": "term_taxonomy_id\tterm_id\ttaxonomy\tparent\tslug\n4\t4\tcategory\t0\tinternal\n5\t5\tcategory\t4\tboard\n",
		"pp_groups.tsv":     "ID\tgroup_name\tgroup_description\tmetagroup_type\tmetagroup_id\n1\tSECRET all\t\twp_role\twp_anon\n5\tSECRET staff\t\t\t\n",
		"ppc_exceptions.tsv": "exception_id\tagent_type\tagent_id\tfor_item_source\tfor_item_type\tfor_item_status\toperation\tmod_type\tvia_item_source\tvia_item_type\n" +
			"1\tpp_group\t5\tpost\tpage\t\tread\texclude\tpost\t\n" +
			"2\tpp_group\t1\tpost\tpost\t\tread\texclude\tterm\tcategory\n" +
			"3\tpp_group\t5\tpost\tpage\t\tedit\texclude\tpost\t\n" +
			"4\tpp_group\t1\tpost\ttribe_events\t\tread\tinclude\tpost\t\n" +
			"5\tpp_group\t5\tpost\tpage\t\tread\tinclude\tpost\t\n" +
			"6\tuser\t9\tpost\tpage\t\tread\tadditional\tpost\t\n",
		"ppc_exception_items.tsv": "eitem_id\texception_id\titem_id\tassign_for\tinherited_from\n" +
			"1\t1\t20\titem\t0\n2\t1\t30\tchildren\t0\n3\t2\t4\tchildren\t0\n4\t3\t50\titem\t0\n5\t4\t60\titem\t0\n6\t5\t10\titem\t0\n7\t6\t50\titem\t0\n",
		"users.tsv":      "ID\tuser_login\tdisplay_name\tuser_email\n9\tsecret.user\tSECRET User\tuser@example.org\n",
		"notes.tsv":      "a\n1\n",
		"readme.txt":     "not a table",
		"tec_events.tsv": "",
	})
	page := func(id, parent string) string {
		return wxrItem(id, "page", "publish", parent, "Page "+id, "p"+id, "text", "")
	}
	inCat := func(id, slug string) string {
		return wxrItem(id, "post", "publish", "0", "Post "+id, "post"+id, "text", `<category domain="category" nicename="`+slug+`">`+cdata(slug)+`</category>`)
	}
	ev := func(id string) string {
		return wxrItem(id, "tribe_events", "publish", "0", "Event "+id, "e"+id, "text", meta("_EventStartDateUTC", "2026-07-01 16:00:00")+meta("_EventEndDateUTC", "2026-07-01 18:00:00"))
	}
	m, lines, rep := buildWXRWith(t, page("10", "0")+page("11", "0")+page("20", "0")+page("30", "0")+page("31", "30")+page("32", "31")+page("50", "0")+
		inCat("40", "internal")+inCat("41", "board")+inCat("42", "open")+ev("60")+ev("61"), dir)
	state := map[string]string{}
	for _, l := range ofKind(lines, "element") {
		if l.Source != nil {
			state[l.Source.ID] = l.State
		}
	}
	for id, want := range map[string]string{
		"10": "current", "11": "current", "50": "current", "42": "current", "60": "current",
		"20": "draft",                // reading taken from a group
		"31": "draft", "32": "draft", // the pages below a limited page
		"40": "draft", "41": "draft", // a limited category and the one below it
		"61": "draft", // visitors see only the listed events
	} {
		if state[id] != want {
			t.Errorf("post %s arrives as %q, want %q", id, state[id], want)
		}
	}
	// the rule names the pages below page 30, not the page itself
	if state["30"] != "current" {
		t.Errorf("page 30 arrives as %q", state["30"])
	}
	lang := map[string]string{}
	for _, l := range ofKind(lines, "revision") {
		lang[l.Element] = l.Lang
	}
	if lang["e-10"] != "de" || lang["e-11"] != "en" {
		t.Errorf("languages: %v", lang)
	}
	if len(ofKind(lines, "event")) != 1 {
		t.Errorf("only the event everybody may see is put into the calendar: %d", len(ofKind(lines, "event")))
	}
	if !contains(m.Questions, "protected") {
		t.Errorf("questions: %v", m.Questions)
	}
	finding := map[string]int{}
	for _, f := range rep.Findings {
		finding[f.Code] = f.Count
	}
	if finding["limited-by-rules-of-the-database"] != 6 || finding["rules-not-worked-out"] != 1 || finding["active-plugins-unknown"] != 1 || finding["rule:read exclude via post"] != 2 {
		t.Errorf("findings: %v", finding)
	}
	plugin := map[string]string{}
	for _, p := range rep.Plugins {
		plugin[p.ID] = p.State
	}
	if plugin["acme-thing"] != "unknown" || plugin["the-events-calendar"] == "" {
		t.Errorf("plugins: %v", plugin)
	}
	raw, _ := json.Marshal(rep)
	for _, secret := range []string{"SECRETPASSWORD", "SECRET all", "secret.user", "user@example.org"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the report holds %q", secret)
		}
	}
}

func TestTablesFolderMustHoldSomething(t *testing.T) {
	e := &Export{}
	if err := e.UsePluginTables(writeTables(t, map[string]string{"other.tsv": "a\n1\n"})); err == nil {
		t.Error("a folder without any file of the queries must be refused")
	}
	if err := e.UsePluginTables(writeTables(t, map[string]string{"ppc_exceptions.tsv": "exception_id\tagent_type\n1\tuser\n"})); err == nil {
		t.Error("a file without the columns of the query must be refused")
	}
}

// A list of active plugins that cannot be read is said, not passed over.
func TestUnreadableListOfPluginsIsReported(t *testing.T) {
	dir := writeTables(t, map[string]string{"options.tsv": "option_name\toption_value\nactive_plugins\ta:1:{i:0;s:99:\"too/short.php\";}\n"})
	_, _, rep := buildWXRWith(t, wxrItem("10", "page", "publish", "0", "Page", "p", "text", ""), dir)
	found := false
	for _, f := range rep.Findings {
		found = found || f.Code == "active-plugins-unreadable"
	}
	if !found {
		t.Errorf("findings: %+v", rep.Findings)
	}
}

func TestValuesOfTheDatabaseClient(t *testing.T) {
	if got := unescapeTSV(`a\tb\nc\\d\0\x`); got != "a\tb\nc\\d\x00\\x" {
		t.Errorf("%q", got)
	}
}

// A page shows a table of the table plugin by its number. Which table has
// which number is only in the options; with them the table is written
// into the page, and its cells go through the conversion like any content.
func TestTableShownByNumberIsWrittenIntoThePage(t *testing.T) {
	dir := writeTables(t, map[string]string{
		"options.tsv": "option_name\toption_value\ntablepress_tables\t{\"last_id\":3,\"table_post\":{\"3\":70}}\n",
	})
	cells := `[["Name","Room"],["Ada <script>evil()</script>","<a href=\"javascript:alert(1)\">A1</a>"]]`
	items := wxrItem("70", "tablepress_table", "publish", "0", "Rooms", "rooms", cells, "") +
		wxrItem("10", "page", "publish", "0", "Page", "page", "Before\n\n[table id=3 /]\n\n[table id=9 /]\n\nAfter", "")
	m, lines, _ := buildWXRWith(t, items, dir)
	var got string
	for _, l := range ofKind(lines, "revision") {
		if l.Element == "e-10" {
			got = l.Body.Source
		}
	}
	for _, want := range []string{"Name", "Room", "Ada", "A1", `source="shortcode table"`} {
		if !strings.Contains(got, want) {
			t.Errorf("the page lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "evil") || strings.Contains(got, "javascript") {
		t.Errorf("the cells did not go through the conversion:\n%s", got)
	}
	if lost(m, "the table is written into the page") != 1 || lost(m, "shortcode table (kept as import-missing)") != 1 {
		t.Errorf("losses: %+v", m.Losses)
	}
	// without the tables of the database the place stays a marked block
	_, lines, _ = buildWXRWith(t, items, "")
	for _, l := range ofKind(lines, "revision") {
		if l.Element == "e-10" && strings.Contains(l.Body.Source, "Ada") {
			t.Errorf("a number nobody knows must not show a table:\n%s", l.Body.Source)
		}
	}
}

// Redirects kept by hand in a plugin: one old address that leads to a
// post of the export is carried over; a pattern, a target outside, a
// redirect that depends on who asks, and one switched off are not.
func TestRedirectsKeptByHand(t *testing.T) {
	dir := writeTables(t, map[string]string{
		"redirection_items.tsv": "id\turl\tmatch_url\tregex\tstatus\taction_type\taction_code\taction_data\tmatch_type\ttitle\n" +
			"1\t/old-name/\t/old-name\t0\tenabled\turl\t301\t/p10/\turl\t\n" +
			"2\t/go/(.*)\t\t1\tenabled\turl\t301\t/p10/\turl\t\n" +
			"3\t/out/\t\t0\tenabled\turl\t301\thttps://partner.example.org/\turl\t\n" +
			"4\t/members/\t\t0\tenabled\turl\t301\ta:2:{s:9:\"logged_in\";s:5:\"/p10/\";}\tlogin\t\n" +
			"5\t/off/\t\t0\tdisabled\turl\t301\t/p10/\turl\t\n" +
			"6\t/p10/\t\t0\tenabled\turl\t301\t/p10/\turl\t\n" +
			"7\t/gone/\t\t0\tenabled\terror\t410\t\turl\t\n",
	})
	m, lines, _ := buildWXRWith(t, wxrItem("10", "page", "publish", "0", "Page", "p10", "text", ""), dir)
	var by []string
	for _, l := range ofKind(lines, "redirect") {
		by = append(by, l.Source.Kind+" "+l.Source.Path+" -> "+l.To)
	}
	if strings.Join(by, "; ") != "page /p10 -> e-10; redirect /old-name -> e-10" {
		t.Errorf("redirects: %v", by)
	}
	n := 0
	for _, l := range m.Losses {
		if strings.HasPrefix(l.What, "redirect of the old site that is not carried over") {
			n += l.Count
		}
	}
	if n != 5 {
		t.Errorf("redirects not carried over: %d, %+v", n, m.Losses)
	}
}

// Two events plugins store local times only. With the time zone of the
// site (from the options) their events become events of a calendar;
// without it they stay pages, because a guessed zone would move them.
func TestEventsWithLocalTimesNeedTheZoneOfTheSite(t *testing.T) {
	items := wxrItem("80", "mec-events", "publish", "0", "Evening", "events/evening", "text",
		meta("mec_start_date", "2026-01-15")+meta("mec_end_date", "2026-01-15")+meta("mec_start_time_hour", "7")+meta("mec_start_time_minutes", "30")+meta("mec_start_time_ampm", "PM")+
			meta("mec_end_time_hour", "9")+meta("mec_end_time_minutes", "0")+meta("mec_end_time_ampm", "PM")+`<category domain="mec_location" nicename="hall">`+cdata("Main Hall")+`</category>`) +
		wxrItem("81", "mec-events", "publish", "0", "Day", "events/day", "text", meta("mec_start_date", "2026-07-01")+meta("mec_end_date", "2026-07-02")+meta("mec_allday", "1")) +
		wxrItem("82", "event_listing", "publish", "0", "Listing", "event/listing", "text",
			meta("_event_start_date", "2026-07-01 18:00:00")+meta("_event_end_date", "2026-07-01 20:00:00")+meta("_event_location", "Example Street 1"))
	dir := writeTables(t, map[string]string{"options.tsv": "option_name\toption_value\ntimezone_string\tEurope/Vienna\n"})
	_, lines, _ := buildWXRWith(t, items, dir)
	events := map[string][2]string{}
	place := map[string]string{}
	for _, l := range ofKind(lines, "event") {
		events[l.Source.ID], place[l.Source.ID] = [2]string{l.Start, l.End}, l.Location
	}
	want := map[string][2]string{
		"80": {"2026-01-15T18:30:00Z", "2026-01-15T20:00:00Z"}, // winter: one hour ahead of UTC
		"81": {"2026-07-01T00:00:00Z", "2026-07-03T00:00:00Z"},
		"82": {"2026-07-01T16:00:00Z", "2026-07-01T18:00:00Z"}, // summer: two hours
	}
	for id, w := range want {
		if events[id] != w {
			t.Errorf("event %s: %v, want %v", id, events[id], w)
		}
	}
	if place["80"] != "Main Hall" || place["82"] != "Example Street 1" {
		t.Errorf("places: %v", place)
	}
	for _, c := range ofKind(lines, "calendar") {
		if c.TimeZone != "Europe/Vienna" {
			t.Errorf("calendar %s: zone %q", c.Ref, c.TimeZone)
		}
	}
	// without the zone only the event of whole days has a moment
	m, lines, _ := buildWXRWith(t, items, "")
	if n := len(ofKind(lines, "event")); n != 1 || lost(m, "local time and no time zone of the site") != 2 {
		t.Errorf("without a zone: %d events, %+v", n, m.Losses)
	}
}
