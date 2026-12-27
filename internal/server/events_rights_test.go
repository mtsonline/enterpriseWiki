package server_test

import (
	"fmt"
	"testing"
	"time"
)

// TestEventCalendarRights: a calendar has permissions of its own (instance
// permissions): write creates events, edit_own and delete_own change and
// delete the own ones, edit and delete all of them, attendees sees the
// participants, manage changes the calendar
// itself. The permissions to create and edit pages in its category are not
// enough; rules of the calendar add to named permissions of the category;
// nothing without seeing the calendar.
func TestEventCalendarRights(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type idOnly struct {
		ID int64 `json:"id"`
	}
	var team, calA, calB idOnly
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &team, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": team.ID, "type": "content.events", "title": "Calendar A", "body": map[string]any{"view": "list"}}, &calA, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": team.ID, "type": "content.events", "title": "Calendar B", "body": map[string]any{"view": "list"}}, &calB, 201)
	users := map[string]int64{}
	for _, u := range []string{"pat", "con", "edi", "att", "out"} {
		var x idOnly
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": "Passw0rd!Passw0rd"}, &x, 201)
		users[u] = x.ID
	}
	login := func(u string) *client {
		c := e.client()
		c.login(u, "Passw0rd!Passw0rd")
		return c
	}
	pat, con, edi, att, out := login("pat"), login("con"), login("edi"), login("att"), login("out")
	acl := fmt.Sprintf("/api/v1/categories/%d/acl", team.ID)
	var patRule idOnly
	for _, u := range []string{"pat", "con", "att"} {
		// everybody but "out" reads the category; pat may also create and edit pages there
		perms := 1
		if u == "pat" {
			perms = 1 | 2 | 4 | 8
		}
		var rule idOnly
		admin.must("POST", acl, map[string]any{"subject_type": "user", "subject_id": users[u], "permissions": perms}, &rule, 201)
		if u == "pat" {
			patRule = rule
		}
	}
	// con writes and changes or deletes the own events of calendar A only (a
	// rule of the instance), edi writes, changes and deletes
	// all events of every calendar in the category (a named permission of
	// the category), att sees the participants of calendar A
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/rights", calA.ID), map[string]any{"rules": []map[string]any{
		{"subject_type": "user", "subject_id": users["con"], "actions": []string{"content.events.write", "content.events.edit_own", "content.events.delete_own"}},
		{"subject_type": "user", "subject_id": users["att"], "actions": []string{"content.events.attendees"}},
	}}, nil, 200)
	admin.must("POST", acl, map[string]any{"subject_type": "user", "subject_id": users["edi"], "permissions": 1, "actions": []string{"content.events.write", "content.events.edit", "content.events.delete"}}, nil, 201)

	events := func(id int64) string { return fmt.Sprintf("/api/v1/x/content.events/calendars/%d/events", id) }
	start := time.Now().Add(72 * time.Hour).Truncate(time.Hour)
	ev := func(title string) map[string]any {
		return map[string]any{"title": title, "starts_at": start, "ends_at": start.Add(time.Hour), "tz": "UTC", "registration": true}
	}
	var mine, theirs idOnly
	// creating and editing pages of the category is not enough
	if code := pat.do("POST", events(calA.ID), ev("Pat"), nil); code != 403 {
		t.Fatalf("page editor created an event: %d", code)
	}
	if code := out.do("POST", events(calA.ID), ev("Out"), nil); code != 404 {
		t.Fatalf("outsider: %d, want 404 (the calendar is not visible)", code)
	}
	con.must("POST", events(calA.ID), ev("Mine"), &mine, 201)
	// the rules of calendar A do not reach calendar B
	if code := con.do("POST", events(calB.ID), ev("Elsewhere"), nil); code != 403 {
		t.Fatalf("contributor of A created in B: %d", code)
	}
	admin.must("POST", events(calA.ID), ev("Theirs"), &theirs, 201)
	event := func(id int64) string { return fmt.Sprintf("/api/v1/x/content.events/events/%d", id) }
	// the own events only
	con.must("PUT", event(mine.ID), ev("Mine, changed"), nil, 200)
	if code := con.do("PUT", event(theirs.ID), ev("Taken"), nil); code != 403 {
		t.Fatalf("contributor changed another event: %d", code)
	}
	if code := con.do("DELETE", event(theirs.ID), nil, nil); code != 403 {
		t.Fatalf("contributor deleted another event: %d", code)
	}
	// changing the own events does not delete them (a permission of its own)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/rights", calA.ID), map[string]any{"rules": []map[string]any{
		{"subject_type": "user", "subject_id": users["con"], "actions": []string{"content.events.write", "content.events.edit_own"}},
		{"subject_type": "user", "subject_id": users["att"], "actions": []string{"content.events.attendees"}},
	}}, nil, 200)
	if code := con.do("DELETE", event(mine.ID), nil, nil); code != 403 {
		t.Fatalf("deleting the own event without delete_own: %d", code)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/rights", calA.ID), map[string]any{"rules": []map[string]any{
		{"subject_type": "user", "subject_id": users["con"], "actions": []string{"content.events.write", "content.events.edit_own", "content.events.delete_own"}},
		{"subject_type": "user", "subject_id": users["att"], "actions": []string{"content.events.attendees"}},
	}}, nil, 200)
	// a named permission on the category applies to every calendar there,
	// also to one with rules of its own (they add to it)
	edi.must("PUT", event(theirs.ID), ev("Edited"), nil, 200)
	var inB idOnly
	edi.must("POST", events(calB.ID), ev("By edi"), &inB, 201)
	admin.must("POST", events(calB.ID), ev("Admin in B"), &theirs, 201)
	edi.must("PUT", event(theirs.ID), ev("Edited in B"), nil, 200)
	edi.must("DELETE", event(theirs.ID), nil, nil, 204)
	// participants: att on calendar A, not con for an event of another person
	reg := event(mine.ID) + "/registrations"
	pat.must("POST", reg, map[string]any{"occurrence": start.UTC().Format("2006-01-02")}, nil, 200)
	att.must("GET", reg, nil, nil, 200)
	con.must("GET", reg, nil, nil, 200) // organiser of the own event
	if code := pat.do("GET", reg, nil, nil); code != 403 {
		t.Fatalf("participant list for a reader: %d", code)
	}
	// the calendar itself: only who manages it (editing pages and all events is not enough)
	for name, c := range map[string]*client{"pat": pat, "edi": edi, "con": con} {
		if code := c.do("PUT", fmt.Sprintf("/api/v1/elements/%d", calB.ID), map[string]any{"title": "Renamed", "body": map[string]any{"view": "month"}}, nil); code != 403 {
			t.Fatalf("%s changed the calendar: %d", name, code)
		}
	}
	// manage: a rule of calendar B (it then has rules of its own)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/rights", calB.ID), map[string]any{"rules": []map[string]any{
		{"subject_type": "user", "subject_id": users["edi"], "actions": []string{"content.events.manage"}}}}, nil, 200)
	var b struct {
		Rev int `json:"rev"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?edit=1", calB.ID), nil, &b, 200)
	edi.must("PUT", fmt.Sprintf("/api/v1/elements/%d", calB.ID), map[string]any{"title": "Renamed", "body": map[string]any{"view": "month"}, "base_rev": b.Rev}, nil, 200)
	// what the calendar tells the caller
	var info struct {
		Calendar struct {
			CanCreate bool `json:"can_create"`
		} `json:"calendar"`
	}
	pat.must("GET", events(calA.ID), nil, &info, 200)
	if info.Calendar.CanCreate {
		t.Fatal("can_create for a page editor without the permission of the calendar")
	}
	con.must("GET", events(calA.ID), nil, &info, 200)
	if !info.Calendar.CanCreate {
		t.Fatal("no can_create for the contributor")
	}

	// the own registrations: only those of calendars the person still
	// sees, not of a calendar in the trash (also after an import was
	// undone) nor of one whose rights were taken away
	var regs []struct {
		EventID int64 `json:"event_id"`
	}
	myRegs := "/api/v1/x/content.events/me/registrations"
	pat.must("GET", myRegs, nil, &regs, 200)
	if len(regs) != 1 || regs[0].EventID != mine.ID {
		t.Fatalf("own registrations: %+v", regs)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", patRule.ID), nil, nil, 204)
	pat.must("GET", myRegs, nil, &regs, 200)
	if len(regs) != 0 {
		t.Fatalf("registrations of a calendar no longer visible: %+v", regs)
	}
	con.must("POST", reg, map[string]any{"occurrence": start.UTC().Format("2006-01-02")}, nil, 200)
	con.must("GET", myRegs, nil, &regs, 200)
	if len(regs) != 1 {
		t.Fatalf("own registration of the contributor: %+v", regs)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", calA.ID), nil, nil, 204)
	con.must("GET", myRegs, nil, &regs, 200)
	if len(regs) != 0 {
		t.Fatalf("registrations of a calendar in the trash: %+v", regs)
	}
}
