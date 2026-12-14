//go:build linux

package server_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKJobs: the jobs of an SDK plugin run when they are due, once per
// interval (also when two rounds come at the same moment), with the
// plugin's own account; a job whose manifest allows it is started by hand
// with the person, also as a trial run; the history keeps the summaries;
// a job without manual cannot be started by hand, and other people see
// nothing.
func TestSDKJobs(t *testing.T) {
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
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)

	type run struct {
		ID      int64  `json:"id"`
		Site    string `json:"site"`
		Manual  bool   `json:"manual"`
		DryRun  bool   `json:"dry_run"`
		OK      *bool  `json:"ok"`
		Summary string `json:"summary"`
		Error   string `json:"error"`
	}
	type job struct {
		Name            string `json:"name"`
		IntervalSeconds int64  `json:"interval_seconds"`
		Manual          bool   `json:"manual"`
		PerSite         bool   `json:"per_site"`
		Runs            []run  `json:"runs"`
	}
	jobs := func() map[string]job {
		var list []job
		admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/jobs", nil, &list, 200)
		out := map[string]job{}
		for _, j := range list {
			out[j.Name] = j
		}
		return out
	}
	js := jobs()
	if len(js) != 2 || !js["greet"].Manual || js["count"].Manual || !js["count"].PerSite || js["count"].IntervalSeconds != 3600 || len(js["greet"].Runs) != 0 {
		t.Fatalf("the jobs: %+v", js)
	}

	// due: both run, with the plugin's own account; at the same moment
	// again, or within the interval: not again
	now := time.Now()
	e.app.Instance.RunDueSDKJobs(context.Background(), now)
	e.app.Instance.RunDueSDKJobs(context.Background(), now)
	e.app.Instance.RunDueSDKJobs(context.Background(), now.Add(30*time.Minute))
	js = jobs()
	if r := js["count"].Runs; len(r) != 1 || r[0].OK == nil || !*r[0].OK || r[0].Summary != "counted for the site main" || r[0].Manual {
		t.Fatalf("count: %+v", r)
	}
	if r := js["greet"].Runs; len(r) != 1 || r[0].Summary != "greeted, started by the schedule" {
		t.Fatalf("greet: %+v", r)
	}
	// after the interval: again
	e.app.Instance.RunDueSDKJobs(context.Background(), now.Add(61*time.Minute))
	if r := jobs()["count"].Runs; len(r) != 2 {
		t.Fatalf("count after the interval: %+v", r)
	}

	// by hand, waiting for the end: with the person, also as a trial run
	var got run
	admin.must("POST", "/api/v1/admin/plugins/sdk/example.hello/jobs/greet/run", map[string]any{"wait": true}, &got, 200)
	if got.OK == nil || !*got.OK || !got.Manual || got.Summary != "greeted, started by admin" {
		t.Fatalf("by hand: %+v", got)
	}
	admin.must("POST", "/api/v1/admin/plugins/sdk/example.hello/jobs/greet/run", map[string]any{"wait": true, "dry_run": true}, &got, 200)
	if !got.DryRun || got.Summary != "would greet (a trial run), started by admin" {
		t.Fatalf("trial run: %+v", got)
	}
	// a run by hand does not move the schedule
	e.app.Instance.RunDueSDKJobs(context.Background(), now.Add(23*time.Hour))
	if r := jobs()["greet"].Runs; len(r) != 3 {
		t.Fatalf("the schedule moved by runs by hand: %+v", r)
	}
	// only jobs whose manifest allows it; unknown jobs; other people
	if code := admin.do("POST", "/api/v1/admin/plugins/sdk/example.hello/jobs/count/run", map[string]any{}, nil); code != 400 {
		t.Fatalf("a job without manual by hand: %d", code)
	}
	if code := admin.do("POST", "/api/v1/admin/plugins/sdk/example.hello/jobs/nope/run", map[string]any{}, nil); code != 404 {
		t.Fatalf("an unknown job: %d", code)
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "jobreader", "password": "Pw-jobreader-Passw0rd!", "roles": []int64{}}, nil, 201)
	reader := e.client()
	reader.login("jobreader", "Pw-jobreader-Passw0rd!")
	if code := reader.do("GET", "/api/v1/admin/plugins/sdk/example.hello/jobs", nil, nil); code != 403 {
		t.Fatalf("someone else lists the jobs: %d", code)
	}
	if code := reader.do("POST", "/api/v1/admin/plugins/sdk/example.hello/jobs/greet/run", map[string]any{}, nil); code != 403 {
		t.Fatalf("someone else starts a job: %d", code)
	}

	// a run that never ended (a node stopped) is marked interrupted when
	// its time limit has long passed, and the job can run again
	if _, err := e.app.Instance.Shared.Exec(context.Background(), `INSERT INTO sdk_job_runs (plugin_id, job, site, started_at, deadline) VALUES ('example.hello', 'count', 'main', $1, $2)`,
		now.Add(-3*time.Hour), now.Add(-3*time.Hour).Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	e.app.Instance.RunDueSDKJobs(context.Background(), now.Add(3*time.Hour))
	r := jobs()["count"].Runs
	if len(r) != 4 || r[0].OK == nil || !*r[0].OK {
		t.Fatalf("after an interrupted run: %+v", r)
	}
	interrupted := false
	for _, x := range r {
		interrupted = interrupted || (x.OK != nil && !*x.OK && x.Error != "")
	}
	if !interrupted {
		t.Fatalf("the run without an end is not marked interrupted: %+v", r)
	}
}
