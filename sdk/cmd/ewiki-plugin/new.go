package main

import (
	"bytes"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"text/template"

	"github.com/mtsonline/enterprisewiki/sdk/manifest"
)

//go:embed scaffold/*.tmpl
var scaffold embed.FS

// sdkModule is the module path of the SDK.
const sdkModule = "github.com/mtsonline/enterprisewiki/sdk"

// scaffoldData fills the templates of a new plugin.
type scaffoldData struct {
	ID, Name, Author, Command, Module string
	GoVersion, SDKVersion, SDKDir     string
}

// newPlugin writes a plugin that builds, passes lint and its own tests
// into dir (which must not exist or be empty: nothing is overwritten).
//
//	ewiki-plugin new [--module PATH] [--author NAME] [--sdk DIR] ID [DIR]
func newPlugin(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	module := fs.String("module", "", "Go module path (default: the id)")
	author := fs.String("author", "", "author of the plugin")
	sdkDir := fs.String("sdk", "", "a local copy of the SDK (replace directive)")
	if err := fs.Parse(args); err != nil || fs.NArg() < 1 || fs.NArg() > 2 {
		return errors.New("usage: ewiki-plugin new [--module PATH] [--author NAME] [--sdk DIR] ID [DIR]")
	}
	id := fs.Arg(0)
	if !manifest.ValidID(id) || id == "core" || strings.HasPrefix(id, "core.") {
		return fmt.Errorf("%q is no plugin id: lower case parts joined by dots, at least two (for example acme.timesheet); core. is the core's", id)
	}
	dir := id
	if fs.NArg() == 2 {
		dir = fs.Arg(1)
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s is not empty: nothing is overwritten", dir)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	d := scaffoldData{ID: id, Name: nameOf(id), Author: *author, Module: *module, GoVersion: goVersion(), SDKVersion: sdkVersion()}
	if d.Author == "" {
		d.Author = "unknown"
	}
	if d.Module == "" {
		d.Module = id
	}
	d.Command = id[strings.LastIndex(id, ".")+1:]
	if *sdkDir != "" {
		abs, err := filepath.Abs(*sdkDir)
		if err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(abs, "go.mod")); err != nil {
			return fmt.Errorf("--sdk %s: no go.mod there", *sdkDir)
		}
		d.SDKDir = filepath.ToSlash(abs)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	files := map[string]string{"plugin.yaml.tmpl": "plugin.yaml", "main.go.tmpl": "main.go", "main_test.go.tmpl": "main_test.go",
		"go.mod.tmpl": "go.mod", "README.md.tmpl": "README.md"}
	for src, dst := range files {
		t, err := template.ParseFS(scaffold, "scaffold/"+src)
		if err != nil {
			return err
		}
		var b bytes.Buffer
		if err := t.Execute(&b, d); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, dst), b.Bytes(), 0o600); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "created %s in %s\nnext: cd %s && go mod tidy && go test ./... && ewiki-plugin lint .\n", id, dir, dir)
	return nil
}

// nameOf makes a readable name of an id: acme.time-sheet → "Time sheet".
func nameOf(id string) string {
	last := id[strings.LastIndex(id, ".")+1:]
	words := strings.ReplaceAll(last, "-", " ")
	return strings.ToUpper(words[:1]) + words[1:]
}

// goVersion is the Go version of the new module: the language version this
// tool was built with (major.minor).
func goVersion() string {
	v := strings.TrimPrefix(runtime.Version(), "go")
	if parts := strings.SplitN(v, ".", 3); len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return "1.27"
}

// sdkVersion is the version of the SDK this tool was built from (a
// development build has none: then the newest release is asked for).
func sdkVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		if bi.Main.Path == sdkModule && strings.HasPrefix(bi.Main.Version, "v") {
			return bi.Main.Version
		}
		for _, m := range bi.Deps {
			if m.Path == sdkModule && strings.HasPrefix(m.Version, "v") {
				return m.Version
			}
		}
	}
	return "v1.0.0"
}
