package server_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKDeleteData (plan P5d, part 3b): removing a plugin keeps its data;
// the administration lists what it left behind and deletes it after a
// backup (database, files, settings), only for a plugin that is not
// installed, with the plugin id typed again, and only instance
// administrators.
func TestSDKDeleteData(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.Plugins.SDKUnsigned = true })
	admin := e.client()
	admin.login("admin", adminPW)
	e.app.Instance.StartSDKPlugins()
	const base = "/api/v1/admin/plugins/sdk"
	code, v := admin.upload2(t, base+"/packages", "package", helloPackageWith(t, "1.0.0", "1.0.0", true, true))
	if code != 201 {
		t.Fatalf("submit: %d %v", code, v)
	}
	id := int64(v["id"].(float64))
	admin.must("POST", fmt.Sprintf("%s/packages/%d/install", base, id), map[string]any{"data_change": true}, nil, 200)
	// installing made the plugin's own account
	var account int64
	if err := e.app.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE kind = 'plugin' AND subject = 'example.hello' AND disabled`).Scan(&account); err != nil {
		t.Fatalf("the plugin's account: %v", err)
	}
	storage := e.app.Config.Get().Storage.Path
	file := filepath.Join(storage, "sdk-plugins", "example.hello", "keep.txt")
	if err := os.WriteFile(file, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Config.Update(func(c *config.Config) error {
		if c.Settings == nil {
			c.Settings = map[string]map[string]any{}
		}
		c.Settings["example.hello"] = map[string]any{"greeting": "Hi"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	del := func(c *client, plugin string, body map[string]any) int {
		return c.do("POST", base+"/"+plugin+"/data/delete", body, nil)
	}
	// installed: refused
	if code := del(admin, "example.hello", map[string]any{"confirm": "example.hello"}); code != 409 {
		t.Fatalf("data of an installed plugin: %d", code)
	}
	admin.must("POST", fmt.Sprintf("%s/packages/%d/remove", base, id), map[string]any{}, nil, 200)
	type left struct {
		PluginID string `json:"plugin_id"`
		Database bool   `json:"database"`
		Files    bool   `json:"files"`
		Settings bool   `json:"settings"`
		Account  bool   `json:"account"`
	}
	leftovers := func() []left {
		var l []left
		admin.must("GET", base+"/leftovers", nil, &l, 200)
		return l
	}
	if l := leftovers(); len(l) != 1 || l[0].PluginID != "example.hello" || !l[0].Database || !l[0].Files || !l[0].Settings || !l[0].Account {
		t.Fatalf("left behind: %+v", l)
	}
	// only instance administrators, the id typed again
	other := csUser(t, e, admin, "datadeleter", "core.plugins.manage")
	if code := del(other, "example.hello", map[string]any{"confirm": "example.hello"}); code != 403 {
		t.Fatalf("not an instance administrator: %d", code)
	}
	if code := del(admin, "example.hello", map[string]any{"confirm": "example.other"}); code != 400 {
		t.Fatalf("wrong confirmation: %d", code)
	}
	if code := del(admin, "Bad ID", map[string]any{"confirm": "Bad ID"}); code != 400 && code != 404 {
		t.Fatalf("not a plugin id: %d", code)
	}
	var res struct {
		Backup []string `json:"backup"`
	}
	_, hasDump := exec.LookPath("pg_dump")
	if hasDump != nil {
		// without pg_dump: only with the administrator's own backup
		if code := del(admin, "example.hello", map[string]any{"confirm": "example.hello"}); code != 409 {
			t.Fatalf("without pg_dump and without an own backup: %d", code)
		}
		admin.must("POST", base+"/example.hello/data/delete", map[string]any{"confirm": "example.hello", "own_backup": true}, &res, 200)
	} else {
		admin.must("POST", base+"/example.hello/data/delete", map[string]any{"confirm": "example.hello"}, &res, 200)
	}
	// the backup: the files (and the database with pg_dump)
	tars, db, settings := 0, 0, 0
	for _, f := range res.Backup {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("backup file %s: %v", f, err)
		}
		switch {
		case strings.HasSuffix(f, ".tar"):
			tars++
		case filepath.Base(f) == "settings.json":
			if !strings.Contains(string(b), `"greeting": "Hi"`) {
				t.Fatalf("backup of the settings: %s", b)
			}
			settings++
		default:
			db++
		}
	}
	if tars == 0 || settings != 1 || (hasDump == nil && db == 0) {
		t.Fatalf("backup: %v", res.Backup)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("the plugin's files are still there: %v", err)
	}
	if _, ok := e.app.Config.Get().Settings["example.hello"]; ok {
		t.Fatal("the plugin's settings are still there")
	}
	if l := leftovers(); len(l) != 0 {
		t.Fatalf("left behind after deleting: %+v", l)
	}
	var accounts int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE kind = 'plugin' AND subject = 'example.hello'`).Scan(&accounts); err != nil || accounts != 0 {
		t.Fatalf("the plugin's account after deleting its data: %d %v", accounts, err)
	}
	// installed again, it starts afresh
	code, v = admin.upload2(t, base+"/packages", "package", helloPackageWith(t, "1.0.0", "1.0.0", true, true))
	if code != 201 {
		t.Fatalf("submit again: %d %v", code, v)
	}
	admin.must("POST", fmt.Sprintf("%s/packages/%d/install", base, int64(v["id"].(float64))), map[string]any{"data_change": true}, nil, 200)
}
