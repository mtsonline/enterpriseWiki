package server_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKPrivacy: an SDK plugin that keeps personal data declares it
// (personal_data, serves: Privacy); the wiki lists the kind in the
// register and in the overview of every person, without a made-up number,
// and puts the plugin's part into the copy of a person's data, only that
// person's (plan "Datenschutz-Übersicht", step 4). The plugin runs as a
// real process (sdk/examples/hello).
func TestSDKPrivacy(t *testing.T) {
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
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "pia", "password": "Pw-pia-Passw0rd!xy", "roles": []int64{}}, nil, 201)
	pia := e.client()
	pia.login("pia", "Pw-pia-Passw0rd!xy")

	type kind struct {
		Key     string `json:"key"`
		Plugin  string `json:"plugin"`
		SDK     bool   `json:"sdk"`
		Entries *int64 `json:"entries"`
		Texts   struct {
			Name, What, Basis string
		} `json:"texts"`
	}
	find := func(list []kind) *kind {
		for i := range list {
			if list[i].Key == "example.hello.note" {
				return &list[i]
			}
		}
		return nil
	}
	var reg struct {
		Kinds []kind `json:"kinds"`
	}
	admin.must("GET", "/api/v1/admin/privacy?lang=de", nil, &reg, 200)
	if k := find(reg.Kinds); k == nil || k.Plugin != "example.hello" || !k.SDK || k.Texts.Name != "Die Notiz des Beispiel-Plugins" || k.Texts.Basis == "" {
		t.Fatalf("the kind of the plugin in the register: %+v", k)
	}
	var mine struct {
		Kinds []kind `json:"kinds"`
	}
	pia.must("GET", "/api/v1/me/privacy", nil, &mine, 200)
	if k := find(mine.Kinds); k == nil || k.Entries != nil {
		t.Fatalf("the kind of the plugin for a person, without a number: %+v", k)
	}

	// the administrator writes the note: in the administrator's copy, not in pia's
	admin.must("PUT", "/api/v1/x/example.hello/note", map[string]any{"text": "Ring the supplier."}, nil, 200)
	copyOf := func(c *client) (map[string][]byte, []map[string]any) {
		var x struct {
			ID int64 `json:"id"`
		}
		c.must("POST", "/api/v1/me/privacy/exports", nil, &x, 202)
		if err := e.app.RunPrivacyExports(ctx); err != nil {
			t.Fatal(err)
		}
		req, _ := http.NewRequest("GET", fmt.Sprintf("%s/api/v1/me/privacy/exports/%d/file", e.srv.URL, x.ID), nil)
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("download: %d", res.StatusCode)
		}
		zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		files := map[string][]byte{}
		for _, f := range zr.File {
			rc, _ := f.Open()
			files[f.Name], _ = io.ReadAll(rc)
			_ = rc.Close()
		}
		var index struct {
			Plugins []map[string]any `json:"plugins"`
		}
		if err := json.Unmarshal(files["index.json"], &index); err != nil {
			t.Fatal(err)
		}
		return files, index.Plugins
	}
	files, plugins := copyOf(admin)
	var note map[string]any
	if err := json.Unmarshal(files["plugins/example.hello/note.json"], &note); err != nil || note["note"] != "Ring the supplier." {
		t.Fatalf("the administrator's note in the copy: %v %v (%v)", note, err, plugins)
	}
	if len(plugins) != 1 || plugins[0]["plugin"] != "example.hello" || plugins[0]["error"] != nil {
		t.Fatalf("the plugin in the overview of the copy: %v", plugins)
	}
	files, plugins = copyOf(pia)
	if _, ok := files["plugins/example.hello/note.json"]; ok {
		t.Fatal("pia's copy holds the administrator's note")
	}
	if len(plugins) != 1 || plugins[0]["error"] != nil {
		t.Fatalf("an empty part is no error: %v", plugins)
	}

	// the guided erasure: a second administrator writes the note and is
	// erased; the plugin forgets the note in the job after the erasure
	var roles []struct {
		ID      int64 `json:"id"`
		IsAdmin bool  `json:"is_admin"`
	}
	admin.must("GET", "/api/v1/roles", nil, &roles, 200)
	var adminRole int64
	for _, r := range roles {
		if r.IsAdmin {
			adminRole = r.ID
		}
	}
	var ada struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ada", "password": "Pw-ada-Passw0rd!xy", "roles": []int64{adminRole}}, &ada, 201)
	adaC := e.client()
	adaC.login("ada", "Pw-ada-Passw0rd!xy")
	adaC.must("PUT", "/api/v1/x/example.hello/note", map[string]any{"text": "Note of ada."}, nil, 200)
	var preview struct {
		Plugins []string `json:"plugins"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/privacy/erase/%d/preview", ada.ID), nil, &preview, 200)
	if len(preview.Plugins) != 1 || preview.Plugins[0] != "example.hello" {
		t.Fatalf("the plugin in the preview: %v", preview.Plugins)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/admin/privacy/erase/%d", ada.ID), map[string]any{"reason": "Left the company."}, nil, 200)
	type state struct {
		Plugin string `json:"plugin"`
		User   int64  `json:"user"`
		State  string `json:"state"`
		Erased *int64 `json:"erased"`
	}
	var list struct {
		Plugins []state `json:"plugins"`
	}
	if err := e.app.RunPrivacyErasePlugins(ctx); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", "/api/v1/admin/privacy/erase-plugins", nil, &list, 200)
	if len(list.Plugins) != 1 || list.Plugins[0].Plugin != "example.hello" || list.Plugins[0].User != ada.ID || list.Plugins[0].State != "done" ||
		list.Plugins[0].Erased == nil || *list.Plugins[0].Erased != 1 {
		t.Fatalf("the plugin erased its part: %+v", list.Plugins)
	}
	var kept int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM privacy_erase_plugins WHERE user_id = $1 AND (handle <> '' OR email <> '')`, ada.ID).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("handle and e-mail emptied after the plugin confirmed: %d %v", kept, err)
	}
}
