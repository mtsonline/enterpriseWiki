package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKWorkflowSteps: a step and a condition of an SDK plugin (the
// example hello) in a workflow. The editor is offered them; a workflow may
// use only blocks a usable extension offers (a condition needs both
// ways); the step runs in the worker with the rights of the definer, its
// settings typed and checked, and adds its output to the case data; the
// condition chooses the way; a step that fails for good takes the way for
// errors; with the plugin stopped the case waits and shows the error.
func TestSDKWorkflowSteps(t *testing.T) {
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
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)

	var meta struct {
		ExtTypes []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"ext_types"`
	}
	admin.must("GET", "/api/v1/x/workflow.process/meta", nil, &meta, 200)
	kinds := map[string]string{}
	for _, x := range meta.ExtTypes {
		kinds[x.ID] = x.Kind
	}
	if kinds["example.hello.stamp"] != "step" || kinds["example.hello.isbn_valid"] != "condition" || kinds["example.hello.greetings"] != "" {
		t.Fatalf("extension blocks: %+v", meta.ExtTypes)
	}

	var w cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Flows"}}, &w, 201)
	end := func(id, outcome string) map[string]any {
		return map[string]any{"id": id, "name": id, "type": "end", "outcome": outcome}
	}
	def := func(stamp map[string]string, condElse string) map[string]any {
		cond := map[string]any{"id": "check", "name": "Check", "type": "extension", "next": "stamp",
			"extension": map[string]any{"type": "example.hello.isbn_valid", "config": map[string]string{"field": "isbn"}}}
		if condElse != "" {
			cond["next_else"] = condElse
		}
		return map[string]any{"description": "", "fields": []map[string]any{{"id": "isbn", "label": "ISBN", "type": "text"}}, "steps": []map[string]any{
			cond,
			{"id": "stamp", "name": "Stamp", "type": "extension", "next": "done", "next_else": "broken",
				"extension": map[string]any{"type": "example.hello.stamp", "config": stamp}},
			end("done", "success"), end("bad", "failure"), end("broken", "failure"),
		}}
	}
	newWF := func(d map[string]any, want int) int64 {
		t.Helper()
		var el elem
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": w.ID, "type": "workflow.process", "title": "Books", "body": d}, &el, want)
		return el.ID
	}
	// only blocks of usable extensions; a condition needs both ways
	bad := def(map[string]string{"text": "ok"}, "bad")
	bad["steps"].([]map[string]any)[1]["extension"] = map[string]any{"type": "example.nobody.stamp"}
	newWF(bad, 400)
	newWF(def(map[string]string{"text": "ok"}, ""), 400)

	start := func(wf int64, isbn string) int64 {
		t.Helper()
		var x wfCase
		admin.must("POST", fmt.Sprintf("/api/v1/x/workflow.process/elements/%d/instances", wf), map[string]any{"data": map[string]any{"isbn": isbn}}, &x, 201)
		return x.ID
	}
	runN := func(id int64, n int) wfCase {
		t.Helper()
		for i := 0; i < n; i++ {
			if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_workflow_instances SET wake_at=now() WHERE id=$1 AND wake_at IS NOT NULL`, id); err != nil {
				t.Fatal(err)
			}
			if err := e.app.Workers.RunOnce(ctx, "workflow.process.timers"); err != nil {
				t.Fatal(err)
			}
		}
		var x wfCase
		admin.must("GET", fmt.Sprintf("/api/v1/x/workflow.process/instances/%d", id), nil, &x, 200)
		return x
	}
	run := func(id int64) wfCase { return runN(id, 4) }

	wf := newWF(def(map[string]string{"text": "Approved"}, "bad"), 201)
	// valid ISBN: the condition is true, the step stamps the case
	x := run(start(wf, "978-3-16-148410-0"))
	if x.Status != "done" || x.Step != "done" || x.Data["stamp.stamp"] != "Approved" || x.Data["stamp.by"] != "admin" || !strings.Contains(fmt.Sprint(x.Data["stamp.key"]), "/stamp/") {
		t.Fatalf("a valid ISBN: %+v", x)
	}
	// wrong ISBN: the condition is false
	if x := run(start(wf, "978-3-16-148410-1")); x.Status != "done" || x.Step != "bad" || x.Data["stamp.stamp"] != nil {
		t.Fatalf("a wrong ISBN: %+v", x)
	}
	// a setting that does not fit the form is refused when the step runs
	odd := newWF(def(map[string]string{"text": strings.Repeat("x", 81)}, "bad"), 201)
	if x := run(start(odd, "978-3-16-148410-0")); x.Step != "broken" {
		t.Fatalf("settings that do not fit: %+v", x)
	}
	// a step that fails for good takes the way for errors
	fails := newWF(def(map[string]string{"fail": "true"}, "bad"), 201)
	if x := run(start(fails, "978-3-16-148410-0")); x.Status != "done" || x.Step != "broken" {
		t.Fatalf("a step that failed: %+v", x)
	}
	// the plugin stopped: the case waits with the error (tried again later)
	e.app.Instance.SDK.Stop()
	if x := runN(start(wf, "978-3-16-148410-0"), 1); x.Status != "open" || x.LastError == "" {
		t.Fatalf("without the plugin: %+v", x)
	}
}

// TestSDKWorkflowTriggers: a workflow starts by a trigger of an SDK plugin
// (example.hello.greetings: each greeting chosen when a page is published
// is a match). The worker asks the plugin, starts one case per new match
// with the definer's rights, never twice, keeps the cursor when a start
// fails and starts again from the beginning when the trigger changes.
func TestSDKWorkflowTriggers(t *testing.T) {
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"workflow.run"}}}
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits["workflow.process.trigger_per_hour"] = 4
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)

	var meta struct {
		ExtTypes []struct {
			ID          string `json:"id"`
			Kind        string `json:"kind"`
			PollSeconds int64  `json:"poll_seconds"`
		} `json:"ext_types"`
	}
	admin.must("GET", "/api/v1/x/workflow.process/meta", nil, &meta, 200)
	found := false
	for _, x := range meta.ExtTypes {
		found = found || (x.ID == "example.hello.greetings" && x.Kind == "trigger" && x.PollSeconds == 60)
	}
	if !found {
		t.Fatalf("triggers of extensions: %+v", meta.ExtTypes)
	}

	var w cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Greetings"}}, &w, 201)
	def := func(trigger map[string]any, step map[string]any) map[string]any {
		steps := []map[string]any{{"id": "done", "name": "Done", "type": "end", "outcome": "success"}}
		if step != nil {
			steps = append([]map[string]any{step}, steps...)
		}
		return map[string]any{"description": "", "no_manual": true, "fields": []map[string]any{{"id": "text", "label": "Text", "type": "text"}},
			"steps": steps, "triggers": []map[string]any{trigger}}
	}
	trig := func(typ string, cfg map[string]string) map[string]any {
		return map[string]any{"id": "greet", "type": "extension", "title": "Greeting {{trigger.data.number}}",
			"data": map[string]string{"text": "{{trigger.data.text}}"}, "extension": map[string]any{"type": typ, "config": cfg}}
	}
	newWF := func(d map[string]any, want int) int64 {
		t.Helper()
		var el elem
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": w.ID, "type": "workflow.process", "title": "Greetings", "body": d}, &el, want)
		return el.ID
	}
	// only triggers of usable extensions; a trigger is no step and a step no trigger
	newWF(def(trig("example.nobody.greetings", nil), nil), 400)
	newWF(def(trig("example.hello.stamp", nil), nil), 400)
	newWF(def(map[string]any{"id": "greet", "type": "extension"}, nil), 400)
	newWF(def(trig("example.hello.greetings", map[string]string{"tag": "x"}),
		map[string]any{"id": "s", "name": "S", "type": "extension", "next": "done", "extension": map[string]any{"type": "example.hello.greetings"}}), 400)
	wf := newWF(def(trig("example.hello.greetings", map[string]string{"tag": "first"}), nil), 201)

	poll := func() {
		t.Helper()
		if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_workflow_polls SET next_at=now() WHERE element_id=$1`, wf); err != nil {
			t.Fatal(err)
		}
		if err := e.app.Workers.RunOnce(ctx, "workflow.process.triggers"); err != nil {
			t.Fatal(err)
		}
	}
	type started struct{ title, text, tag, site, workflow, by string }
	cases := func() []started {
		t.Helper()
		rows, err := e.app.DB.Query(ctx, `SELECT i.title, coalesce(i.data->>'text',''), coalesce(i.trigger->>'trigger.data.tag',''), coalesce(i.trigger->>'trigger.data.site',''), coalesce(i.trigger->>'trigger.data.workflow',''), u.username
			FROM plugin_workflow_instances i JOIN users u ON u.id=i.started_by WHERE i.element_id=$1 ORDER BY i.id`, wf)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []started
		for rows.Next() {
			var s started
			if err := rows.Scan(&s.title, &s.text, &s.tag, &s.site, &s.workflow, &s.by); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	cursor := func() string {
		var c string
		if err := e.app.DB.QueryRow(ctx, `SELECT cursor FROM plugin_workflow_polls WHERE element_id=$1`, wf).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	greet := func(text string) {
		t.Helper()
		var d struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": w.ID, "type": "core.html", "title": text, "body": htmlBody("<p>x</p>")}, &d, 201)
		admin.must("POST", fmt.Sprintf("/api/v1/drafts/%d/publish", d.ID), map[string]any{"options": map[string]any{"example.hello.greet-readers": map[string]string{"text": text}}}, nil, 200)
	}
	greetings := func(n int64) {
		t.Helper()
		waitFor(t, "the greetings at the plugin", func() bool {
			var g struct {
				Greetings int64 `json:"greetings"`
			}
			admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
			return g.Greetings == n
		})
	}

	// nothing yet: asked, no case
	poll()
	if c := cases(); len(c) != 0 || cursor() != "0" {
		t.Fatalf("without greetings: %+v, cursor %q", c, cursor())
	}
	// two greetings: two cases, as the definer, with the data of the match
	greet("Hello")
	greet("Welcome")
	greetings(2)
	poll()
	c := cases()
	if len(c) != 2 || c[0].title != "Greeting 1" || c[1].title != "Greeting 2" || c[1].text != "Welcome" || c[0].tag != "first" || c[0].site != e.app.Site || c[0].site == "" || c[0].workflow != fmt.Sprint(wf) || c[0].by != "admin" || cursor() != "2" {
		t.Fatalf("two greetings: %+v, cursor %q", c, cursor())
	}
	// not due yet: not asked
	greet("Later")
	greetings(3)
	if err := e.app.Workers.RunOnce(ctx, "workflow.process.triggers"); err != nil {
		t.Fatal(err)
	}
	if n := len(cases()); n != 2 {
		t.Fatalf("asked before the interval: %d cases", n)
	}
	// the plugin repeats matches (cursor from the beginning): none starts twice
	if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_workflow_polls SET cursor='' WHERE element_id=$1`, wf); err != nil {
		t.Fatal(err)
	}
	poll()
	if c := cases(); len(c) != 3 || c[2].title != "Greeting 3" || cursor() != "3" {
		t.Fatalf("repeated matches: %+v", c)
	}
	// a changed trigger starts again from the beginning; started matches stay started
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", wf), map[string]any{"lang": "en", "title": "Greetings",
		"body": def(trig("example.hello.greetings", map[string]string{"tag": "second"}), nil)}, nil, 200)
	if cursor() != "" {
		t.Fatalf("cursor after a change: %q", cursor())
	}
	poll()
	if n := len(cases()); n != 3 {
		t.Fatalf("after a change: %d cases", n)
	}
	// a start that fails (more than 4 starts in an hour) keeps the cursor:
	// the matches come again and start once the hour is over
	greet("Four")
	greet("Five")
	greetings(5)
	poll()
	var lastError string
	if err := e.app.DB.QueryRow(ctx, `SELECT coalesce(spec->>'_last_error','') FROM plugin_workflow_triggers WHERE element_id=$1`, wf).Scan(&lastError); err != nil {
		t.Fatal(err)
	}
	if c := cases(); len(c) != 4 || cursor() != "3" || !strings.Contains(lastError, "starts in an hour") {
		t.Fatalf("over the limit: %d cases, cursor %q, error %q", len(c), cursor(), lastError)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_workflow_fired SET at = at - interval '2 hours' WHERE element_id=$1`, wf); err != nil {
		t.Fatal(err)
	}
	poll()
	if c := cases(); len(c) != 5 || c[4].title != "Greeting 5" || c[4].tag != "second" || cursor() != "5" {
		t.Fatalf("after the hour: %+v, cursor %q", c, cursor())
	}
	// a step of an extension gets the trigger that started the case, as
	// the wiki kept it (trigger_json; the people of the case cannot change
	// it, unlike the case data)
	stampDef := def(trig("example.hello.greetings", map[string]string{"tag": "third"}),
		map[string]any{"id": "s", "name": "S", "type": "extension", "next": "done", "extension": map[string]any{"type": "example.hello.stamp", "config": map[string]string{"text": "ok"}}})
	wf2 := newWF(stampDef, 201)
	if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_workflow_polls SET next_at=now() WHERE element_id=$1`, wf2); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, "workflow.process.triggers"); err != nil {
		t.Fatal(err)
	}
	tagOf := func() string {
		var tag string
		if err := e.app.DB.QueryRow(ctx, `SELECT coalesce(min(data->>'s.trigger_tag'), '') FROM plugin_workflow_instances WHERE element_id=$1`, wf2).Scan(&tag); err != nil {
			t.Fatal(err)
		}
		return tag
	}
	for i := 0; i < 5 && tagOf() == ""; i++ {
		if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_workflow_instances SET wake_at=now() WHERE element_id=$1 AND wake_at IS NOT NULL`, wf2); err != nil {
			t.Fatal(err)
		}
		if err := e.app.Workers.RunOnce(ctx, "workflow.process.timers"); err != nil {
			t.Fatal(err)
		}
	}
	if tag := tagOf(); tag != "third" {
		t.Fatalf("the step got the trigger %q, want third", tag)
	}
	// the plugin stopped: the error is shown, the cursor stays
	e.app.Instance.SDK.Stop()
	poll()
	var st struct {
		Triggers []struct {
			ID        string `json:"id"`
			LastError string `json:"last_error"`
			Next      string `json:"next"`
		} `json:"triggers"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/workflow.process/elements/%d/triggers", wf), nil, &st, 200)
	if len(st.Triggers) != 1 || st.Triggers[0].LastError == "" || st.Triggers[0].Next == "" || cursor() != "5" {
		t.Fatalf("without the plugin: %+v, cursor %q", st.Triggers, cursor())
	}
}
