package server_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// TestSDKNotifyChannels: a notification channel of an SDK plugin (the
// example hello: "log"). Off by default, each person switches it on; a
// notification is put in the outbox with the notification and delivered
// by the job; the switches per kind apply; "not reachable" switches the
// channel off for the person, who is told in the wiki; "retry" waits and
// tries again; switching it off drops what waits; keys never switch it.
func TestSDKNotifyChannels(t *testing.T) {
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
	var pia struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "pia", "password": "Pw-pia-Passw0rd!xy"}, &pia, 201)
	me := e.client()
	me.login("pia", "Pw-pia-Passw0rd!xy")

	type channel struct {
		Plugin    string            `json:"plugin"`
		Name      string            `json:"name"`
		Labels    map[string]string `json:"labels"`
		Enabled   bool              `json:"enabled"`
		OffReason string            `json:"off_reason"`
	}
	list := func() channel {
		var l struct {
			Channels []channel `json:"channels"`
		}
		me.must("GET", "/api/v1/me/notify-channels", nil, &l, 200)
		if len(l.Channels) != 1 || l.Channels[0].Plugin != "example.hello" || l.Channels[0].Name != "log" || l.Channels[0].Labels["de"] != "Protokoll des Beispiel-Plugins" {
			t.Fatalf("channels: %+v", l.Channels)
		}
		return l.Channels[0]
	}
	if c := list(); c.Enabled {
		t.Fatal("a channel is on by default")
	}
	send := func(title string) {
		t.Helper()
		if _, err := e.app.Notify.Send(ctx, []int64{pia.ID}, notify.Message{Kind: "access_request", Text: func(string) (string, string) { return title, "Body of " + title }}); err != nil {
			t.Fatal(err)
		}
	}
	waiting := func() int {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM sdk_notify_outbox WHERE user_id=$1`, pia.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	deliver := func() {
		t.Helper()
		// what is due now, sent by the job (it runs every minute and when
		// a notification is queued)
		if _, err := e.app.DB.Exec(ctx, `UPDATE sdk_notify_outbox SET next_at = now() WHERE user_id=$1`, pia.ID); err != nil {
			t.Fatal(err)
		}
		if err := e.app.Workers.RunOnce(ctx, "sdk.notify.deliver"); err != nil {
			t.Fatal(err)
		}
	}
	var g struct {
		Delivered     int64  `json:"delivered"`
		LastDelivered string `json:"last_delivered"`
	}
	greeting := func() {
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
	}

	// off: nothing goes to the plugin
	send("Before")
	if n := waiting(); n != 0 {
		t.Fatalf("queued while off: %d", n)
	}
	// on: delivered by the job
	me.must("PUT", "/api/v1/me/notify-channels/example.hello/log", map[string]bool{"enabled": true}, nil, 204)
	me.must("PUT", "/api/v1/me/notify-channels/example.hello/nothing", map[string]bool{"enabled": true}, nil, 404)
	send("Hello Pia")
	waitFor(t, "the delivery", func() bool { deliver(); greeting(); return g.Delivered > 0 })
	if g.Delivered != 1 || g.LastDelivered != "Hello Pia" || waiting() != 0 {
		t.Fatalf("delivered: %+v, waiting %d", g, waiting())
	}
	// the switch of the kind applies
	me.must("PUT", "/api/v1/me/notifications", map[string]bool{"access_request": false}, nil, 204)
	send("Not this kind")
	if n := waiting(); n != 0 {
		t.Fatalf("queued for a kind switched off: %d", n)
	}
	me.must("PUT", "/api/v1/me/notifications", map[string]bool{"access_request": true}, nil, 204)

	// retry: waits, tries again later
	send("[retry] Later")
	deliver()
	waitFor(t, "a try", func() bool {
		var attempts int
		_ = e.app.DB.QueryRow(ctx, `SELECT attempts FROM sdk_notify_outbox WHERE user_id=$1`, pia.ID).Scan(&attempts)
		return attempts >= 1
	})
	var later bool
	if err := e.app.DB.QueryRow(ctx, `SELECT next_at > now() + interval '30 seconds' FROM sdk_notify_outbox WHERE user_id=$1`, pia.ID).Scan(&later); err != nil || !later {
		t.Fatalf("a retry waits: %v %v", later, err)
	}
	// switched off by the person: what waits is dropped
	me.must("PUT", "/api/v1/me/notify-channels/example.hello/log", map[string]bool{"enabled": false}, nil, 204)
	if n := waiting(); n != 0 {
		t.Fatalf("still waiting after switching off: %d", n)
	}

	// not reachable: switched off for the person, who is told in the wiki
	me.must("PUT", "/api/v1/me/notify-channels/example.hello/log", map[string]bool{"enabled": true}, nil, 204)
	send("[unreachable] Hello")
	waitFor(t, "the channel switched off", func() bool { deliver(); return !list().Enabled })
	if c := list(); c.OffReason != "no account at the example service" {
		t.Fatalf("reason: %+v", c)
	}
	var told int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id=$1 AND kind='notify_channel_off'`, pia.ID).Scan(&told); err != nil || told != 1 {
		t.Fatalf("the person was told: %d %v", told, err)
	}
	if n := waiting(); n != 0 {
		t.Fatalf("waiting after the channel went off: %d", n)
	}

	// a key never switches a channel
	var key struct {
		Token string `json:"token"`
	}
	me.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "k", "permissions": 3}, &key, 201)
	kc := e.client()
	kc.token, kc.csrf = key.Token, false
	if code := kc.do("PUT", "/api/v1/me/notify-channels/example.hello/log", map[string]bool{"enabled": true}, nil); code != 403 {
		t.Fatalf("a key switched a channel: %d", code)
	}
}
