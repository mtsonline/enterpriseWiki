package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mtsonline/enterprisewiki/sdk/manifest"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// finding is one result of lint: where, what and what to do. A warning
// becomes an error with --strict.
type finding struct {
	File, Text string
	Warning    bool
}

// permissive are the licences the project ships itself (CLAUDE.md §2); a
// plugin under another licence is the author's choice, so it is a warning.
var permissive = []string{"MIT", "BSD-2-Clause", "BSD-3-Clause", "Apache-2.0", "ISC", "Zlib", "Unlicense", "CC0-1.0", "0BSD"}

var (
	reMigrationFile = regexp.MustCompile(`^([0-9]{4})_[a-z0-9_]{1,60}\.sql$`)
	// a secret key in a file of the plugin (never into a package)
	reSecret = regexp.MustCompile(`-----BEGIN ([A-Z ]+ )?PRIVATE KEY-----|ewk_[A-Za-z0-9_-]{30,}|AKIA[0-9A-Z]{16}`)
)

// maxLintFile is the largest file read when looking for secrets.
const maxLintFile = 4 << 20

// lint checks a plugin directory the way the wiki reads it and with the
// rules of the project; it lists every finding and fails on errors.
//
//	ewiki-plugin lint [--strict] [--license ID] DIR
//
// --license names the licence the plugin itself must have instead of one
// of the permissive ones (the Pro plugins have a licence of their own);
// its components stay under the permissive rules.
func lint(args []string, out io.Writer) error {
	fset := flag.NewFlagSet("lint", flag.ContinueOnError)
	fset.SetOutput(io.Discard)
	strict := fset.Bool("strict", false, "warnings count as errors (the rules of the project's own plugins)")
	own := fset.String("license", "", "the licence the plugin itself must have (instead of a permissive one)")
	if err := fset.Parse(args); err != nil || fset.NArg() != 1 {
		return errors.New("usage: ewiki-plugin lint [--strict] [--license ID] DIR")
	}
	fs := lintDir(fset.Arg(0), *own)
	errs := 0
	for _, f := range fs {
		kind := "error"
		if f.Warning && !*strict {
			kind = "warning"
		} else {
			errs++
		}
		fmt.Fprintf(out, "%s: %s: %s\n", f.File, kind, f.Text)
	}
	if errs > 0 {
		return fmt.Errorf("%d problem(s)", errs)
	}
	fmt.Fprintf(out, "lint: %s ok (%d warning(s))\n", fset.Arg(0), len(fs))
	return nil
}

// lintDir collects the findings of a plugin directory; own is the licence
// the plugin must have, or "" for one of the permissive ones.
func lintDir(dir, own string) []finding {
	var out []finding
	add := func(file string, warning bool, format string, a ...any) {
		out = append(out, finding{File: file, Text: fmt.Sprintf(format, a...), Warning: warning})
	}
	raw, err := os.ReadFile(filepath.Join(dir, pkg.ManifestYAML)) // #nosec G304 -- the developer's own directory, named on the command line
	if err != nil {
		add(pkg.ManifestYAML, false, "cannot be read: %v", err)
		return out
	}
	m, err := manifest.Load(raw)
	if err != nil {
		// every problem of the manifest on a line of its own
		for _, e := range unjoin(err) {
			add(pkg.ManifestYAML, false, "%v", e)
		}
		return out
	}
	lintTexts(m, func(at string) { add(pkg.ManifestYAML, true, "%s: needs an English and a German text", at) })
	lintSettingsTexts(m, func(at string) { add(pkg.ManifestYAML, true, "%s: needs a German title (x-ewiki-i18n.de.title)", at) })
	switch l := m.GetLicense(); {
	case own != "" && l != own:
		add(pkg.ManifestYAML, false, "license %q is not %q", l, own)
	case own == "" && !slices.Contains(permissive, l):
		add(pkg.ManifestYAML, true, "license %q is not one of the permissive licences %v", l, permissive)
	}
	lintMigrations(dir, m.GetDatabase(), add)
	lintSecrets(dir, add)
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		lintGo(dir, add)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out
}

// unjoin splits the joined errors of the manifest check.
func unjoin(err error) []error {
	var j interface{ Unwrap() []error }
	for e := err; e != nil; e = errors.Unwrap(e) {
		if errors.As(e, &j) {
			var out []error
			for _, x := range j.Unwrap() {
				out = append(out, unjoin(x)...)
			}
			return out
		}
	}
	return []error{err}
}

// lintTexts calls missing for every text of the manifest without English
// or German (CLAUDE.md §9: always in both languages).
func lintTexts(m *pluginv1.Manifest, missing func(at string)) {
	var walk func(msg protoreflect.Message, at string)
	walk = func(msg protoreflect.Message, at string) {
		if t, ok := msg.Interface().(*pluginv1.LocalizedText); ok {
			if t.GetText()["en"] == "" || t.GetText()["de"] == "" {
				missing(strings.TrimSuffix(at, "."))
			}
			return
		}
		msg.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
			name := at + string(fd.Name())
			switch {
			case fd.IsMap():
			case fd.IsList() && fd.Message() != nil:
				for i := 0; i < v.List().Len(); i++ {
					walk(v.List().Get(i).Message(), name+"["+strconv.Itoa(i)+"].")
				}
			case fd.Message() != nil:
				walk(v.Message(), name+".")
			}
			return true
		})
	}
	walk(m.ProtoReflect(), "")
}

// lintSettingsTexts: every property of the settings with a title has a
// German one in x-ewiki-i18n.
func lintSettingsTexts(m *pluginv1.Manifest, missing func(at string)) {
	s := m.GetSettings().GetJson()
	if s == "" {
		return
	}
	var doc struct {
		Properties map[string]struct {
			Title string `json:"title"`
			I18n  map[string]struct {
				Title string `json:"title"`
			} `json:"x-ewiki-i18n"`
		} `json:"properties"`
	}
	if json.Unmarshal([]byte(s), &doc) != nil {
		return // the manifest check reported invalid JSON
	}
	keys := make([]string, 0, len(doc.Properties))
	for k := range doc.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p := doc.Properties[k]
		if p.Title != "" && p.I18n["de"].Title == "" {
			missing("settings." + k)
		}
	}
}

// lintMigrations: numbered 0001, 0002 … without gaps, each number once,
// and only with a database of its own (else the wiki refuses the package).
func lintMigrations(dir string, database bool, add func(string, bool, string, ...any)) {
	entries, err := os.ReadDir(filepath.Join(dir, "migrations"))
	if err != nil {
		return
	}
	var nums []int
	for _, e := range entries {
		file := "migrations/" + e.Name()
		mm := reMigrationFile.FindStringSubmatch(e.Name())
		if e.IsDir() || mm == nil {
			add(file, false, "a migration is named NNNN_name.sql (four digits, lower case letters, digits and _)")
			continue
		}
		n, _ := strconv.Atoi(mm[1])
		if slices.Contains(nums, n) {
			add(file, false, "the number %04d is used twice", n)
		}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return
	}
	if !database {
		add("migrations", false, "migrations need a database of their own (database: true in plugin.yaml); without it they never run")
	}
	slices.Sort(nums)
	nums = slices.Compact(nums)
	for i, n := range nums {
		if n != i+1 {
			add("migrations", false, "the migrations must be numbered 0001, 0002 … without a gap (%04d is missing)", i+1)
			break
		}
	}
}

// lintSecrets: no private key or token in the directory (it would end up
// in the package and on every wiki that installs it).
func lintSecrets(dir string, add func(string, bool, string, ...any)) {
	// read through a root: a link inside the directory never leads out of it
	root, err := os.OpenRoot(dir)
	if err != nil {
		add(".", false, "cannot be read: %v", err)
		return
	}
	defer root.Close()
	_ = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if rel != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".key") {
			add(rel, false, "a key file does not belong into the plugin's directory (keep the signing key elsewhere)")
			return nil
		}
		if info, err := d.Info(); err != nil || !info.Mode().IsRegular() || info.Size() > maxLintFile {
			return nil
		}
		b, err := root.ReadFile(rel)
		if err == nil && reSecret.Match(b) {
			add(rel, false, "looks like a secret key or token; secrets never go into a plugin")
		}
		return nil
	})
}

// lintGo: the code is formatted and passes go vet.
func lintGo(dir string, add func(string, bool, string, ...any)) {
	if b, err := runTool(dir, "gofmt", "-l", "."); err != nil {
		add("go", false, "gofmt failed: %v", err)
	} else {
		for _, f := range strings.Fields(string(b)) {
			add(f, false, "not formatted: run gofmt -w %s", f)
		}
	}
	if b, err := runTool(dir, "go", "vet", "./..."); err != nil {
		text := strings.TrimSpace(string(b))
		if text == "" {
			text = err.Error()
		}
		add("go", false, "go vet: %s", text)
	}
}

// runTool runs a tool of Go in dir and returns its combined output.
func runTool(dir, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...) // #nosec G204 -- fixed tools of Go with fixed arguments
	cmd.Dir = dir
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	err := cmd.Run()
	return b.Bytes(), err
}
