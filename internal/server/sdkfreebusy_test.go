package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKFreeBusy: when a person is busy comes from the calendar she
// connected, only after she agreed, only as spans of time; nothing about
// people without consent or a calendar; the limits of people and days
// hold; agreeing needs a chosen calendar.
func TestSDKFreeBusy(t *testing.T) {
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
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits["core.calendar.busy_people"] = 3
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	// ben may list the people of the wiki (only then he may ask about them)
	var role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Planners", "permissions": []string{"core.users.list_all"}}, &role, 201)
	ids := map[string]int64{}
	for _, n := range []string{"eva", "ben", "cleo"} {
		var u struct {
			ID int64 `json:"id"`
		}
		roles := []int64{}
		if n == "ben" {
			roles = append(roles, role.ID)
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Passw0rd!Passw0rd", "display_name": n, "email": n + "@example.com", "roles": roles}, &u, 201)
		ids[n] = u.ID
	}
	eva, ben := e.client(), e.client()
	eva.login("eva", "Passw0rd!Passw0rd")
	ben.login("ben", "Passw0rd!Passw0rd")

	// agreeing needs a chosen calendar
	eva.must("PUT", "/api/v1/me/calendar/busy", map[string]any{"share": true}, nil, 400)
	eva.must("PUT", "/api/v1/me/connections/example.hello/service-key/key", map[string]any{"key": "eva-key"}, nil, 204)
	eva.must("PUT", "/api/v1/me/calendar", map[string]any{"plugin": "example.hello", "provider": "service-key"}, nil, 204)

	// an event eva is registered for, written into her calendar
	var team cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &team, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", team.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	var calEl elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": team.ID, "type": "content.events", "title": "Courses", "body": map[string]any{"view": "list"}}, &calEl, 201)
	start := time.Now().UTC().Truncate(time.Hour).AddDate(0, 0, 3)
	var ev struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/x/content.events/calendars/%d/events", calEl.ID), map[string]any{"title": "Yoga", "starts_at": start, "ends_at": start.Add(time.Hour),
		"tz": "UTC", "location": "Hall", "registration": true}, &ev, 201)
	eva.must("POST", fmt.Sprintf("/api/v1/x/content.events/events/%d/registrations", ev.ID), map[string]any{"occurrence": start.Format("2006-01-02")}, nil, 200)
	if err := e.app.Workers.RunOnce(ctx, "plugin.calendar.deliver"); err != nil {
		t.Fatal(err)
	}

	type person struct {
		Person int64 `json:"person"`
		Known  bool  `json:"known"`
		Busy   []struct {
			Start time.Time `json:"start"`
			End   time.Time `json:"end"`
		} `json:"busy"`
	}
	ask := func(people ...int64) []person {
		t.Helper()
		var out struct {
			People []person `json:"people"`
		}
		ben.must("POST", "/api/v1/calendar/busy", map[string]any{"people": people, "from": start.Add(-2 * time.Hour), "to": start.Add(6 * time.Hour)}, &out, 200)
		return out.People
	}
	// without her consent nothing is known
	if got := ask(ids["eva"]); len(got) != 1 || got[0].Known || len(got[0].Busy) != 0 {
		t.Fatalf("before agreeing: %+v", got)
	}
	eva.must("PUT", "/api/v1/me/calendar/busy", map[string]any{"share": true}, nil, 204)
	var me struct {
		Share bool `json:"share_busy"`
	}
	eva.must("GET", "/api/v1/me/calendar", nil, &me, 200)
	if !me.Share {
		t.Fatal("consent not shown")
	}
	got := ask(ids["eva"], ids["ben"])
	if len(got) != 2 || !got[0].Known || len(got[0].Busy) != 1 || !got[0].Busy[0].Start.Equal(start) || !got[0].Busy[0].End.Equal(start.Add(time.Hour)) {
		t.Fatalf("eva's busy time: %+v", got)
	}
	if got[1].Known {
		t.Fatalf("ben has no calendar: %+v", got[1])
	}
	// she takes it back: nothing known again (also not from the kept answer)
	eva.must("PUT", "/api/v1/me/calendar/busy", map[string]any{"share": false}, nil, 204)
	if got := ask(ids["eva"]); got[0].Known {
		t.Fatalf("after taking it back: %+v", got)
	}
	// someone who may not list people learns nothing about them
	eva.must("PUT", "/api/v1/me/calendar/busy", map[string]any{"share": true}, nil, 204)
	cleo := e.client()
	cleo.login("cleo", "Passw0rd!Passw0rd")
	var hidden struct {
		People []person `json:"people"`
	}
	cleo.must("POST", "/api/v1/calendar/busy", map[string]any{"people": []int64{ids["eva"]}, "from": start.Add(-2 * time.Hour), "to": start.Add(6 * time.Hour)}, &hidden, 200)
	if len(hidden.People) != 1 || hidden.People[0].Known {
		t.Fatalf("without listing people: %+v", hidden.People)
	}
	// limits
	ben.must("POST", "/api/v1/calendar/busy", map[string]any{"people": []int64{1, 2, 3, 4}, "from": start, "to": start.Add(time.Hour)}, nil, 400)
	ben.must("POST", "/api/v1/calendar/busy", map[string]any{"people": []int64{ids["eva"]}, "from": start, "to": start.AddDate(0, 0, 15)}, nil, 400)
	ben.must("POST", "/api/v1/calendar/busy", map[string]any{"people": []int64{ids["eva"]}, "from": start, "to": start}, nil, 400)
	// only for people who are signed in
	e.client().must("POST", "/api/v1/calendar/busy", map[string]any{"people": []int64{ids["eva"]}, "from": start, "to": start.Add(time.Hour)}, nil, 401)
}
