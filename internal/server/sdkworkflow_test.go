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
	if kinds["example.hello.stamp"] != "step" || kinds["example.hello.isbn_valid"] != "condition" {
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
