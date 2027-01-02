// Command procheck keeps the Pro plugins and the core apart (CLAUDE.md,
// section 1, "Pro"):
//
//   - every Go file in pro/ belongs to a module of its own in pro/ (so the
//     core's module, and with it "go build ./..." of the core, never
//     compiles it);
//   - a Pro module neither requires the core's module nor imports a package
//     of it other than the SDK (sdk/, a module of its own);
//   - no Go file outside pro/ imports a package of pro/ or of a Pro module,
//     and the core's go.mod neither requires nor replaces one;
//   - every module a Pro plugin is built with is under a license the
//     product may contain (licenses.go; CLAUDE.md, section 2).
//
// Usage: go run ./tools/procheck [repository root]
package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func main() {
	root := "."
	if len(os.Args) > 1 {
		root = os.Args[1]
	}
	problems, proModules, err := check(root)
	if err == nil {
		var more []string
		more, err = checkLicenses(root, proModules)
		problems = append(problems, more...)
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "procheck:", err)
		os.Exit(1)
	}
	for _, p := range problems {
		_, _ = fmt.Fprintln(os.Stderr, "procheck:", p)
	}
	if len(problems) > 0 {
		os.Exit(1)
	}
	fmt.Println("procheck: the Pro plugins and the core are kept apart; the Pro plugins use only allowed licenses")
}

// goMod is what procheck reads of a go.mod: the module path and the
// modules it requires or replaces.
type goMod struct {
	module  string
	needs   []string // required and replaced module paths
	targets []string // local directories of replace directives
}

// parseGoMod reads the lines of a go.mod that matter here; it is no full
// parser, but sees single and block forms of require and replace.
func parseGoMod(data []byte) (goMod, error) {
	var m goMod
	block := ""
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if line == "" {
			continue
		}
		if block != "" {
			if line == ")" {
				block = ""
				continue
			}
			m.add(block, strings.Fields(line))
			continue
		}
		f := strings.Fields(line)
		switch {
		case f[0] == "module" && len(f) > 1:
			m.module = strings.Trim(f[1], `"`)
		case (f[0] == "require" || f[0] == "replace") && len(f) == 2 && f[1] == "(":
			block = f[0]
		case f[0] == "require" || f[0] == "replace":
			m.add(f[0], f[1:])
		}
	}
	if m.module == "" {
		return m, errors.New("no module line")
	}
	return m, sc.Err()
}

func (m *goMod) add(directive string, f []string) {
	if len(f) == 0 {
		return
	}
	m.needs = append(m.needs, strings.Trim(f[0], `"`))
	if directive == "replace" {
		if i := indexOf(f, "=>"); i >= 0 && i+1 < len(f) {
			m.needs = append(m.needs, strings.Trim(f[i+1], `"`))
			if t := f[i+1]; strings.HasPrefix(t, ".") || strings.HasPrefix(t, "/") {
				m.targets = append(m.targets, t)
			}
		}
	}
}

func indexOf(f []string, s string) int {
	for i, x := range f {
		if x == s {
			return i
		}
	}
	return -1
}

// check returns the problems found under root and the Pro modules (module
// path -> directory).
func check(root string) ([]string, map[string]string, error) {
	core, err := readGoMod(filepath.Join(root, "go.mod"))
	if err != nil {
		return nil, nil, err
	}
	sdk := core.module + "/sdk"
	var problems []string
	proModules := map[string]string{} // module path -> directory
	var goFiles []string
	// #nosec G703 -- root is the repository this tool checks (its argument), walked read-only
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if name := d.Name(); rel != "." && (name == "node_modules" || name == "testdata" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case d.Name() == "go.mod" && strings.HasPrefix(rel, "pro/"):
			m, err := readGoMod(path)
			if err != nil {
				return err
			}
			proModules[m.module] = filepath.Dir(rel)
			for _, n := range m.needs {
				if n == core.module || (strings.HasPrefix(n, core.module+"/") && n != sdk) {
					problems = append(problems, fmt.Sprintf("%s: requires %s; a Pro plugin uses only the SDK (%s)", rel, n, sdk))
				}
			}
		case strings.HasSuffix(d.Name(), ".go"):
			goFiles = append(goFiles, rel)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	for _, n := range core.needs {
		if _, ok := proModules[n]; ok {
			problems = append(problems, fmt.Sprintf("go.mod: requires or replaces the Pro module %s", n))
		}
	}
	for _, t := range core.targets {
		if p := filepath.ToSlash(filepath.Clean(t)); p == "pro" || strings.HasPrefix(p, "pro/") {
			problems = append(problems, fmt.Sprintf("go.mod: replaces a module with %s in pro/", t))
		}
	}
	fset := token.NewFileSet()
	for _, rel := range goFiles {
		inPro := strings.HasPrefix(rel, "pro/")
		if inPro && !ownModule(rel, proModules) {
			problems = append(problems, fmt.Sprintf("%s: not in a module of its own in pro/ (the core would compile it)", rel))
		}
		f, err := parser.ParseFile(fset, filepath.Join(root, rel), nil, parser.ImportsOnly)
		if err != nil {
			return nil, nil, err
		}
		for _, spec := range f.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			switch {
			case inPro && (path == core.module || strings.HasPrefix(path, core.module+"/")) && path != sdk && !strings.HasPrefix(path, sdk+"/"):
				problems = append(problems, fmt.Sprintf("%s: imports %s; a Pro plugin uses only the SDK", rel, path))
			case !inPro && (isPro(path, proModules) || path == core.module+"/pro" || strings.HasPrefix(path, core.module+"/pro/")):
				problems = append(problems, fmt.Sprintf("%s: imports %s; the core never uses the Pro plugins", rel, path))
			}
		}
	}
	return problems, proModules, nil
}

func readGoMod(path string) (goMod, error) {
	data, err := os.ReadFile(path) // #nosec G304 G703 -- a go.mod of the repository being checked
	if err != nil {
		return goMod{}, err
	}
	m, err := parseGoMod(data)
	if err != nil {
		return m, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// ownModule: the file lies in the directory of a Pro module or below it.
func ownModule(rel string, modules map[string]string) bool {
	for _, dir := range modules {
		dir = filepath.ToSlash(dir)
		if dir != "pro" && strings.HasPrefix(rel, dir+"/") {
			return true
		}
	}
	return false
}

// isPro: the import path is a Pro module or a package of one.
func isPro(path string, modules map[string]string) bool {
	for m := range modules {
		if path == m || strings.HasPrefix(path, m+"/") {
			return true
		}
	}
	return false
}
