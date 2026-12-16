package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKPublishOptions: a publish option of an SDK plugin (the example
// hello: a greeting to the readers). It is offered to signed-in people;
// its value is checked against the option's form when publishing or
// scheduling (texts of the dialog are typed by the schema); the plugin
// gets it with the event core.element.published, which it did not
// subscribe to, and only when the option was chosen.
func TestSDKPublishOptions(t *testing.T) {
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

	const key = "example.hello.greet-readers"
	var list struct {
		Options []struct {
			Key    string            `json:"key"`
			Labels map[string]string `json:"labels"`
			Params []struct {
				Name     string `json:"name"`
				Required bool   `json:"required"`
			} `json:"params"`
		} `json:"options"`
	}
	admin.must("GET", "/api/v1/publish-options", nil, &list, 200)
	if len(list.Options) != 1 || list.Options[0].Key != key || list.Options[0].Labels["de"] != "Die Lesenden grüßen (Beispiel-Plugin)" ||
		len(list.Options[0].Params) != 1 || list.Options[0].Params[0].Name != "text" || !list.Options[0].Params[0].Required {
		t.Fatalf("options: %+v", list.Options)
	}
	if code := e.client().do("GET", "/api/v1/publish-options", nil, nil); code != 401 {
		t.Fatalf("options for guests: %d", code)
	}

	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "News"}}, &c, 201)
	draft := func(title string) int64 {
		var d struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": c.ID, "type": "core.html", "title": title, "body": htmlBody("<p>x</p>")}, &d, 201)
		return d.ID
	}
	publish := func(id int64, body map[string]any, want int) {
		t.Helper()
		admin.must("POST", fmt.Sprintf("/api/v1/drafts/%d/publish", id), body, nil, want)
	}
	opt := func(v any) map[string]any { return map[string]any{"options": map[string]any{key: v}} }
	// events written for the plugin and not yet acknowledged (delivered
	// events leave the table)
	events := func() int {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM sdk_events WHERE plugin_id='example.hello' AND type='core.element.published'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	greetings := func() int64 {
		var g struct {
			Greetings int64 `json:"greetings"`
		}
		waitFor(t, "all events delivered", func() bool { return events() == 0 })
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
		return g.Greetings
	}

	// wrong values are refused before anything is published
	d := draft("Opening")
	publish(d, opt(map[string]any{}), 400)                                // required text missing
	publish(d, opt(map[string]any{"text": strings.Repeat("x", 81)}), 400) // too long
	publish(d, opt(map[string]any{"text": "Hi", "other": "x"}), 400)      // unknown field
	publish(d, opt([]string{"Hi"}), 400)                                  // not an object
	publish(d, opt(map[string]any{"text": 5}), 400)                       // not a text
	if n := events(); n != 0 {
		t.Fatalf("events before publishing: %d", n)
	}
	// chosen: the plugin gets the value with the event
	publish(d, opt(map[string]string{"text": "Welcome, readers!"}), 200)
	var g struct {
		Greetings    int64  `json:"greetings"`
		LastGreeting string `json:"last_greeting"`
	}
	waitFor(t, "the greeting at the plugin", func() bool {
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
		return g.Greetings > 0
	})
	if g.Greetings != 1 || g.LastGreeting != "Welcome, readers!" {
		t.Fatalf("the plugin got %+v", g)
	}
	// not chosen (null or missing): no event
	publish(draft("Quiet"), opt(nil), 200)
	publish(draft("Quiet too"), map[string]any{}, 200)
	if n := greetings(); n != 1 {
		t.Fatalf("greetings without the option: %d", n)
	}

	// scheduled: checked now, delivered when it is published
	s := draft("Later")
	at := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	publish(s, map[string]any{"at": at, "options": map[string]any{key: map[string]any{"text": ""}}}, 400)
	publish(s, map[string]any{"at": at, "options": map[string]any{key: map[string]any{"text": "See you later"}}}, 200)
	if n := greetings(); n != 1 {
		t.Fatalf("a greeting before the publication: %d", n)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE element_drafts SET publish_at = now() - interval '1 minute' WHERE id=$1`, s); err != nil {
		t.Fatal(err)
	}
	if n, err := e.app.Content.PublishDue(ctx, e.app.Auth.LoadPrincipal, nil); err != nil || n != 1 {
		t.Fatalf("scheduled publication: %d %v", n, err)
	}
	waitFor(t, "the scheduled greeting at the plugin", func() bool {
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
		return g.Greetings > 1
	})
	if g.Greetings != 2 || g.LastGreeting != "See you later" {
		t.Fatalf("the plugin got %+v", g)
	}
}
