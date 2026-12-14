package server_test

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// TestSDKEmits: an SDK plugin emits an event of its own (manifest: emits)
// through the outbox, in the transaction of its change. Another plugin
// that subscribed to it by name receives it with the payload the
// emitter's schema allows, and a webhook gets it only when it chose the
// event, never with "all events" (plan "sdk-emits"). Both plugins run as
// real processes (sdk/examples/notes emits, sdk/examples/hello receives).
func TestSDKEmits(t *testing.T) {
	dir := t.TempDir()
	programs := map[string]string{}
	for _, name := range []string{"notes", "hello"} {
		programs[name] = filepath.Join(dir, name)
		build := exec.Command("go", "build", "-o", programs[name], "./examples/"+name)
		build.Dir = "../../sdk"
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, out)
		}
	}
	manifest := func(name string) string {
		p, err := filepath.Abs("../../sdk/examples/" + name + "/plugin.yaml")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{
			{Program: programs["notes"], Manifest: manifest("notes"), Grants: []string{"audit.write", "content.read", "mail.send"}},
			{Program: programs["hello"], Manifest: manifest("hello")},
		}
	})
	t.Cleanup(func() {
		e.app.Instance.SDK.Stop()
		if err := db.ResetForTests(context.Background(), e.app.Instance.Shared); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)

	// the choice of webhooks: the plugin's event with its label; a made-up one is refused
	var hooks struct {
		PluginEvents []struct {
			Name   string            `json:"name"`
			Plugin string            `json:"plugin"`
			Label  map[string]string `json:"label"`
		} `json:"plugin_events"`
	}
	admin.must("GET", "/api/v1/admin/webhooks", nil, &hooks, 200)
	if len(hooks.PluginEvents) != 1 || hooks.PluginEvents[0].Name != "example.notes.note.added" || hooks.PluginEvents[0].Plugin != "example.notes" ||
		hooks.PluginEvents[0].Label["de"] != "Eine Notiz wurde hinzugefügt" {
		t.Fatalf("events of plugins for webhooks: %+v", hooks.PluginEvents)
	}
	admin.must("POST", "/api/v1/admin/webhooks", map[string]any{"name": "Made up", "url": "https://hooks.example.com/x", "format": "json",
		"events": []string{"example.notes.note.gone"}}, nil, 400)
	var chosen, all struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/webhooks", map[string]any{"name": "Notes", "url": "https://hooks.example.com/notes", "format": "json",
		"events": []string{"example.notes.note.added"}}, &chosen, 201)
	admin.must("POST", "/api/v1/admin/webhooks", map[string]any{"name": "All", "url": "https://hooks.example.com/all", "format": "json"}, &all, 201)

	// a note: the event reaches the other plugin, with its payload
	var made struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/x/example.notes/notes", map[string]string{"text": "Order paper."}, &made, 201)
	var greeting struct {
		NotesAdded int64 `json:"notes_added"`
		LastNote   int64 `json:"last_note"`
	}
	waitFor(t, "the event at the other plugin", func() bool {
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &greeting, 200)
		return greeting.NotesAdded > 0
	})
	if greeting.NotesAdded != 1 || greeting.LastNote != made.ID {
		t.Fatalf("the other plugin got %+v, the note is %d", greeting, made.ID)
	}

	// the webhook that chose it got it, with the payload; "all events" did not
	var payload []byte
	if err := e.app.DB.QueryRow(ctx, `SELECT payload FROM webhook_deliveries WHERE webhook_id = $1 AND event = 'example.notes.note.added'`, chosen.ID).Scan(&payload); err != nil {
		t.Fatalf("the webhook that chose the event: %v", err)
	}
	var ev struct {
		Object struct {
			Type string `json:"type"`
			ID   int64  `json:"id"`
		} `json:"object"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil || ev.Object.Type != "example.notes.note" || ev.Object.ID != made.ID ||
		ev.Data["id"] != float64(made.ID) || ev.Data["for_people"] != float64(0) || len(ev.Data) != 2 {
		t.Fatalf("the webhook's event: %s", payload)
	}
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries WHERE webhook_id = $1`, all.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a webhook with all events got %d events of the plugin (%v)", n, err)
	}
	// never back to the emitter
	if err := e.app.Instance.Shared.QueryRow(ctx, `SELECT count(*) FROM sdk_events WHERE plugin_id = 'example.notes' AND type = 'example.notes.note.added'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the emitter got its own event %d times (%v)", n, err)
	}
	// the administration shows what the plugin emits
	var list struct {
		Plugins []struct {
			ID    string   `json:"id"`
			Emits []string `json:"emits"`
		} `json:"plugins"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk", nil, &list, 200)
	found := false
	for _, p := range list.Plugins {
		if p.ID == "example.notes" {
			found = len(p.Emits) == 1 && p.Emits[0] == "example.notes.note.added"
		}
	}
	if !found {
		t.Fatalf("the plugin's events in the administration: %+v", list.Plugins)
	}
}
