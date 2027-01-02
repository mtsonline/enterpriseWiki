package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/licenses"
)

// module is a Go module a Pro plugin is built with.
type module struct{ path, version, dir string }

// checkLicenses lists the modules each Pro plugin is built with (only what
// goes into the program, no test dependencies) and reports every one whose
// license the product may not contain (CLAUDE.md, section 2: also the
// dependencies of the Pro plugins are under a permissive license).
func checkLicenses(root string, proModules map[string]string) ([]string, error) {
	dirs := make([]string, 0, len(proModules))
	for _, dir := range proModules {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	var problems []string
	for _, dir := range dirs {
		mods, err := buildModules(filepath.Join(root, dir))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", dir, err)
		}
		problems = append(problems, licenseProblems(dir, mods)...)
	}
	return problems, nil
}

// buildModules asks the go command which modules the packages of the
// module in dir are built with.
func buildModules(dir string) ([]module, error) {
	cmd := exec.Command("go", "list", "-deps", "-f", "{{if .Module}}{{if not .Module.Main}}{{.Module.Path}}\t{{.Module.Version}}\t{{.Module.Dir}}{{end}}{{end}}", "./...")
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	seen := map[string]bool{}
	var mods []module
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) == 3 && f[0] != "" && !seen[f[0]] {
			seen[f[0]] = true
			mods = append(mods, module{f[0], f[1], f[2]})
		}
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].path < mods[j].path })
	return mods, sc.Err()
}

// licenseProblems names each module without a license file or with a
// license that is not allowed (the first license file decides, as for the
// core in tools/notices).
func licenseProblems(plugin string, mods []module) []string {
	var problems []string
	for _, m := range mods {
		texts := licenses.Files(m.dir)
		if len(texts) == 0 {
			problems = append(problems, fmt.Sprintf("%s: no license file found for %s %s", plugin, m.path, m.version))
			continue
		}
		if kind := licenses.Classify(texts[0]); !licenses.Allowed[kind] {
			problems = append(problems, fmt.Sprintf("%s: %s %s is under %s, which the product may not contain (CLAUDE.md, section 2)", plugin, m.path, m.version, kind))
		}
	}
	return problems
}
