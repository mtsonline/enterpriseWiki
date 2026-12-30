package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// TestImportCalendars: a collection of calendars becomes a calendar with
// its calendars as sources (with their colour); each calendar of events a
// calendar element with the events of the source: a series with an
// excluded and a changed occurrence, the UID kept, the invited person
// interested, nobody notified; a rule the wiki does not know is refused
// with its reason; a restricted calendar is seen only by the people
// named; a subscription of an address outside stays out without the
// answer. Undone and written again, the UID is taken: the event gets a new
// one and the result names it.
func TestImportCalendars(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var anna struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "anna", "password": "Passw0rd!Passw0rd", "display_name": "Anna", "email": "anna@example.com"}, &anna, 201)
	path := filepath.Join(t.TempDir(), "calendars.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []importfile.Line{
		{Kind: "user", Ref: "u-1", Username: "anna", DisplayName: "Anna"},
		{Kind: "user", Ref: "u-9", Username: "nobody-here", DisplayName: "Nobody here"},
		{Kind: "category", Ref: "c-1", Title: "Team space"},
		{Kind: "element", Ref: "e-80", Category: "c-1", Type: "core.html", CreatedAt: "2026-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-80", Number: 1, Lang: "en", Title: "Sync notes", Body: &importfile.Body{Format: importfile.FormatMarkdown, Source: "notes\n"}, At: "2026-01-02T03:04:05Z"},
		{Kind: "calendar", Ref: "k-0", Name: "Team calendars", Type: "calendar", Category: "c-1", Description: "All <dates> of the team"},
		{Kind: "calendar", Ref: "k-1", Name: "Meetings", Type: "events", Parent: "k-0", Color: "#1F845A", TimeZone: "Europe/Vienna"},
		{Kind: "calendar", Ref: "k-2", Name: "Board", Type: "events", Parent: "k-0", TimeZone: "UTC"},
		{Kind: "calendar", Ref: "k-3", Name: "Holidays", Type: "subscription", Parent: "k-0", Settings: map[string]string{"sourceLocation": "https://calendar.example.com/holidays.ics"}},
		{Kind: "event", Ref: "ev-1", Calendar: "k-1", Title: "Weekly sync", Start: "2027-03-01T09:00:00Z", End: "2027-03-01T10:00:00Z",
			Description: "[Sync notes](/.ewiki-import/ref/e-80)", Recurrence: "FREQ=WEEKLY;COUNT=4", Exclusions: []string{"2027-03-08T09:00:00Z"}, UID: "sync-1@source.example.com", Author: "u-1", Invitees: []string{"u-1", "u-9"}},
		{Kind: "event", Ref: "ev-2", Calendar: "k-1", Title: "Weekly sync (moved)", Start: "2027-03-15T13:00:00Z", End: "2027-03-15T14:00:00Z",
			RecurrenceID: "2027-03-15T09:00:00Z", UID: "sync-1@source.example.com", Description: "Moved, see [the notes](/.ewiki-import/ref/e-80)"},
		{Kind: "event", Ref: "ev-3", Calendar: "k-2", Title: "Board meeting", Start: "2027-03-02T15:00:00Z", End: "2027-03-02T17:00:00Z", UID: "board-1@source.example.com"},
		{Kind: "event", Ref: "ev-4", Calendar: "k-1", Title: "Every second", Start: "2027-03-03T09:00:00Z", Recurrence: "FREQ=SECONDLY", UID: "odd-1@source.example.com"},
		{Kind: "permission", Calendar: "k-2", Subject: "u-1", Restrict: true, SourceRights: []string{"view", "edit"}},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"kind:calendar", "type:core.html"},
		Questions: []string{"calendars", "calendar_subscriptions"}}, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- a file of the test
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(raw)
	run := uploadImport(t, e, admin, path, hex.EncodeToString(h[:]))
	if run.State != "checked" {
		t.Fatalf("dry run: %s %s", run.State, run.Report)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0, "permissions": "source"}, nil, 200)
	_, res := runImport(t, e, admin, run.ID, "test")
	if res.Counts["calendar"] != 3 || res.Counts["event"] != 2 || len(res.Refused) != 1 || res.Refused[0].Ref != "ev-4" {
		t.Fatalf("test run: %+v", res)
	}
	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || res.Counts["calendar"] != 3 || res.Counts["event"] != 2 || res.Counts["event_occurrence"] != 1 ||
		len(res.Refused) != 1 || res.Refused[0].Ref != "ev-4" || res.Left["invitee.no_account"] != 1 {
		t.Fatalf("writing: %s %+v", run.State, res)
	}
	codes := map[string]bool{}
	for _, it := range append(res.Skipped, res.Review...) {
		codes[it.Code+":"+it.Ref] = true
	}
	if !codes["answer_subscriptions:k-3"] || !codes["calendar_rights:k-2"] {
		t.Fatalf("skipped and review: %+v %+v", res.Skipped, res.Review)
	}
	ref := func(r string) int64 {
		t.Helper()
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = $2`, run.ID, r).Scan(&id); err != nil {
			t.Fatalf("ref %s: %v", r, err)
		}
		return id
	}
	collection, meetings, board := ref("k-0"), ref("k-1"), ref("k-2")
	var body struct {
		More     string           `json:"more_sources"`
		Settings []map[string]any `json:"source_settings"`
		Intro    struct {
			Source string `json:"source"`
		} `json:"intro"`
	}
	var el struct {
		Body json.RawMessage `json:"body"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?edit=1", collection), nil, &el, 200)
	if err := json.Unmarshal(el.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.More != fmt.Sprintf("calendar:%d; calendar:%d", meetings, board) || len(body.Settings) != 1 || body.Settings[0]["color"] != "#1f845a" ||
		!strings.Contains(body.Intro.Source, `All \<dates\> of the team`) {
		t.Fatalf("collection: %s", el.Body)
	}
	var uid, rrule, exdates, overrides string
	if err := e.app.DB.QueryRow(ctx, `SELECT uid, rrule, exdates::text, overrides::text FROM plugin_events WHERE id = $1`, ref("ev-1")).Scan(&uid, &rrule, &exdates, &overrides); err != nil {
		t.Fatal(err)
	}
	if uid != "sync-1@source.example.com" || rrule != "FREQ=WEEKLY;COUNT=4" || exdates != "{2027-03-08}" || !strings.Contains(overrides, `"2027-03-15"`) || !strings.Contains(overrides, "moved") {
		t.Fatalf("series: %s %s %s %s", uid, rrule, exdates, overrides)
	}
	// the addresses of the import file in the descriptions point into the
	// wiki: of the event and of its changed occurrence
	var desc string
	if err := e.app.DB.QueryRow(ctx, `SELECT description FROM plugin_events WHERE id = $1`, ref("ev-1")).Scan(&desc); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(desc, importfile.RefPrefix) || !strings.Contains(desc, "[Sync notes](/") || strings.Contains(overrides, importfile.RefPrefix) || !strings.Contains(overrides, "the notes](/") {
		t.Fatalf("addresses of the import file left in the event: %q %s", desc, overrides)
	}
	var status string
	if err := e.app.DB.QueryRow(ctx, `SELECT status FROM plugin_event_registrations WHERE event_id = $1 AND user_id = $2 AND occurrence = '2027-03-01'`, ref("ev-1"), anna.ID).Scan(&status); err != nil || status != "interested" {
		t.Fatalf("invited: %q %v", status, err)
	}
	var mails int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM mail_outbox`).Scan(&mails); err != nil || mails != 0 {
		t.Fatalf("the import sent %d mails", mails)
	}
	// the restricted calendar: anna sees it, another person does not
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "otto", "password": "Passw0rd!Passw0rd", "display_name": "Otto", "email": "otto@example.com"}, nil, 201)
	otto, ann := e.client(), e.client()
	otto.login("otto", "Passw0rd!Passw0rd")
	ann.login("anna", "Passw0rd!Passw0rd")
	space := ref("c-1")
	var rule struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", space), map[string]any{"subject_type": "authenticated", "permissions": 1}, &rule, 201)
	ann.must("GET", fmt.Sprintf("/api/v1/elements/%d", board), nil, nil, 200)
	if code := otto.do("GET", fmt.Sprintf("/api/v1/elements/%d", board), nil, nil); code != 404 && code != 403 {
		t.Fatalf("otto sees the restricted calendar: %d", code)
	}
	otto.must("GET", fmt.Sprintf("/api/v1/elements/%d", meetings), nil, nil, 200)

	// the new rule counts as an edit; removed again, the import can be undone
	var plan struct {
		Changed []struct{ Kind, What string } `json:"changed"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, &plan, 200)
	if len(plan.Changed) != 1 || plan.Changed[0].Kind != "rules" {
		t.Fatalf("changes: %+v", plan.Changed)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", rule.ID), nil, nil, 204)
	// undone and written again: the UID is taken by the event in the trash;
	// the old one stays there (restored, it is there twice) and the result
	// names it (decision of the project owner of 27.12.2026)
	admin.must("POST", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, nil, 200)
	runImport(t, e, admin, run.ID, "test")
	_, again := runImport(t, e, admin, run.ID, "write")
	inTrash := false
	for _, it := range again.Review {
		if it.Code == "uid_in_trash" && it.Ref == "ev-1" {
			inTrash = true
		}
	}
	if !inTrash || again.Counts["event"] != 2 {
		t.Fatalf("written again: %+v", again)
	}
	var events int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_events`).Scan(&events); err != nil || events != 4 {
		t.Fatalf("events after writing again (the old ones stay in the trash): %d %v", events, err)
	}
}
