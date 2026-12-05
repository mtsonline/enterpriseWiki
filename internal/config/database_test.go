package config

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

// memBackend is one settings document in memory, shared by the stores of
// several "nodes" like the table config_documents.
type memBackend struct {
	mu      sync.Mutex
	doc     map[string]any
	version int64
}

func (m *memBackend) Load(context.Context) (map[string]any, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, _ := deepCopy(m.doc).(map[string]any)
	if d == nil {
		d = map[string]any{}
	}
	return d, m.version, nil
}

func (m *memBackend) Save(_ context.Context, doc map[string]any, version int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if version != m.version {
		return 0, ErrConflict
	}
	m.doc, _ = deepCopy(doc).(map[string]any)
	m.version++
	return m.version, nil
}

func (m *memBackend) Version(context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.version, nil
}

// node opens the settings of one node: config.yaml at path, the document
// in b.
func node(t *testing.T, path string, b Backend) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachDB(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDatabaseSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := WriteDocument(path, map[string]any{"ui": map[string]any{"site_name": "Fixed"}}); err != nil {
		t.Fatal(err)
	}
	b := &memBackend{}
	a, other := node(t, path, b), node(t, path, b)

	// a value of the file is fixed; other values are stored in the document
	if err := a.Update(func(c *Config) error { c.UI.SiteName = "Changed"; return nil }); err == nil {
		t.Fatal("a value fixed by the file was changed")
	}
	if err := a.Update(func(c *Config) error { c.Database.MaxConns = 99; return nil }); err == nil {
		t.Fatal("a setting that lives only in the file was changed")
	}
	if err := a.Update(func(c *Config) error { c.UI.ChoiceCheckboxes = 12; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok := getPath(b.doc, []string{"ui", "site_name"}); ok {
		t.Error("the fixed value was copied into the document")
	}
	if v, _ := getPath(b.doc, []string{"ui", "choice_checkboxes"}); v != 12 {
		t.Errorf("document %v", b.doc)
	}
	if !a.IsLocked("ui.site_name") || !a.IsLocked("database.url") || a.IsLocked("ui.choice_checkboxes") {
		t.Errorf("locked %v", a.Locked())
	}

	// the other node notices the change in the database (not as a change
	// of the file) and applies it on reload
	changed, file, err := other.Poll(true)
	if err != nil || !changed || file {
		t.Fatalf("poll: changed %v file %v err %v", changed, file, err)
	}
	if err := other.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := other.Get().UI.ChoiceCheckboxes; got != 12 {
		t.Fatalf("other node: %d", got)
	}
	if changed, _, _ := other.Poll(true); changed {
		t.Error("changed again without a change")
	}

	// a node whose settings are old (another node saved in between) runs
	// its change again on the newest ones: both changes are kept
	if err := other.Update(func(c *Config) error { c.Lists.MaxItems = 1500; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := a.Update(func(c *Config) error { c.UI.ChoiceCheckboxes = 20; return nil }); err != nil {
		t.Fatal(err)
	}
	if v, _ := getPath(b.doc, []string{"lists", "max_items"}); v != 1500 {
		t.Errorf("the change of the other node was lost: %v", b.doc)
	}
	if got := a.Get(); got.UI.ChoiceCheckboxes != 20 || got.Lists.MaxItems != 1500 {
		t.Errorf("after the retry: %d %d", got.UI.ChoiceCheckboxes, got.Lists.MaxItems)
	}

	// a database that keeps refusing gives up with the conflict
	stuck := node(t, path, &conflicting{memBackend: &memBackend{}})
	if err := stuck.Update(func(c *Config) error { c.UI.ChoiceCheckboxes = 3; return nil }); !errors.Is(err, ErrConflict) {
		t.Fatalf("steady conflict: %v", err)
	}
}

// conflicting refuses every save, as if other nodes always saved first.
type conflicting struct{ *memBackend }

func (c *conflicting) Save(context.Context, map[string]any, int64) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.version++
	return 0, ErrConflict
}

func TestSiteFollowsInstanceDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := WriteDocument(path, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	inst := &memBackend{}
	a, other := node(t, path, inst), node(t, path, inst)
	site, err := OpenSite(a, "team")
	if err != nil {
		t.Fatal(err)
	}
	if err := site.AttachDB(context.Background(), &memBackend{}); err != nil {
		t.Fatal(err)
	}
	// another node changes the instance settings; this node reloads them,
	// and the site with them
	if err := other.Update(func(c *Config) error { c.UI.ChoiceCheckboxes = 7; return nil }); err != nil {
		t.Fatal(err)
	}
	if changed, _, _ := a.Poll(true); !changed {
		t.Fatal("instance change not noticed")
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := site.Get().UI.ChoiceCheckboxes; got != 7 {
		t.Fatalf("site: %d", got)
	}
	// a value of the site is kept in its own document, not the instance one
	if err := site.Update(func(c *Config) error { c.UI.ChoiceCheckboxes = 9; return nil }); err != nil {
		t.Fatal(err)
	}
	if v, _ := getPath(inst.doc, []string{"ui", "choice_checkboxes"}); v != 7 {
		t.Errorf("instance document: %v", v)
	}
	if got := a.Get().UI.ChoiceCheckboxes; got != 7 {
		t.Errorf("instance after the site change: %d", got)
	}
}

func TestMapSecrets(t *testing.T) {
	doc := map[string]any{
		"mail":            map[string]any{"smtp": map[string]any{"password": "pw", "host": "smtp.example.com"}},
		"plugin_settings": map[string]any{"auth.ldap": map[string]any{"instances": []any{map[string]any{"bind_password": "x", "url": "ldaps://example.com"}}, "client_secret": "${OIDC_SECRET}"}},
		"plugins":         map[string]any{"credentials": []any{map[string]any{"prefix": "https://git.example.com/team", "token": "t0k"}}},
		"auth":            map[string]any{"ssh_token_ttl": "1h"},
	}
	var seen []string
	if err := MapSecrets(doc, func(path, v string) (string, error) { seen = append(seen, path); return "sealed", nil }); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"mail.smtp.password": true, "plugin_settings.auth.ldap.instances[0].bind_password": true, "plugins.credentials[0].token": true}
	if len(seen) != len(want) {
		t.Fatalf("secrets %v", seen)
	}
	for _, p := range seen {
		if !want[p] {
			t.Errorf("not a secret: %s", p)
		}
	}
	if v, _ := getPath(doc, []string{"plugin_settings", "auth.ldap", "client_secret"}); v != "${OIDC_SECRET}" {
		t.Error("a reference to the environment was sealed")
	}
}

// Plugin ids contain dots (auth.oidc): their fixed values are found too.
func TestDatabaseSettingsDottedPluginID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := WriteDocument(path, map[string]any{"plugin_settings": map[string]any{"auth.oidc": map[string]any{"client_id": "fixed"}}}); err != nil {
		t.Fatal(err)
	}
	b := &memBackend{}
	a := node(t, path, b)
	if err := a.Update(func(c *Config) error { c.Settings["auth.oidc"]["client_id"] = "other"; return nil }); err == nil {
		t.Fatal("a fixed plugin setting was changed")
	}
	if err := a.Update(func(c *Config) error { c.Settings["auth.oidc"]["issuer"] = "https://id.example.com"; return nil }); err != nil {
		t.Fatal(err)
	}
	p, _ := b.doc["plugin_settings"].(map[string]any)
	o, _ := p["auth.oidc"].(map[string]any)
	if o["issuer"] != "https://id.example.com" || o["client_id"] != nil {
		t.Fatalf("document %v", b.doc)
	}
	if got := a.Get().Settings["auth.oidc"]["client_id"]; got != "fixed" {
		t.Fatalf("effective %v", got)
	}
}

// "ewiki config set" writes only the changed value into the file, also
// under a plugin id with dots.
func TestFileChangesDottedPluginID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := WriteDocument(path, map[string]any{"ui": map[string]any{"site_name": "Kept"}}); err != nil {
		t.Fatal(err)
	}
	s := node(t, path, &memBackend{})
	if err := s.UpdateTrusted(func(c *Config) error {
		c.Settings = map[string]map[string]any{"auth.oidc": {"issuer": "https://id.example.com"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	doc, _, err := readDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := getPath(doc, []string{"plugin_settings", "auth.oidc", "issuer"}); v != "https://id.example.com" {
		t.Fatalf("file %v", doc)
	}
	if v, _ := getPath(doc, []string{"ui", "site_name"}); v != "Kept" || len(doc) != 2 {
		t.Fatalf("file %v", doc)
	}
	if !s.IsLocked("plugin_settings.auth.oidc.issuer") {
		t.Error("the value written to the file is not fixed")
	}
}

// A document of the database never sets what lives only in config.yaml and
// never reads the environment, whoever wrote it into the table.
func TestDatabaseDocumentCannotReachTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := WriteDocument(path, map[string]any{"database": map[string]any{"url": "postgres://wiki@db.example.com/wiki"}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EWIKI_TEST_HIDDEN", "the-database-password")
	b := &memBackend{doc: map[string]any{
		"database": map[string]any{"url": "postgres://attacker.example.com/x"},
		"plugins":  map[string]any{"macros": map[string]any{"shell_enabled": true}},
		"feeds":    map[string]any{"allow_private": true},
		"secrets":  map[string]any{"mode": "plain"},
		"ui":       map[string]any{"site_name": "${EWIKI_TEST_HIDDEN}", "choice_checkboxes": 11},
	}, version: 1}
	s := node(t, path, b)
	c := s.Get()
	if c.Database.URL != "postgres://wiki@db.example.com/wiki" || c.Plugins.Macros.ShellEnabled || c.Feeds.AllowPrivate {
		t.Fatalf("the document set a value of the file: %+v %+v %+v", c.Database.URL, c.Plugins.Macros.ShellEnabled, c.Feeds.AllowPrivate)
	}
	if c.UI.SiteName == "the-database-password" {
		t.Fatal("a reference in the database read the environment")
	}
	if c.UI.ChoiceCheckboxes != 11 {
		t.Fatalf("the other values are lost: %d", c.UI.ChoiceCheckboxes)
	}
}

// The fingerprint of the fixed values tells files apart, but not their
// secrets.
func TestFileSum(t *testing.T) {
	dir := t.TempDir()
	sum := func(doc map[string]any) string {
		t.Helper()
		path := filepath.Join(dir, "config.yaml")
		if err := WriteDocument(path, doc); err != nil {
			t.Fatal(err)
		}
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		v, err := s.FileSum()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a := sum(map[string]any{"ui": map[string]any{"site_name": "A"}, "mail": map[string]any{"smtp": map[string]any{"password": "one"}}})
	b := sum(map[string]any{"ui": map[string]any{"site_name": "A"}, "mail": map[string]any{"smtp": map[string]any{"password": "two"}}})
	c := sum(map[string]any{"ui": map[string]any{"site_name": "B"}, "mail": map[string]any{"smtp": map[string]any{"password": "one"}}})
	if a != b {
		t.Error("the fingerprint depends on a secret")
	}
	if a == c || len(a) != 64 {
		t.Errorf("fingerprints %s %s", a, c)
	}
}

// config.yaml fixes the values of the instance and is the default of the
// other sites: a site may differ (its own address); its own file fixes its
// values.
func TestSiteMayDifferFromInstanceFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := WriteDocument(path, map[string]any{"ui": map[string]any{"site_name": "Main"}, "server": map[string]any{"base_url": "https://wiki.example.com"}}); err != nil {
		t.Fatal(err)
	}
	a := node(t, path, &memBackend{})
	site, err := OpenSite(a, "team")
	if err != nil {
		t.Fatal(err)
	}
	if err := site.AttachDB(context.Background(), &memBackend{}); err != nil {
		t.Fatal(err)
	}
	if got := site.Get().UI.SiteName; got != "Main" {
		t.Fatalf("default from config.yaml: %q", got)
	}
	if err := site.Update(func(c *Config) error {
		c.UI.SiteName, c.Server.BaseURL = "Team", "https://team.example.com"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if c := site.Get(); c.UI.SiteName != "Team" || c.Server.BaseURL != "https://team.example.com" || a.Get().UI.SiteName != "Main" {
		t.Fatalf("site %q %q, instance %q", c.UI.SiteName, c.Server.BaseURL, a.Get().UI.SiteName)
	}
	if err := a.Update(func(c *Config) error { c.UI.SiteName = "Other"; return nil }); err == nil {
		t.Fatal("the instance changed a value of config.yaml")
	}
	// the file of the site fixes its own values
	if err := WriteDocument(SiteFile(a, "team"), map[string]any{"ui": map[string]any{"site_name": "Team fixed"}}); err != nil {
		t.Fatal(err)
	}
	if err := site.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := site.Get().UI.SiteName; got != "Team fixed" {
		t.Fatalf("file of the site: %q", got)
	}
	if err := site.Update(func(c *Config) error { c.UI.SiteName = "Again"; return nil }); err == nil {
		t.Fatal("a value fixed by the file of the site was changed")
	}
}

// A change that sets many values at once (the reset of a site) keeps what
// the file fixes.
func TestCopyFixed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := WriteDocument(path, map[string]any{"ui": map[string]any{"site_name": "Fixed"}, "feeds": map[string]any{"allow_private": true}}); err != nil {
		t.Fatal(err)
	}
	s := node(t, path, &memBackend{})
	if err := s.Update(func(c *Config) error {
		d := Defaults()
		d.Database, d.Storage = c.Database, c.Storage
		if err := s.CopyFixed(c, d); err != nil {
			return err
		}
		*c = *d
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if c := s.Get(); c.UI.SiteName != "Fixed" || !c.Feeds.AllowPrivate {
		t.Fatalf("after the reset: %q %v", c.UI.SiteName, c.Feeds.AllowPrivate)
	}
}
