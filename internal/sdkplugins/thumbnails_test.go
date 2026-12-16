package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

func TestCheckThumbnails(t *testing.T) {
	good := func() *pluginv1.Manifest {
		return &pluginv1.Manifest{Id: "example.test", Serves: []string{ServesThumbnails},
			Grants: []*pluginv1.Grant{{Key: GrantFilesInspect, Optional: true}},
			Thumbnails: []*pluginv1.NamedDef{{Name: "drawings", Label: &pluginv1.LocalizedText{Text: map[string]string{"en": "Drawings"}},
				Patterns: []string{"application/vnd.dwg", "model/*"}}}}
	}
	if err := checkThumbnails(good()); err != nil {
		t.Fatal(err)
	}
	if err := checkThumbnails(&pluginv1.Manifest{Id: "example.test"}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		f    func(*pluginv1.Manifest)
		want string
	}{
		"not served":   {func(m *pluginv1.Manifest) { m.Serves = nil }, "serves: [Thumbnails]"},
		"served alone": {func(m *pluginv1.Manifest) { m.Thumbnails = nil }, "needs thumbnails"},
		"no grant":     {func(m *pluginv1.Manifest) { m.Grants = nil }, "files.inspect"},
		"no types":     {func(m *pluginv1.Manifest) { m.Thumbnails[0].Patterns = nil }, "1 to 20 file types"},
		"all files":    {func(m *pluginv1.Manifest) { m.Thumbnails[0].Patterns = []string{"*/*"} }, "is not a file type"},
		"no type":      {func(m *pluginv1.Manifest) { m.Thumbnails[0].Patterns = []string{"dwg"} }, "is not a file type"},
		"images":       {func(m *pluginv1.Manifest) { m.Thumbnails[0].Patterns = []string{"image/*"} }, "the wiki shows itself"},
		"pdf":          {func(m *pluginv1.Manifest) { m.Thumbnails[0].Patterns = []string{"application/pdf"} }, "the wiki shows itself"},
		"bad name":     {func(m *pluginv1.Manifest) { m.Thumbnails[0].Name = "Drawings!" }, "a name of lower-case"},
		"no label":     {func(m *pluginv1.Manifest) { m.Thumbnails[0].Label = nil }, "a label in English"},
		"config":       {func(m *pluginv1.Manifest) { m.Thumbnails[0].Config = &pluginv1.Schema{Json: `{}`} }, "not offered"},
		"twice": {func(m *pluginv1.Manifest) {
			m.Thumbnails = append(m.Thumbnails, m.Thumbnails[0])
		}, "listed twice"},
	} {
		m := good()
		c.f(m)
		if err := checkThumbnails(m); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

func TestTypeMatches(t *testing.T) {
	ps := []string{"application/vnd.dwg", "model/*"}
	for ct, want := range map[string]bool{
		"application/vnd.dwg":                 true,
		"Application/VND.DWG; charset=binary": true,
		"model/gltf+json":                     true,
		"model":                               false,
		"application/vnd.dwgx":                false,
		"text/plain":                          false,
		"":                                    false,
	} {
		if got := TypeMatches(ps, ct); got != want {
			t.Errorf("%q: %v, want %v", ct, got, want)
		}
	}
}
