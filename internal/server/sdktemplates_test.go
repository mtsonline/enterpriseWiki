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

// TestSDKTemplates: a template of an SDK plugin (example.hello.project)
// makes categories and elements below the chosen category from the
// answers to its questions, with the rights of the person, all at once or
// nothing: a refusal of a content policy or missing rights create nothing
// at all (blocks: TestCheckTreeBlocks).
func TestSDKTemplates(t *testing.T) {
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"content.inspect"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)

	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Projects"}}, &c, 201)
	base := fmt.Sprintf("/api/v1/categories/%d/extension-templates", c.ID)
	var list struct {
		Templates []struct {
			ID          string            `json:"id"`
			Labels      map[string]string `json:"labels"`
			PluginNames map[string]string `json:"plugin_names"`
		} `json:"templates"`
	}
	admin.must("GET", base, nil, &list, 200)
	if len(list.Templates) != 1 || list.Templates[0].ID != "example.hello.project" || list.Templates[0].Labels["de"] != "Projekt (Beispiel-Plugin)" || list.Templates[0].PluginNames["en"] == "" {
		t.Fatalf("templates: %+v", list.Templates)
	}
	var q struct {
		Params []struct {
			Name     string `json:"name"`
			Type     string `json:"type"`
			Required bool   `json:"required"`
		} `json:"params"`
	}
	admin.must("GET", base+"/example.hello.project/questions", nil, &q, 200)
	if len(q.Params) != 2 || q.Params[0].Name != "name" || q.Params[0].Type != "text" || !q.Params[0].Required || q.Params[1].Name != "minutes" || q.Params[1].Type != "bool" {
		t.Fatalf("questions: %+v", q.Params)
	}
	count := func() (cats, els int) {
		t.Helper()
		if err := e.app.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM categories WHERE path <@ (SELECT path FROM categories WHERE id=$1) AND id<>$1),
			(SELECT count(*) FROM elements el JOIN categories k ON k.id=el.category_id WHERE k.path <@ (SELECT path FROM categories WHERE id=$1))`, c.ID).Scan(&cats, &els); err != nil {
			t.Fatal(err)
		}
		return
	}
	use := func(answers map[string]string, want int) map[string][]int64 {
		t.Helper()
		var res map[string][]int64
		admin.must("POST", base+"/example.hello.project", map[string]any{"answers": answers}, &res, want)
		return res
	}

	// answers that do not fit the questions, an unknown template
	use(map[string]string{}, 400)
	use(map[string]string{"name": "Apollo", "other": "x"}, 400)
	admin.must("POST", base+"/example.none.x", map[string]any{"answers": map[string]string{}}, nil, 404)

	// a project with minutes: two categories, two pages, in place
	res := use(map[string]string{"name": "Apollo", "minutes": "true"}, 201)
	if len(res["categories"]) != 2 || len(res["elements"]) != 2 {
		t.Fatalf("created: %+v", res)
	}
	var proj, minutes, overview, kickoff int64
	proj, minutes, overview, kickoff = res["categories"][0], res["categories"][1], res["elements"][0], res["elements"][1]
	var projParent, minutesParent, overviewCat, kickoffCat int64
	if err := e.app.DB.QueryRow(ctx, `SELECT (SELECT parent_id FROM categories WHERE id=$1), (SELECT parent_id FROM categories WHERE id=$2),
		(SELECT category_id FROM elements WHERE id=$3), (SELECT category_id FROM elements WHERE id=$4)`, proj, minutes, overview, kickoff).Scan(&projParent, &minutesParent, &overviewCat, &kickoffCat); err != nil {
		t.Fatal(err)
	}
	if projParent != c.ID || minutesParent != proj || overviewCat != proj || kickoffCat != minutes {
		t.Fatalf("places: %d %d %d %d", projParent, minutesParent, overviewCat, kickoffCat)
	}
	var page struct {
		Title string `json:"title"`
		HTML  string `json:"html"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", overview), nil, &page, 200)
	if page.Title != "Overview" || !strings.Contains(page.HTML, `<p class="example-hello">Hello, <strong>the team</strong>!</p>`) {
		t.Fatalf("the overview: %+v", page)
	}
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='content.tree' AND entity_id=$1`, c.ID).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != 1 {
		t.Fatalf("audit entries: %d", audited)
	}

	// nothing at all: a content policy refuses the overview (its text names
	// the project), after the categories were checked
	cats, els := count()
	expectedRefusal := map[string]string{"name": "Plan top secret"}
	admin.must("POST", base+"/example.hello.project", map[string]any{"answers": expectedRefusal}, nil, 422)
	if c2, e2 := count(); c2 != cats || e2 != els {
		t.Fatalf("created although refused: %d/%d categories, %d/%d elements", c2, cats, e2, els)
	}

	// without the right to create there: the list and the use are refused
	var member struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "reader", "password": "Pw-reader-Passw0rd!xy"}, &member, 201)
	var ro cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Read only"}, "rules": []map[string]any{
		{"subject_type": "user", "subject_id": member.ID, "permissions": 1},
	}}, &ro, 201)
	roBase := fmt.Sprintf("/api/v1/categories/%d/extension-templates", ro.ID)
	reader := e.client()
	reader.login("reader", "Pw-reader-Passw0rd!xy")
	if code := reader.do("GET", roBase, nil, nil); code != 403 {
		t.Fatalf("list without the right: %d", code)
	}
	if code := reader.do("POST", roBase+"/example.hello.project", map[string]any{"answers": map[string]string{"name": "Mine"}}, nil); code != 403 {
		t.Fatalf("use without the right: %d", code)
	}
	var below int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM categories WHERE parent_id=$1`, ro.ID).Scan(&below); err != nil {
		t.Fatal(err)
	}
	if below != 0 {
		t.Fatalf("created without the right: %d", below)
	}
}
