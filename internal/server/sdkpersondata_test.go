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

// TestSDKPersonData: an SDK plugin keeps its own data about a person in
// the wiki (person_data; plan-sdk-daten-verbindungen.md, part 1b). It
// reaches only the data of the person of the call, the value is checked
// against the schema of its key and written optimistically; the wiki
// counts, copies and erases it with the person. The plugin runs as a real
// process (sdk/examples/hello).
func TestSDKPersonData(t *testing.T) {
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
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "pia", "password": "Pw-pia-Passw0rd!xy", "roles": []int64{}}, &pia, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bert", "password": "Pw-bert-Passw0rd!xy", "roles": []int64{}}, nil, 201)
	piaC, bertC := e.client(), e.client()
	piaC.login("pia", "Pw-pia-Passw0rd!xy")
	bertC.login("bert", "Pw-bert-Passw0rd!xy")

	type greeting struct {
		Hello   string `json:"hello"`
		Version int64  `json:"name_version"`
	}
	greet := func(c *client) greeting {
		var g greeting
		c.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
		return g
	}
	if g := greet(piaC); g.Hello != "pia" || g.Version != 0 {
		t.Fatalf("no name yet: %+v", g)
	}
	// created, read back, changed with the version read
	var set struct {
		Version int64 `json:"version"`
	}
	piaC.must("PUT", "/api/v1/x/example.hello/greeting/name", map[string]any{"name": "Pia P."}, &set, 200)
	if g := greet(piaC); g.Hello != "Pia P." || g.Version != set.Version || set.Version != 1 {
		t.Fatalf("the name kept: %+v %d", g, set.Version)
	}
	// a second create and an old version are conflicts
	if st, _ := piaC.send("PUT", "/api/v1/x/example.hello/greeting/name", map[string]any{"name": "Again"}); st != 409 {
		t.Fatalf("created twice: %d", st)
	}
	piaC.must("PUT", "/api/v1/x/example.hello/greeting/name", map[string]any{"name": "Pia", "base_version": 1}, &set, 200)
	if st, _ := piaC.send("PUT", "/api/v1/x/example.hello/greeting/name", map[string]any{"name": "Late", "base_version": 1}); st != 409 || greet(piaC).Hello != "Pia" {
		t.Fatalf("an old version: %d", st)
	}
	// the schema of the key holds (40 characters; the action takes 100)
	if st, _ := piaC.send("PUT", "/api/v1/x/example.hello/greeting/name", map[string]any{"name": strings.Repeat("x", 41), "base_version": 2}); st != 400 {
		t.Fatalf("a value against the schema: %d", st)
	}
	// another person has nothing of pia's
	if g := greet(bertC); g.Hello != "bert" || g.Version != 0 {
		t.Fatalf("bert sees pia's data: %+v", g)
	}

	// the wiki counts, copies and erases the value with the person
	var mine struct {
		Kinds []struct {
			Key     string `json:"key"`
			Entries *int64 `json:"entries"`
		} `json:"kinds"`
	}
	piaC.must("GET", "/api/v1/me/privacy", nil, &mine, 200)
	counted := false
	for _, k := range mine.Kinds {
		if k.Key == "core.plugin_data" && k.Entries != nil && *k.Entries == 1 {
			counted = true
		}
	}
	if !counted {
		t.Fatalf("the value counted: %+v", mine.Kinds)
	}
	var ex struct {
		ID int64 `json:"id"`
	}
	piaC.must("POST", "/api/v1/me/privacy/exports", nil, &ex, 202)
	if err := e.app.RunPrivacyExports(ctx); err != nil {
		t.Fatal(err)
	}
	if b := fetchCopy(t, piaC, ex.ID)["core.plugin_data.json"]; !strings.Contains(string(b), `"greeting"`) || !strings.Contains(string(b), "Pia") {
		t.Fatalf("the value in the copy: %s", b)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/admin/privacy/erase/%d", pia.ID), map[string]any{"reason": "Left the organisation."}, nil, 200)
	var left int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_person_data WHERE user_id = $1`, pia.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("the value after the erasure: %d %v", left, err)
	}
}
