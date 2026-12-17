package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKCalendar: the events a person is registered for are written into
// the calendar the person chose at another service (the example plugin's
// calendar, connection service-key), with the person's call token; the
// e-mail then comes without an invitation. Without a choice nothing is
// written and the invitation stays. A move updates the same event, a
// cancellation removes it; a failing calendar is tried again and then
// kept for the administration. Ending the connection ends the choice.
func TestSDKCalendar(t *testing.T) {
	ctx := context.Background()
	program := filepath.Join(t.TempDir(), "hello")
	build := exec.Command("go", "build", "-o", program, "./examples/hello")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
		c.Mail.From = "wiki@example.com"
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits["core.plugins.sdk_calendar_attempts"] = 2
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	mails := &capture{}
	e.app.Mail.SetTransport(mails)
	admin := e.client()
	admin.login("admin", adminPW)
	for _, n := range []string{"eva", "ben"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Passw0rd!Passw0rd", "display_name": n, "email": n + "@example.com"}, nil, 201)
	}
	eva, ben := e.client(), e.client()
	eva.login("eva", "Passw0rd!Passw0rd")
	ben.login("ben", "Passw0rd!Passw0rd")

	// a calendar can be chosen only with the account connected
	type choice struct {
		Plugin    string `json:"plugin"`
		Provider  string `json:"provider"`
		Connected bool   `json:"connected"`
		Chosen    bool   `json:"chosen"`
	}
	calendars := func(c *client) []choice {
		t.Helper()
		var out struct {
			Calendars []choice `json:"calendars"`
		}
		c.must("GET", "/api/v1/me/calendar", nil, &out, 200)
		return out.Calendars
	}
	if got := calendars(eva); len(got) != 1 || got[0].Plugin != "example.hello" || got[0].Provider != "service-key" || got[0].Connected || got[0].Chosen {
		t.Fatalf("calendars before connecting: %+v", got)
	}
	pick := map[string]any{"plugin": "example.hello", "provider": "service-key"}
	eva.must("PUT", "/api/v1/me/calendar", pick, nil, 409)
	eva.must("PUT", "/api/v1/me/calendar", map[string]any{"plugin": "example.hello", "provider": "other"}, nil, 404)
	eva.must("PUT", "/api/v1/me/connections/example.hello/service-key/key", map[string]any{"key": "eva-key"}, nil, 204)
	eva.must("PUT", "/api/v1/me/calendar", pick, nil, 204)
	if got := calendars(eva); !got[0].Connected || !got[0].Chosen {
		t.Fatalf("calendars after choosing: %+v", got)
	}

	var team cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &team, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", team.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	var calEl elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": team.ID, "type": "content.events", "title": "Courses", "body": map[string]any{"view": "list"}}, &calEl, 201)
	start := time.Now().UTC().Truncate(time.Hour).AddDate(0, 0, 3)
	var ev struct {
		ID  int64  `json:"id"`
		UID string `json:"uid"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/x/content.events/calendars/%d/events", calEl.ID), map[string]any{"title": "Yoga", "starts_at": start, "ends_at": start.Add(time.Hour),
		"tz": "UTC", "location": "Hall", "registration": true}, &ev, 201)
	date := start.Format("2006-01-02")
	uid := ev.UID + "-" + date
	reg := fmt.Sprintf("/api/v1/x/content.events/events/%d/registrations", ev.ID)

	deliver := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "plugin.calendar.deliver"); err != nil {
			t.Fatal(err)
		}
	}
	calendarOf := func(who string) []string {
		t.Helper()
		var g struct {
			Calendar map[string][]string `json:"calendar"`
		}
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
		return g.Calendar[who]
	}
	eva.must("POST", reg, map[string]any{"occurrence": date}, nil, 200)
	ben.must("POST", reg, map[string]any{"occurrence": date}, nil, 200)
	deliver()
	if got := calendarOf("eva"); !slices.Equal(got, []string{uid + " Yoga"}) {
		t.Fatalf("eva's calendar: %v", got)
	}
	if got := calendarOf("ben"); len(got) != 0 {
		t.Fatalf("ben chose no calendar: %v", got)
	}
	// the e-mail: no invitation where the wiki writes the calendar itself
	e.flushMail(t)
	if n := len(mails.calendarParts("eva@example.com")); n != 0 {
		t.Fatalf("eva got %d invitations as well", n)
	}
	if n := len(mails.calendarParts("ben@example.com")); n != 1 {
		t.Fatalf("ben got %d invitations", n)
	}
	// a change updates the same event
	admin.must("PUT", fmt.Sprintf("/api/v1/x/content.events/events/%d", ev.ID), map[string]any{"title": "Yoga outside", "starts_at": start, "ends_at": start.Add(time.Hour),
		"tz": "UTC", "location": "Park", "registration": true}, nil, 200)
	deliver()
	if got := calendarOf("eva"); !slices.Equal(got, []string{uid + " Yoga outside"}) {
		t.Fatalf("after the change: %v", got)
	}
	// unregistering removes it
	eva.must("DELETE", reg+"?occurrence="+date, nil, nil, 204)
	deliver()
	if got := calendarOf("eva"); len(got) != 0 {
		t.Fatalf("after unregistering: %v", got)
	}

	// a calendar that fails: tried again, then kept for the administration
	var bad struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/x/content.events/calendars/%d/events", calEl.ID), map[string]any{"title": "Run [fail]", "starts_at": start, "ends_at": start.Add(time.Hour),
		"tz": "UTC", "registration": true}, &bad, 201)
	eva.must("POST", fmt.Sprintf("/api/v1/x/content.events/events/%d/registrations", bad.ID), map[string]any{"occurrence": date}, nil, 200)
	type entry struct {
		ID       int64  `json:"id"`
		Status   string `json:"status"`
		Attempts int    `json:"attempts"`
	}
	queue := func() []entry {
		t.Helper()
		var out struct {
			Entries []entry `json:"entries"`
		}
		admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/calendar", nil, &out, 200)
		return out.Entries
	}
	for range 2 {
		deliver()
		if _, err := e.app.DB.Exec(ctx, `UPDATE calendar_outbox SET next_at = now() WHERE status = 'queued'`); err != nil {
			t.Fatal(err)
		}
	}
	failed := queue()
	if len(failed) != 1 || failed[0].Status != "failed" || failed[0].Attempts != 2 {
		t.Fatalf("failed entry: %+v", failed)
	}
	path := fmt.Sprintf("/api/v1/admin/plugins/sdk/example.hello/calendar/%d", failed[0].ID)
	admin.must("POST", path+"/retry", map[string]any{}, nil, 204)
	if got := queue(); got[0].Status != "queued" || got[0].Attempts != 0 {
		t.Fatalf("retried: %+v", got)
	}
	admin.must("DELETE", path, nil, nil, 404) // only a failed entry
	for range 2 {
		deliver()
		if _, err := e.app.DB.Exec(ctx, `UPDATE calendar_outbox SET next_at = now() WHERE status = 'queued'`); err != nil {
			t.Fatal(err)
		}
	}
	admin.must("DELETE", path, nil, nil, 204)
	if got := queue(); len(got) != 0 {
		t.Fatalf("discarded entry still listed: %+v", got)
	}
	ben.must("GET", "/api/v1/admin/plugins/sdk/example.hello/calendar", nil, nil, 403)

	// ending the connection ends the choice and what waits for it
	eva.must("POST", reg, map[string]any{"occurrence": date}, nil, 200)
	eva.must("DELETE", "/api/v1/me/connections/example.hello/service-key", nil, nil, 204)
	var left int
	if err := e.app.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM calendar_choices) + (SELECT count(*) FROM calendar_outbox)`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("choice or entries left after disconnecting: %d %v", left, err)
	}
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('calendar.choice', 'plugin.calendar.failed', 'plugin.calendar.retry', 'plugin.calendar.discard')`).Scan(&audited); err != nil || audited < 5 {
		t.Fatalf("audit entries: %d %v", audited, err)
	}
}
