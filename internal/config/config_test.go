package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestExpand(t *testing.T) {
	t.Setenv("EW_A", "alpha")
	cases := map[string]string{
		"${EW_A}":            "alpha",
		"x-${EW_A}-y":        "x-alpha-y",
		"${EW_MISSING:-def}": "def",
		"${EW_MISSING}":      "",
		"plain":              "plain",
	}
	for in, want := range cases {
		if got := Expand(in); got != want {
			t.Errorf("Expand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStoreKeepsEnvReferences(t *testing.T) {
	t.Setenv("EW_DB", "postgres://u:secret@h/db")
	p := filepath.Join(t.TempDir(), "config.yaml")
	c := Defaults()
	c.Database.URL = "${EW_DB}"
	if err := WriteFile(p, c); err != nil {
		t.Fatal(err)
	}
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Get().Database.URL != "postgres://u:secret@h/db" {
		t.Fatalf("effective url %q", st.Get().Database.URL)
	}
	if err := st.Update(func(c *Config) error { c.UI.SiteName = "X"; return nil }); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), "secret") || !strings.Contains(string(b), "${EW_DB}") {
		t.Fatalf("secret written to config file:\n%s", b)
	}
}

func TestValidate(t *testing.T) {
	c := Defaults()
	c.I18n.DefaultLanguage = "fr"
	if Validate(c) == nil {
		t.Error("default language not in list accepted")
	}
	c = Defaults()
	c.Mode = "multi"
	if Validate(c) == nil {
		t.Error("invalid mode accepted")
	}
	c = Defaults()
	c.Plugins.Sandbox = "none"
	if Validate(c) == nil {
		t.Error("an unknown sandbox accepted")
	}
	c.Plugins.Sandbox = "off"
	if err := Validate(c); err != nil {
		t.Errorf("plugins.sandbox: off refused: %v", err)
	}
	c.Plugins.SDKDev = []SDKDevPlugin{{Program: "hello", Manifest: "/x/plugin.yaml"}}
	if Validate(c) == nil {
		t.Error("a relative program of an SDK plugin accepted")
	}
	c = Defaults()
	c.I18n.Languages = []string{"en", "EN"}
	if Validate(c) == nil {
		t.Error("invalid language code accepted")
	}
	c = Defaults()
	c.UI.ForbiddenElement = -1
	if Validate(c) == nil {
		t.Error("a negative page for the error text accepted")
	}
	c = Defaults()
	c.UI.NotFoundElement, c.UI.ForbiddenElement = 12, 13
	if err := Validate(c); err != nil {
		t.Error(err)
	}
}

func TestSetGetKey(t *testing.T) {
	c := Defaults()
	if err := SetKey(c, "retention.trash_days", "60"); err != nil {
		t.Fatal(err)
	}
	if c.Retention.TrashDays != 60 {
		t.Fatal("not set")
	}
	if err := SetKey(c, "i18n.languages", "[en, de, fr]"); err != nil || len(c.I18n.Languages) != 3 {
		t.Fatal("list not set", err)
	}
	if err := SetKey(c, "nope.key", "1"); err == nil {
		t.Fatal("unknown key accepted")
	}
	if err := SetKey(c, "plugin_settings.my.plugin.flag", "true"); err != nil {
		t.Fatal(err)
	}
	if v, _ := GetKey(c, "retention.trash_days"); v != "60" {
		t.Fatalf("get %q", v)
	}
	// a key that is empty now and left out when written (omitempty) is still
	// a key (regression: "unknown key webhooks.allow_private")
	if v, err := GetKey(c, "webhooks.allow_private"); err != nil || v != "false" {
		t.Fatalf("get empty key: %q %v", v, err)
	}
	if err := SetKey(c, "webhooks.allow_private", "true"); err != nil || !c.Webhooks.AllowPrivate {
		t.Fatalf("set empty key: %v", err)
	}
	for _, bad := range []string{"webhooks.nope", "retention.trash_days.deeper", "ui.site_name.x"} {
		if err := SetKey(c, bad, "1"); err == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
}

func TestDotEnv(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	os.WriteFile(p, []byte("# c\nEW_X=1\nexport EW_Y=\"two words\"\n"), 0o600)
	os.Unsetenv("EW_X")
	os.Unsetenv("EW_Y")
	t.Cleanup(func() { os.Unsetenv("EW_X"); os.Unsetenv("EW_Y") })
	if err := LoadDotEnv(p); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("EW_X") != "1" || os.Getenv("EW_Y") != "two words" {
		t.Fatal("dotenv not loaded")
	}
}

// TestConcurrentUpdatesKeepEveryChange: changes made at the same time all
// end up in the file (a later write must not drop an earlier change).
func TestConcurrentUpdatesKeepEveryChange(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := st.Update(func(c *Config) error {
				c.Plugins.TrustedSources = append(c.Plugins.TrustedSources, TrustedSource{Prefix: fmt.Sprintf("https://git.example.com/team-%02d", i)})
				return nil
			}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := len(st.Get().Plugins.TrustedSources); got != n {
		t.Fatalf("%d of %d changes kept", got, n)
	}
	again, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(again.Get().Plugins.TrustedSources); got != n {
		t.Fatalf("file: %d of %d changes kept", got, n)
	}
}

// TestSDKPluginOptionsIsZero: every switch counts, so that a new one is
// not dropped when the options are stored (an empty entry is removed).
func TestSDKPluginOptionsIsZero(t *testing.T) {
	if !(SDKPluginOptions{}).IsZero() {
		t.Fatal("the default is not zero")
	}
	typ := reflect.TypeOf(SDKPluginOptions{})
	for i := range typ.NumField() {
		var o SDKPluginOptions
		f := reflect.ValueOf(&o).Elem().Field(i)
		switch f.Kind() {
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
		default:
			t.Fatalf("%s: a kind of field the test does not know", typ.Field(i).Name)
		}
		if o.IsZero() {
			t.Errorf("%s is not counted by IsZero", typ.Field(i).Name)
		}
	}
}
