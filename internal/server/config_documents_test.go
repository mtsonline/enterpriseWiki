package server_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// settingsDocs returns the stored settings documents as text, by scope.
func settingsDocs(t *testing.T, e *env) map[string]string {
	t.Helper()
	rows, err := e.app.Instance.Shared.Query(context.Background(), `SELECT scope, doc::text FROM config_documents`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var scope, doc string
		if err := rows.Scan(&scope, &doc); err != nil {
			t.Fatal(err)
		}
		out[scope] = doc
	}
	return out
}

// fixInFile sets a value in config.yaml (as an operator would) and reloads.
func fixInFile(t *testing.T, e *env, section, key string, v any) {
	t.Helper()
	raw, err := os.ReadFile(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	sec, _ := doc[section].(map[string]any)
	if sec == nil {
		sec = map[string]any{}
	}
	sec[key] = v
	doc[section] = sec
	if err := config.WriteDocument(e.cfg, doc); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Config.Reload(); err != nil {
		t.Fatal(err)
	}
}

type settingsAnswer struct {
	Config config.Config `json:"config"`
	Locked []string      `json:"locked"`
}

// TestSettingsInDatabase: settings changed in the interface are stored in
// the database, not in config.yaml; a value in config.yaml is fixed (shown
// as locked, changes refused, other changes still saved).
func TestSettingsInDatabase(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var s settingsAnswer
	admin.must("GET", "/api/v1/admin/settings", nil, &s, 200)
	for _, k := range []string{"database", "secrets", "mode"} {
		if !slices.Contains(s.Locked, k) {
			t.Errorf("%s not shown as locked: %v", k, s.Locked)
		}
	}
	before, err := os.ReadFile(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	ui := s.Config.UI
	ui.SiteName = "Wiki in the database"
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"ui": ui}, nil, 200)
	after, _ := os.ReadFile(e.cfg)
	if string(after) != string(before) {
		t.Error("a change in the interface wrote config.yaml")
	}
	stored := false
	for _, d := range settingsDocs(t, e) {
		stored = stored || strings.Contains(d, "Wiki in the database")
	}
	if !stored {
		t.Fatal("the change is not stored in the database")
	}

	// the file fixes the name: shown locked and effective
	fixInFile(t, e, "ui", "site_name", "Fixed by the file")
	admin.must("GET", "/api/v1/admin/settings", nil, &s, 200)
	if !slices.Contains(s.Locked, "ui.site_name") || s.Config.UI.SiteName != "Fixed by the file" {
		t.Fatalf("locked %v, name %q", s.Locked, s.Config.UI.SiteName)
	}
	ui = s.Config.UI
	ui.SiteName = "Changed anyway"
	if got := admin.do("PUT", "/api/v1/admin/settings", map[string]any{"ui": ui}, nil); got != 400 {
		t.Fatalf("change of a fixed value: status %d, want 400", got)
	}
	// other settings of the same section can still be changed
	ui.SiteName = "Fixed by the file"
	ui.ChoiceCheckboxes = 12
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"ui": ui}, &s, 200)
	if s.Config.UI.ChoiceCheckboxes != 12 || s.Config.UI.SiteName != "Fixed by the file" {
		t.Fatalf("after the save: %d %q", s.Config.UI.ChoiceCheckboxes, s.Config.UI.SiteName)
	}
	// the fixed value is not copied into the database (removing it from
	// the file gives the value of the interface back)
	for scope, d := range settingsDocs(t, e) {
		if strings.Contains(d, "Fixed by the file") {
			t.Errorf("%s: the value of the file was stored in the database", scope)
		}
	}
}

// TestSettingsSecretsSealed: secrets of the settings are stored sealed by
// the vault, bound to their place; a rewrap seals values stored before.
func TestSettingsSecretsSealed(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.Secrets.Mode = "pq" })
	admin := e.client()
	admin.login("admin", adminPW)
	e.setPluginSettings(t, "auth.oidc", map[string]any{"client_id": "wiki", "client_secret": "s3cret-value"})
	docs := settingsDocs(t, e)
	scope := ""
	for k, d := range docs {
		if strings.Contains(d, "s3cret-value") {
			t.Fatalf("%s: the secret is stored in plain text", k)
		}
		if strings.Contains(d, `"client_id": "wiki"`) {
			scope = k
		}
	}
	if scope == "" {
		t.Fatalf("settings not stored: %v", docs)
	}
	if got := e.app.Config.Raw().Settings["auth.oidc"]["client_secret"]; got != "s3cret-value" {
		t.Fatalf("effective secret %v", got)
	}

	// a value stored in plain text (before the vault was switched on) is
	// still read, counted as plain and sealed by the rewrap
	ctx := context.Background()
	if _, err := e.app.Instance.Shared.Exec(ctx, `UPDATE config_documents SET doc=jsonb_set(doc, '{plugin_settings,auth.oidc,client_secret}', '"older-plain"') WHERE scope=$1`, scope); err != nil {
		t.Fatal(err)
	}
	var st struct {
		Values struct{ Plain int } `json:"values"`
	}
	admin.must("GET", "/api/v1/admin/secrets", nil, &st, 200)
	if st.Values.Plain == 0 {
		t.Fatal("the plain secret of the settings is not counted")
	}
	var rw struct{ Changed int }
	admin.must("POST", "/api/v1/admin/secrets/rewrap", nil, &rw, 200)
	if rw.Changed == 0 || strings.Contains(settingsDocs(t, e)[scope], "older-plain") {
		t.Fatalf("rewrap left the secret plain (changed %d)", rw.Changed)
	}
	// the rewrap gave the document a new version: the store notices it
	if !e.app.Config.Changed() {
		t.Fatal("the new version of the document was not noticed")
	}
	if err := e.app.Config.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := e.app.Config.Raw().Settings["auth.oidc"]["client_secret"]; got != "older-plain" {
		t.Fatalf("after the rewrap: %v", got)
	}

	// a sealed value moved to another place cannot be opened
	if _, err := e.app.Instance.Shared.Exec(ctx, `UPDATE config_documents SET doc=jsonb_set(doc, '{plugin_settings,auth.oidc,other_secret}', doc->'plugin_settings'->'auth.oidc'->'client_secret') WHERE scope=$1`, scope); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Instance.Shared.Exec(ctx, `UPDATE config_documents SET version=version+1 WHERE scope=$1`, scope); err != nil {
		t.Fatal(err)
	}
	if e.app.Config.Changed() {
		t.Fatal("a document with a moved secret was read")
	}
	_ = e.app.Config.Reload()
	if got := e.app.Config.Raw().Settings["auth.oidc"]["other_secret"]; got == "older-plain" {
		t.Fatal("a sealed value opened at another place")
	}
}

type transferAnswer struct {
	Changes []struct {
		Key string `json:"key"`
		Old any    `json:"old"`
		New any    `json:"new"`
	} `json:"changes"`
	Locked  []string `json:"locked"`
	Skipped []string `json:"skipped"`
	Applied bool     `json:"applied"`
}

func (a transferAnswer) change(key string) (old, new any, ok bool) {
	for _, c := range a.Changes {
		if c.Key == key {
			return c.Old, c.New, true
		}
	}
	return nil, nil, false
}

// TestSettingsExportImport: the settings page is carried by a settings file:
// secrets only as placeholders, a preview before the change, the checks of
// the settings page, values fixed by config.yaml and other sections left out.
func TestSettingsExportImport(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	if err := e.app.Config.Update(func(c *config.Config) error {
		c.UI.SiteName = "Exported Wiki"
		c.Mail.SMTP = config.SMTP{Host: "smtp.example.com", Port: 587, Security: "starttls", Username: "wiki", Password: "smtp-pass-1"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var ex struct{ File, Name string }
	admin.must("GET", "/api/v1/admin/settings/export", nil, &ex, 200)
	if !strings.Contains(ex.File, "kind: settings") || !strings.Contains(ex.File, "Exported Wiki") || !strings.Contains(ex.File, "smtp.example.com") {
		t.Fatalf("export:\n%s", ex.File)
	}
	if strings.Contains(ex.File, "smtp-pass-1") || strings.Contains(ex.File, "database") {
		t.Fatalf("the export holds a secret or the start:\n%s", ex.File)
	}

	// a preview changes nothing; the import restores the exported name and
	// keeps the stored password (the file has only the placeholder)
	if err := e.app.Config.Update(func(c *config.Config) error { c.UI.SiteName = "Renamed"; return nil }); err != nil {
		t.Fatal(err)
	}
	var ans transferAnswer
	admin.must("POST", "/api/v1/admin/settings/import", map[string]any{"file": ex.File}, &ans, 200)
	if o, n, ok := ans.change("ui.site_name"); !ok || o != "Renamed" || n != "Exported Wiki" || ans.Applied {
		t.Fatalf("preview %+v", ans)
	}
	if _, _, ok := ans.change("mail.smtp.password"); ok {
		t.Error("a kept secret is shown as a change")
	}
	if e.app.Config.Raw().UI.SiteName != "Renamed" {
		t.Fatal("the preview changed the settings")
	}
	admin.must("POST", "/api/v1/admin/settings/import", map[string]any{"file": ex.File, "apply": true}, &ans, 200)
	if raw := e.app.Config.Raw(); !ans.Applied || raw.UI.SiteName != "Exported Wiki" || raw.Mail.SMTP.Password != "smtp-pass-1" {
		t.Fatalf("after the import: %v %q, password kept %v", ans.Applied, raw.UI.SiteName, raw.Mail.SMTP.Password == "smtp-pass-1")
	}

	// the stored password never goes to another server: a file that moves
	// the mail server with the placeholder is refused, nothing changes
	moved := strings.Replace(ex.File, "smtp.example.com", "smtp.attacker.example.com", 1)
	if got := admin.do("POST", "/api/v1/admin/settings/import", map[string]any{"file": moved, "apply": true}, nil); got != 400 {
		t.Fatalf("moved mail server with the stored password: status %d", got)
	}
	if e.app.Config.Raw().Mail.SMTP.Host != "smtp.example.com" {
		t.Fatal("the refused import changed the settings")
	}
	// a new secret is shown as new, never with its value
	withPW := strings.Replace(ex.File, "'********'", "new-pass-2", 1)
	withPW = strings.Replace(withPW, `"********"`, "new-pass-2", 1)
	admin.must("POST", "/api/v1/admin/settings/import", map[string]any{"file": withPW}, &ans, 200)
	if _, n, ok := ans.change("mail.smtp.password"); !ok || n == "new-pass-2" {
		t.Fatalf("new secret in the preview: %+v", ans.Changes)
	}

	// left out: values config.yaml fixes, settings with routes of their own,
	// the switches that only config.yaml may set
	fixInFile(t, e, "ui", "site_name", "Fixed")
	other := "kind: settings\nversion: 1\nsettings:\n  ui:\n    site_name: Imported\n  limits:\n    core.search.results: 5\n  plugins:\n    macros:\n      shell: true\n  database:\n    url: postgres://example.com/x\n"
	admin.must("POST", "/api/v1/admin/settings/import", map[string]any{"file": other, "apply": true}, &ans, 200)
	if !slices.Contains(ans.Locked, "ui.site_name") || len(ans.Changes) != 0 || ans.Applied {
		t.Fatalf("locked: %+v", ans)
	}
	for _, k := range []string{"limits.core.search.results", "plugins.macros.shell", "database.url"} {
		if !slices.Contains(ans.Skipped, k) {
			t.Errorf("%s not skipped: %v", k, ans.Skipped)
		}
	}
	if raw := e.app.Config.Raw(); raw.UI.SiteName != "Fixed" || raw.Limits["core.search.results"] == 5 {
		t.Fatal("a left-out value was imported")
	}

	// no settings file, and no administrator
	if got := admin.do("POST", "/api/v1/admin/settings/import", map[string]any{"file": "ui:\n  site_name: x\n"}, nil); got != 400 {
		t.Errorf("config.yaml as a settings file: status %d", got)
	}
	ctx := identity.With(context.Background(), identity.CLI())
	if _, err := e.app.Auth.CreateLocalUserUnchecked(ctx, auth.NewUser{Username: "plain", Password: "Plain-Passw0rd!", DisplayName: "Plain"}); err != nil {
		t.Fatal(err)
	}
	user := e.client()
	user.login("plain", "Plain-Passw0rd!")
	for _, r := range [][2]string{{"GET", "/api/v1/admin/settings/export"}, {"POST", "/api/v1/admin/settings/import"}} {
		if got := user.do(r[0], r[1], map[string]any{"file": ex.File, "apply": true}, nil); got != 403 {
			t.Errorf("%s %s as a user: %d", r[0], r[1], got)
		}
	}
}

// TestSettingsNodes: every node reports the fingerprint of its fixed
// values; different ones are shown, old entries are removed.
func TestSettingsNodes(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	ctx := context.Background()
	if err := e.app.ReportConfig(ctx); err != nil {
		t.Fatal(err)
	}
	var s struct {
		Nodes []struct {
			Node    string `json:"node"`
			FileSum string `json:"file_sum"`
		} `json:"nodes"`
		Differ bool `json:"nodes_differ"`
	}
	admin.must("GET", "/api/v1/admin/settings", nil, &s, 200)
	if len(s.Nodes) != 1 || s.Differ {
		t.Fatalf("one node: %+v", s)
	}
	own := s.Nodes[0].FileSum
	if _, err := e.app.Instance.Shared.Exec(ctx, `INSERT INTO config_nodes(node, scope, file_sum) VALUES ('other-host :8080', 'instance', $1),
		('gone-host :8080', 'instance', $1)`, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Instance.Shared.Exec(ctx, `UPDATE config_nodes SET seen_at = now() - interval '2 days' WHERE node = 'gone-host :8080'`); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", "/api/v1/admin/settings", nil, &s, 200)
	if len(s.Nodes) != 2 || !s.Differ {
		t.Fatalf("two nodes with different files: %+v", s)
	}
	// the same file on the other node: no warning; the gone node is removed
	if _, err := e.app.Instance.Shared.Exec(ctx, `UPDATE config_nodes SET file_sum=$1 WHERE node = 'other-host :8080'`, own); err != nil {
		t.Fatal(err)
	}
	if err := e.app.ReportConfig(ctx); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", "/api/v1/admin/settings", nil, &s, 200)
	var n int
	if err := e.app.Instance.Shared.QueryRow(ctx, `SELECT count(*) FROM config_nodes WHERE node = 'gone-host :8080'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if s.Differ || n != 0 {
		t.Fatalf("same files: differ %v, gone node kept %d", s.Differ, n)
	}
}
