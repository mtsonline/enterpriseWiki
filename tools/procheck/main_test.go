package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const coreMod = "module github.com/mtsonline/enterprisewiki\n\ngo 1.27.0\n"

// tree writes the files of a small repository and returns its root.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// TestProcheck: a Pro plugin in a module of its own that uses only the
// SDK passes; every way of mixing the two is found.
func TestProcheck(t *testing.T) {
	plugin := "module example.com/pro/news\n\nrequire github.com/mtsonline/enterprisewiki/sdk v0.0.0\n\nreplace github.com/mtsonline/enterprisewiki/sdk => ../../../sdk\n"
	good := map[string]string{
		"go.mod":                     coreMod,
		"main.go":                    "package main\n\nimport _ \"github.com/mtsonline/enterprisewiki/internal/app\"\n",
		"pro/plugins/news/go.mod":    plugin,
		"pro/plugins/news/main.go":   "package main\n\nimport _ \"github.com/mtsonline/enterprisewiki/sdk/plugin\"\n",
		"pro/plugins/news/x/x.go":    "package x\n",
		"web/node_modules/a/a.go":    "package a\n\nimport _ \"example.com/pro/news\"\n",
		"pro/plugins/news/README.md": "news",
	}
	if p, _, err := check(tree(t, good)); err != nil || len(p) > 0 {
		t.Fatalf("a clean tree: %v %v", p, err)
	}
	with := func(name, content string) map[string]string {
		m := map[string]string{}
		for k, v := range good {
			m[k] = v
		}
		m[name] = content
		return m
	}
	for what, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"core imports a Pro module":      {with("cmd/x/x.go", "package x\n\nimport _ \"example.com/pro/news/x\"\n"), "never uses"},
		"core imports pro/":              {with("cmd/x/x.go", "package x\n\nimport _ \"github.com/mtsonline/enterprisewiki/pro/plugins/news\"\n"), "never uses"},
		"core requires a Pro module":     {with("go.mod", coreMod+"require example.com/pro/news v0.0.0\n"), "requires or replaces"},
		"core replaces into pro/":        {with("go.mod", coreMod+"replace example.com/other => ./pro/plugins/news\n"), "replaces"},
		"Pro requires the core":          {with("pro/plugins/news/go.mod", plugin+"require (\n\tgithub.com/mtsonline/enterprisewiki v0.0.0\n)\n"), "only the SDK"},
		"Pro imports the core":           {with("pro/plugins/news/y.go", "package main\n\nimport _ \"github.com/mtsonline/enterprisewiki/internal/acl\"\n"), "only the SDK"},
		"Go file without its own module": {with("pro/tools/t.go", "package tools\n"), "module of its own"},
	} {
		p, _, err := check(tree(t, c.files))
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if len(p) == 0 || !strings.Contains(strings.Join(p, "\n"), c.want) {
			t.Errorf("%s: %v", what, p)
		}
	}
}

// TestParseGoMod reads single and block forms and ignores comments.
func TestParseGoMod(t *testing.T) {
	m, err := parseGoMod([]byte("module a // the module\n\nrequire b v1\nrequire (\n\tc v2 // indirect\n)\nreplace (\n\td => ../d\n)\n"))
	if err != nil || m.module != "a" || strings.Join(m.needs, ",") != "b,c,d,../d" || strings.Join(m.targets, ",") != "../d" {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := parseGoMod([]byte("go 1.27\n")); err == nil {
		t.Fatal("a go.mod without a module line")
	}
}

// TestLicenseProblems: a module under an allowed license passes; one
// under a license the product may not contain, or without a license file,
// is reported with the plugin.
func TestLicenseProblems(t *testing.T) {
	root := tree(t, map[string]string{
		"mit/LICENSE":  "MIT License\n\nPermission is hereby granted, free of charge, to any person obtaining a copy",
		"gpl/COPYING":  "GNU GENERAL PUBLIC LICENSE\nVersion 3, 29 June 2007",
		"none/main.go": "package none\n",
	})
	mods := []module{
		{"example.com/mit", "v1.0.0", filepath.Join(root, "mit")},
		{"example.com/gpl", "v1.0.0", filepath.Join(root, "gpl")},
		{"example.com/none", "v1.0.0", filepath.Join(root, "none")},
	}
	p := licenseProblems("pro/plugins/news", mods)
	if len(p) != 2 || !strings.Contains(p[0], "example.com/gpl v1.0.0 is under GPL") || !strings.Contains(p[1], "no license file found for example.com/none") ||
		!strings.HasPrefix(p[0], "pro/plugins/news: ") {
		t.Fatalf("problems: %q", p)
	}
}

// TestProLicenses: the Pro plugins of the repository are built only with
// modules under allowed licenses (as the CI checks with procheck).
func TestProLicenses(t *testing.T) {
	_, mods, err := check("../..")
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) == 0 {
		t.Fatal("no Pro plugins found")
	}
	p, err := checkLicenses("../..", mods)
	if err != nil || len(p) > 0 {
		t.Fatalf("%v %q", err, p)
	}
}
