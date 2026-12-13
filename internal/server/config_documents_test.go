package server_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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
	// the lists of the answer are lists, also when empty (the interface reads them)
	var raw map[string]any
	admin.must("POST", "/api/v1/admin/settings/import", map[string]any{"file": "kind: settings\nversion: 1\nsettings: {}\n"}, &raw, 200)
	for _, k := range []string{"changes", "locked", "skipped"} {
		if _, ok := raw[k].([]any); !ok {
			t.Errorf("%s is not a list: %v", k, raw[k])
		}
	}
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

	// a section without a change is not checked again: a viewer program
	// switched off since does not stop the import of other settings
	if err := e.app.Config.Update(func(c *config.Config) error { c.Media.Viewer = "office.onlyoffice"; return nil }); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", "/api/v1/admin/settings/export", nil, &ex, 200)
	if err := e.app.Config.Update(func(c *config.Config) error { c.UI.SiteName = "Renamed again"; return nil }); err != nil {
		t.Fatal(err)
	}
	admin.must("POST", "/api/v1/admin/settings/import", map[string]any{"file": ex.File, "apply": true}, &ans, 200)
	if raw := e.app.Config.Raw(); raw.UI.SiteName != "Exported Wiki" || raw.Media.Viewer != "office.onlyoffice" {
		t.Fatalf("import beside an old value: %q %q", raw.UI.SiteName, raw.Media.Viewer)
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

	// left out: values config.yaml fixes, settings a settings file does not
	// carry, the switches that only config.yaml may set
	fixInFile(t, e, "ui", "site_name", "Fixed")
	other := "kind: settings\nversion: 1\nsettings:\n  ui:\n    site_name: Imported\n  webhooks:\n    keep_days: 5\n  plugins:\n    macros:\n      shell: true\n  database:\n    url: postgres://example.com/x\n"
	admin.must("POST", "/api/v1/admin/settings/import", map[string]any{"file": other, "apply": true}, &ans, 200)
	if !slices.Contains(ans.Locked, "ui.site_name") || len(ans.Changes) != 0 || ans.Applied {
		t.Fatalf("locked: %+v", ans)
	}
	for _, k := range []string{"webhooks.keep_days", "plugins.macros.shell", "database.url"} {
		if !slices.Contains(ans.Skipped, k) {
			t.Errorf("%s not skipped: %v", k, ans.Skipped)
		}
	}
	if raw := e.app.Config.Raw(); raw.UI.SiteName != "Fixed" || raw.Webhooks.KeepDays == 5 {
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

// TestSettingsPushedToProcesses: a save notifies the other processes with
// its commit; the listener wakes the site at once, and after a break of its
// connection it wakes every site to compare the versions, so a change made
// meanwhile is not lost.
func TestSettingsPushedToProcesses(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// a save sends the scope and its new version
	listener, err := pgx.Connect(ctx, os.ExpandEnv(e.app.Config.Get().Database.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close(context.Background()) }()
	if _, err := listener.Exec(ctx, "LISTEN ewiki_config"); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Config.Update(func(c *config.Config) error { c.UI.SiteName = "Pushed"; return nil }); err != nil {
		t.Fatal(err)
	}
	wctx, wcancel := context.WithTimeout(ctx, 20*time.Second)
	n, err := listener.WaitForNotification(wctx)
	wcancel()
	if err != nil || !strings.HasPrefix(n.Payload, "instance:") {
		t.Fatalf("notification of the save: %v %v", n, err)
	}

	wake := e.app.ConfigWake()
	go e.app.Instance.ListenConfig(ctx)
	await := func(what string) {
		t.Helper()
		select {
		case <-wake:
		case <-time.After(30 * time.Second):
			t.Fatalf("no wake: %s", what)
		}
	}
	await("first connection")
	// another process saves (the same statement as configBackend.Save)
	notifyOther := func(name string, notify bool) {
		t.Helper()
		q := `UPDATE config_documents SET doc = jsonb_set(doc, '{ui,site_name}', to_jsonb($1::text)), version = version + 1 WHERE scope = 'instance'`
		if notify {
			q = `WITH s AS (` + q + ` RETURNING scope, version) SELECT pg_notify('ewiki_config', s.scope || ':' || s.version) FROM s`
		}
		if _, err := e.app.Instance.Shared.Exec(ctx, q, name); err != nil {
			t.Fatal(err)
		}
	}
	applied := func(want string) {
		t.Helper()
		if changed, _, err := e.app.Config.Poll(true); err != nil || !changed {
			t.Fatalf("poll after the wake: %v %v", changed, err)
		}
		if err := e.app.Config.Reload(); err != nil {
			t.Fatal(err)
		}
		if got := e.app.Config.Get().UI.SiteName; got != want {
			t.Fatalf("site name %q, want %q", got, want)
		}
	}
	notifyOther("From another node", true)
	await("notification")
	applied("From another node")

	// the listener loses its connection; a change without notification
	// meanwhile is found after the reconnection
	if _, err := e.app.Instance.Shared.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE datname = current_database() AND query = 'LISTEN ewiki_config' AND pid <> pg_backend_pid() AND pid <> $1`, listener.PgConn().PID()); err != nil {
		t.Fatal(err)
	}
	notifyOther("While nobody listened", false)
	await("reconnection")
	applied("While nobody listened")
}

// TestSettingsFileOtherParts: the settings file carries the expert
// settings, the sign-in page and the settings of the website templates,
// each checked as its own page checks it; a refused part changes nothing.
func TestSettingsFileOtherParts(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.feeds.keys_per_user": 7}}, nil, 200)
	admin.must("PUT", "/api/v1/admin/auth/login", map[string]any{"passkey_autofill": false}, nil, 200)
	admin.must("PUT", "/api/v1/admin/templates/theme.cms/settings", map[string]any{"values": map[string]any{"primary_color": "#123456"}}, nil, 200)
	var ex struct{ File string }
	admin.must("GET", "/api/v1/admin/settings/export", nil, &ex, 200)
	for _, want := range []string{"core.feeds.keys_per_user: 7", "passkey_autofill: false", "'#123456'"} {
		if !strings.Contains(ex.File, want) {
			t.Fatalf("export without %q:\n%s", want, ex.File)
		}
	}
	// back to the defaults; the import brings the values back
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.feeds.keys_per_user": nil}}, nil, 200)
	admin.must("PUT", "/api/v1/admin/auth/login", map[string]any{"passkey_autofill": true}, nil, 200)
	admin.must("DELETE", "/api/v1/admin/templates/theme.cms/settings", nil, nil, 204)
	var ans transferAnswer
	admin.must("POST", "/api/v1/admin/settings/import", map[string]any{"file": ex.File}, &ans, 200)
	for _, k := range []string{"limits.core.feeds.keys_per_user", "login.passkey_autofill", "template_settings.theme.cms.primary_color"} {
		if _, _, ok := ans.change(k); !ok {
			t.Errorf("preview without %s: %+v", k, ans.Changes)
		}
	}
	admin.must("POST", "/api/v1/admin/settings/import", map[string]any{"file": ex.File, "apply": true}, &ans, 200)
	c := e.app.Config.Get()
	if c.Limits["core.feeds.keys_per_user"] != 7 || c.Login.Autofill() || c.TemplateSettings["theme.cms"]["primary_color"] != "#123456" {
		t.Fatalf("after the import: %v %v %v", c.Limits, c.Login, c.TemplateSettings)
	}
	// a part its page would refuse: the import is refused, nothing changes
	for _, bad := range []string{
		"kind: settings\nversion: 1\nsettings:\n  ui:\n    site_name: Changed\n  limits:\n    core.feeds.keys_per_user: 100000\n",
		"kind: settings\nversion: 1\nsettings:\n  ui:\n    site_name: Changed\n  template_settings:\n    theme.cms:\n      primary_color: 'red;}body{display:none'\n",
		"kind: settings\nversion: 1\nsettings:\n  ui:\n    site_name: Changed\n  limits:\n    not.a.limit: 3\n",
	} {
		if got := admin.do("POST", "/api/v1/admin/settings/import", map[string]any{"file": bad, "apply": true}, nil); got != 400 {
			t.Errorf("refused part: status %d\n%s", got, bad)
		}
	}
	if e.app.Config.Get().UI.SiteName == "Changed" {
		t.Fatal("a refused import changed the settings")
	}
}
