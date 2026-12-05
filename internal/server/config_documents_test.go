package server_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/mtsonline/enterprisewiki/internal/config"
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
