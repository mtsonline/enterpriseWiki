package server_test

import (
	"fmt"
	"testing"
	"time"
)

// TestEventSourceSettings: a calendar shows other calendars with a name,
// a colour and shown or not on opening; only sources it has may be set;
// a reader who may not view a source calendar sees neither its events nor
// its name; the rights of the source calendar always apply.
func TestEventSourceSettings(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type idOnly struct {
		ID int64 `json:"id"`
	}
	var open, closed, main idOnly
	var pub, secret idOnly
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Public"}}, &pub, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Secret"}}, &secret, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": pub.ID, "type": "content.events", "title": "Holidays", "body": map[string]any{"view": "list"}}, &open, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": secret.ID, "type": "content.events", "title": "Board", "body": map[string]any{"view": "list"}}, &closed, 201)
	sources := fmt.Sprintf("calendar:%d; calendar:%d", open.ID, closed.ID)
	body := func(settings []map[string]any) map[string]any {
		return map[string]any{"view": "list", "more_sources": sources, "source_settings": settings}
	}
	// a setting of a source the calendar does not have, twice, a bad colour, a long name
	for _, bad := range [][]map[string]any{
		{{"source": "calendar:999999"}},
		{{"source": fmt.Sprintf("calendar:%d", open.ID)}, {"source": fmt.Sprintf("calendar:%d", open.ID)}},
		{{"source": fmt.Sprintf("calendar:%d", open.ID), "color": "red"}},
		{{"source": fmt.Sprintf("calendar:%d", open.ID), "name": "x\ny"}},
	} {
		if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": pub.ID, "type": "content.events", "title": "Main", "body": body(bad)}, nil); code != 400 {
			t.Fatalf("setting %v: %d, want 400", bad, code)
		}
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": pub.ID, "type": "content.events", "title": "Main", "body": body([]map[string]any{
		{"source": fmt.Sprintf("calendar:%d", open.ID), "name": "Days off", "color": "#1f845a"},
		{"source": fmt.Sprintf("calendar:%d", closed.ID), "name": "Board meetings", "color": "#ae2e24", "hidden": true},
	})}, &main, 201)
	start := time.Now().Add(48 * time.Hour).Truncate(time.Hour)
	for _, c := range []idOnly{open, closed} {
		admin.must("POST", fmt.Sprintf("/api/v1/x/content.events/calendars/%d/events", c.ID), map[string]any{"title": fmt.Sprintf("Event %d", c.ID),
			"starts_at": start, "ends_at": start.Add(time.Hour), "tz": "UTC"}, nil, 201)
	}
	type view struct {
		Key    string `json:"key"`
		Name   string `json:"name"`
		Color  string `json:"color"`
		Hidden bool   `json:"hidden"`
	}
	var got struct {
		Sources []view `json:"sources"`
		Events  []struct {
			CalendarID int64 `json:"calendar_id"`
		} `json:"events"`
	}
	url := fmt.Sprintf("/api/v1/x/content.events/calendars/%d/events", main.ID)
	admin.must("GET", url, nil, &got, 200)
	want := []view{{fmt.Sprintf("calendar:%d", open.ID), "Days off", "#1f845a", false}, {fmt.Sprintf("calendar:%d", closed.ID), "Board meetings", "#ae2e24", true}}
	if len(got.Sources) != 2 || got.Sources[0] != want[0] || got.Sources[1] != want[1] || len(got.Events) != 2 {
		t.Fatalf("admin: %+v", got)
	}
	// a reader of the public category only: the board calendar is not there,
	// not even its name
	var rea idOnly
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rea", "password": "Passw0rd!Passw0rd"}, &rea, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", pub.ID), map[string]any{"subject_type": "user", "subject_id": rea.ID, "permissions": 1}, nil, 201)
	reader := e.client()
	reader.login("rea", "Passw0rd!Passw0rd")
	got.Sources, got.Events = nil, nil
	reader.must("GET", url, nil, &got, 200)
	if len(got.Sources) != 1 || got.Sources[0] != want[0] || len(got.Events) != 1 || got.Events[0].CalendarID != open.ID {
		t.Fatalf("reader: %+v", got)
	}
}
