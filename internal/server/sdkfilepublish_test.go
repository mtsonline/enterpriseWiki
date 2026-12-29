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

// TestSDKFilesMediaSource: a file the example plugin publishes to the site
// is copied into the files of the site and listed in its media library as
// a place of the plugin, named by the plugin's label, and downloaded from
// there; only places the plugin names for the reader are shown (a secret
// greeting never). A new content is not shown until the job copied it,
// then the new one; taken back or deleted, the place goes. A place of a
// publication of another site is never shown here, and a plugin that is
// not running shows nothing.
func TestSDKFilesMediaSource(t *testing.T) {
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"files.read", "files.write"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	const plugin = "example.hello"
	put := func(name, text string) {
		t.Helper()
		admin.must("PUT", "/api/v1/x/"+plugin+"/files/"+name, map[string]any{"text": text}, nil, 200)
	}
	put("morning", "Good morning")
	put("secret-plan", "nobody sees this")
	admin.must("POST", "/api/v1/x/"+plugin+"/files/morning/publish", nil, nil, 204)
	admin.must("POST", "/api/v1/x/"+plugin+"/files/secret-plan/publish", nil, nil, 204)
	admin.must("POST", "/api/v1/x/"+plugin+"/files/nothing/publish", nil, nil, 404)

	type place struct {
		Kind       string            `json:"kind"`
		Ref        string            `json:"ref"`
		Title      string            `json:"title"`
		File       string            `json:"file"`
		LabelNames map[string]string `json:"label_names"`
	}
	type file struct {
		Hash   string  `json:"hash"`
		Places []place `json:"places"`
	}
	list := func() []place {
		t.Helper()
		var page struct {
			Files []file `json:"files"`
		}
		admin.must("GET", "/api/v1/media/files?source="+plugin, nil, &page, 200)
		var out []place
		for _, f := range page.Files {
			out = append(out, f.Places...)
		}
		return out
	}
	got := list()
	if len(got) != 1 || got[0].Kind != plugin || got[0].Title != "Greeting morning" || got[0].LabelNames["en"] != "Greetings (example plugin)" ||
		!strings.HasPrefix(got[0].Ref, "sdk:") {
		t.Fatalf("published places: %+v", got)
	}
	code, body, _ := admin.fetch(t, got[0].File)
	if code != 200 || string(body) != "Good morning" {
		t.Fatalf("download: %d %q", code, body)
	}
	secretID := 0
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM sdk_file_publications WHERE path = 'greetings/secret-plan.txt'`).Scan(&secretID); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := admin.fetch(t, fmt.Sprintf("/api/v1/published-files/%d", secretID)); code != 404 {
		t.Fatalf("download of a place the plugin does not name: %d", code)
	}
	var sources struct {
		Sources []struct {
			ID         string            `json:"id"`
			LabelNames map[string]string `json:"label_names"`
		} `json:"sources"`
	}
	admin.must("GET", "/api/v1/media/sources", nil, &sources, 200)
	found := false
	for _, s := range sources.Sources {
		found = found || s.ID == plugin && s.LabelNames["de"] == "Grüße (Beispiel-Plugin)"
	}
	if !found {
		t.Fatalf("sources: %+v", sources)
	}
	guest := e.client()
	guest.must("GET", "/api/v1/media/sources", nil, nil, 401)
	if code, _, _ := guest.fetch(t, got[0].File); code != 404 {
		t.Fatalf("download by a guest: %d", code)
	}

	// a publication of another site never shows here
	var mine struct {
		ID   int64
		Hash string
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT id, hash FROM sdk_file_publications WHERE path = 'greetings/morning.txt'`).Scan(&mine.ID, &mine.Hash); err != nil {
		t.Fatal(err)
	}
	var other int64
	if err := e.app.DB.QueryRow(ctx, `INSERT INTO sdk_file_publications(plugin_id, path, site, hash, pending) VALUES ($1, 'greetings/morning.txt', 'elsewhere', $2, false) RETURNING id`,
		plugin, mine.Hash).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO file_refs(hash, plugin, plugin_ref) VALUES ($1, $2, $3)`, mine.Hash, plugin, fmt.Sprintf("sdk:%d", other)); err != nil {
		t.Fatal(err)
	}
	if got := list(); len(got) != 1 || got[0].Ref != fmt.Sprintf("sdk:%d", mine.ID) {
		t.Fatalf("a place of another site: %+v", got)
	}
	if code, _, _ := admin.fetch(t, fmt.Sprintf("/api/v1/published-files/%d", other)); code != 404 {
		t.Fatalf("download of another site's publication: %d", code)
	}

	// a new content: not shown until it is copied, then the new one
	put("morning", "Good morning, all")
	if got := list(); len(got) != 0 {
		t.Fatalf("the old content is still shown: %+v", got)
	}
	if err := e.app.Workers.RunOnce(ctx, "sdk.files.publish"); err != nil {
		t.Fatal(err)
	}
	got = list()
	if len(got) != 1 {
		t.Fatalf("after the copy: %+v", got)
	}
	if code, body, _ := admin.fetch(t, got[0].File); code != 200 || string(body) != "Good morning, all" {
		t.Fatalf("download of the new content: %d %q", code, body)
	}

	// taken back: the place goes with it
	var res struct {
		Unpublished bool `json:"unpublished"`
	}
	admin.must("DELETE", "/api/v1/x/"+plugin+"/files/morning/publish", nil, &res, 200)
	if !res.Unpublished || len(list()) != 0 {
		t.Fatalf("taken back: %+v", res)
	}
	var kept int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM file_refs WHERE plugin = $1 AND plugin_ref = $2`, plugin, fmt.Sprintf("sdk:%d", mine.ID)).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("the place of a publication taken back stayed: %d %v", kept, err)
	}
	admin.must("DELETE", "/api/v1/x/"+plugin+"/files/morning/publish", nil, &res, 200)
	if res.Unpublished {
		t.Fatal("taken back twice")
	}

	// deleted: the publication goes, the job removes the place
	put("evening", "Good evening")
	admin.must("POST", "/api/v1/x/"+plugin+"/files/evening/publish", nil, nil, 204)
	if len(list()) != 1 {
		t.Fatal("the evening greeting is not listed")
	}
	admin.must("DELETE", "/api/v1/x/"+plugin+"/files/evening", nil, nil, 204)
	if len(list()) != 0 {
		t.Fatal("a deleted file is still listed")
	}
	if err := e.app.Workers.RunOnce(ctx, "sdk.files.publish"); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM file_refs WHERE plugin = $1 AND plugin_ref <> $2`, plugin, fmt.Sprintf("sdk:%d", secretID)).Scan(&left); err != nil || left != 0 {
		t.Fatalf("places of gone publications: %d %v", left, err)
	}

	// a plugin that does not run shows nothing
	put("noon", "Good noon")
	admin.must("POST", "/api/v1/x/"+plugin+"/files/noon/publish", nil, nil, 204)
	e.app.Instance.SDK.Stop()
	if got := list(); len(got) != 0 {
		t.Fatalf("places of a plugin that is not running: %+v", got)
	}
}
