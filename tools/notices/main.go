// Command notices writes the licenses of all third-party components that
// end up in the ewiki binary (Go modules, Go standard library, fonts) into
// one text file, by default web/dist/licenses.txt. That file is embedded
// into the binary, served at /licenses.txt and shown under
// Administration → License. Run it after "go mod" changes and before
// "go build" (scripts/build.sh and the Dockerfile do).
//
// With -check it only verifies that every linked module has a license that
// is allowed in the product (see LICENSING.md) and fails otherwise (CI).
// The check also covers the npm packages of the frontend (web/package-lock.json,
// "license" of each package); packages only used for tests are listed in testOnly.
package main

import (
	"bufio"
	"bytes"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed static/*.txt
var static embed.FS

type module struct{ path, version, dir string }

func main() {
	out := flag.String("out", "web/dist/licenses.txt", "output file")
	check := flag.Bool("check", false, "only check that all licenses are allowed")
	flag.Parse()
	if err := run(*out, *check); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(out string, check bool) error {
	cmd := exec.Command("go", "list", "-deps", "-f", "{{if .Module}}{{if not .Module.Main}}{{.Module.Path}}\t{{.Module.Version}}\t{{.Module.Dir}}{{end}}{{end}}", "./cmd/ewiki")
	cmd.Stderr = os.Stderr
	b, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("go list: %w", err)
	}
	seen := map[string]module{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) == 3 && f[0] != "" {
			seen[f[0]] = module{f[0], f[1], f[2]}
		}
	}
	mods := make([]module, 0, len(seen))
	for _, m := range seen {
		mods = append(mods, m)
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].path < mods[j].path })

	var w bytes.Buffer
	w.WriteString("Enterprise Wiki – third-party components\n")
	w.WriteString("=========================================\n\n")
	w.WriteString("Enterprise Wiki itself is licensed under the Business Source License 1.1 (see LICENSE).\n")
	w.WriteString("It contains the following third-party components under their own licenses.\n\n")
	section := func(title, text string) {
		w.WriteString(strings.Repeat("-", 78) + "\n" + title + "\n" + strings.Repeat("-", 78) + "\n\n")
		w.WriteString(strings.TrimSpace(text) + "\n\n")
	}
	goroot, _ := exec.Command("go", "env", "GOROOT").Output()
	ver, _ := exec.Command("go", "env", "GOVERSION").Output()
	if lic, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(goroot)), "LICENSE")); err == nil {
		section("Go standard library and runtime ("+strings.TrimSpace(string(ver))+")", string(lic))
	}
	var bad []string
	for _, m := range mods {
		texts := licenseFiles(m.dir)
		if len(texts) == 0 {
			return fmt.Errorf("no license file found for %s %s (%s)", m.path, m.version, m.dir)
		}
		kind := classify(texts[0])
		if !allowed[kind] {
			bad = append(bad, fmt.Sprintf("%s %s: %s", m.path, m.version, kind))
		} else if check {
			fmt.Printf("%-12s %s %s\n", kind, m.path, m.version)
		}
		section(m.path+" "+m.version+" ("+kind+")", strings.Join(texts, "\n\n"))
	}
	// npm: exactly the packages in the frontend bundle (written by
	// web/build.mjs); without a build, all packages of the lock file are checked
	var npmBad []string
	if bundled, ok := bundledNPM("web/.build/bundled-packages.json"); ok {
		for _, dir := range bundled {
			name, version, lic := npmMeta(filepath.Join("web", dir))
			if strings.HasPrefix(name, "@fontsource") {
				continue // font licenses (OFL) are added below
			}
			if lic == "" {
				// no license in package.json: the license file decides (one
				// file whose text is recognised, else it is reported)
				if t := licenseFiles(filepath.Join("web", dir)); len(t) == 1 {
					lic = classify(t[0])
				}
			}
			if !licenseAllowed(lic) {
				npmBad = append(npmBad, fmt.Sprintf("npm %s %s: %q", name, version, lic))
				continue
			}
			texts := licenseFiles(filepath.Join("web", dir))
			if len(texts) == 0 && lic == "MIT" {
				if holder := mitWithoutFile(name); holder != "" {
					texts = []string{mitText(holder)}
				}
			}
			if len(texts) == 0 {
				return fmt.Errorf("no license file found for npm %s %s", name, version)
			}
			if check {
				fmt.Printf("%-12s npm %s %s (bundled)\n", lic, name, version)
			}
			section("npm "+name+" "+version+" ("+lic+")", strings.Join(texts, "\n\n"))
		}
	} else if npmBad, err = checkNPM("web/package-lock.json", check); err != nil {
		return err
	}
	if check && len(npmBad) == 0 {
		// the check without a build (as in the lint job of the CI) reads the
		// lock file: run it here too, so a check after a build finds the same
		if npmBad, err = checkNPM("web/package-lock.json", false); err != nil {
			return err
		}
	}
	bad = append(bad, npmBad...)
	if len(bad) > 0 {
		return fmt.Errorf("licenses not allowed in the product (see LICENSING.md):\n  %s", strings.Join(bad, "\n  "))
	}
	if check {
		return nil
	}
	for _, f := range []struct{ name, file string }{
		{"Inter (font, via @fontsource-variable/inter)", "static/font-inter.txt"},
		{"Poppins (font, via @fontsource/poppins)", "static/font-poppins.txt"},
		{"Source Sans 3 (font, via @fontsource-variable/source-sans-3)", "static/font-source-sans-3.txt"},
		{"Unicode CLDR (names and keywords of the emoji, via emojibase-data; Unicode-3.0)", "static/unicode-cldr.txt"},
		{"DB-IP Lite (databases of IP ranges for the statistics; CC-BY-4.0)", "static/dbip-lite.txt"},
		{"Excalifont (font of the drawing, via @excalidraw/excalidraw)", "static/font-excalifont.txt"},
		{"Virgil (font of the drawing, via @excalidraw/excalidraw)", "static/font-virgil.txt"},
		{"Nunito (font of the drawing, via @excalidraw/excalidraw)", "static/font-nunito.txt"},
		{"Assistant (font of the drawing, via @excalidraw/excalidraw)", "static/font-assistant.txt"},
		{"Comic Shanns (font of the drawing, via @excalidraw/excalidraw; MIT)", "static/font-comic-shanns.txt"},
		{"JetBrains Mono (font of the drawing, via @fontsource/jetbrains-mono)", "static/font-jetbrains-mono.txt"},
	} {
		t, _ := static.ReadFile(f.file)
		section(f.name, string(t))
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil { // #nosec G301 -- repository directory, must be readable
		return err
	}
	return os.WriteFile(out, w.Bytes(), 0o644) // #nosec G306 -- repository file (third-party notices), must be readable
}

// licenseFiles returns LICENSE, COPYING and NOTICE files of a module directory.
func licenseFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := strings.ToUpper(e.Name())
		if e.IsDir() || !(strings.HasPrefix(n, "LICENSE") || strings.HasPrefix(n, "LICENCE") || strings.HasPrefix(n, "COPYING") || strings.HasPrefix(n, "NOTICE")) {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil { // #nosec G304 -- license files of Go modules (build tool)
			out = append(out, string(b))
		}
	}
	return out
}

// testOnly are npm packages that are never bundled (used when no build list
// exists, e.g. the license check of the backend CI job): the test tools and
// argparse, the option parser of the markdown-it command line tool.
var testOnly = map[string]bool{"axe-core": true, "playwright": true, "playwright-core": true, "argparse": true}

// notShipped are npm packages of the lock file that never reach the product,
// with the reason (checked where they would be bundled).
var notShipped = map[string]string{
	"elkjs": "replaced by a stub in web/build.mjs, which fails if it is bundled",
}

// mitWithoutFile names the copyright holder of npm packages that declare
// MIT in package.json but ship no license file (the drawing of the plugin
// content.drawing brings them), as their projects state it; the notice is
// the MIT text with that line. Others without a file stay an error.
func mitWithoutFile(name string) string {
	switch {
	case strings.HasPrefix(name, "@radix-ui/"):
		return "Copyright (c) 2022-present WorkOS (https://github.com/radix-ui/primitives)"
	case name == "@excalidraw/excalidraw":
		return "Copyright (c) Excalidraw (https://github.com/excalidraw/excalidraw)"
	case name == "react-remove-scroll-bar":
		return "Copyright (c) Anton Korzunov (https://github.com/theKashey/react-remove-scroll-bar)"
	}
	return ""
}

// mitText is the MIT License with a copyright line.
func mitText(holder string) string {
	return "MIT License\n\n" + holder + `

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
`
}

// knownLicense: packages without a license field in package.json, by the
// text of their license file (checked again when bundled: see classify).
var knownLicense = map[string]string{
	"khroma": "MIT",
	"fuzzy":  "MIT", // LICENSE-MIT (a dependency of Excalidraw)
}

// checkNPM checks the licenses of all npm packages of the lock file. Fonts
// (SIL Open Font License) are allowed; their texts are added from static/.
func checkNPM(lock string, verbose bool) ([]string, error) {
	b, err := os.ReadFile(lock) // #nosec G304 -- package-lock.json of the repository (build tool)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l struct {
		Packages map[string]struct {
			Version string `json:"version"`
			License any    `json:"license"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", lock, err)
	}
	var bad []string
	names := make([]string, 0, len(l.Packages))
	for k := range l.Packages {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if k == "" {
			continue
		}
		name := k[strings.LastIndex(k, "node_modules/")+len("node_modules/"):]
		p := l.Packages[k]
		lic, _ := p.License.(string)
		if lic == "" {
			lic = knownLicense[name]
		}
		ok := licenseAllowed(lic) || testOnly[name] || notShipped[name] != ""
		if !ok {
			bad = append(bad, fmt.Sprintf("npm %s %s: %q", name, p.Version, lic))
		} else if verbose {
			fmt.Printf("%-12s npm %s %s\n", lic, name, p.Version)
		}
	}
	return bad, nil
}

// licenseAllowed accepts allowed licenses, OFL for fonts and simple SPDX
// expressions like "MIT OR Apache-2.0".
func licenseAllowed(lic string) bool {
	if allowed[lic] || lic == "OFL-1.1" {
		return true
	}
	// all parts must be allowed ("(MIT AND Zlib)": code under both)
	if strings.Contains(lic, " AND ") && !strings.Contains(lic, " OR ") {
		for _, x := range strings.Split(strings.Trim(lic, "()"), " AND ") {
			if !allowed[strings.TrimSpace(x)] {
				return false
			}
		}
		return true
	}
	if strings.Contains(lic, " OR ") {
		for _, x := range strings.Split(strings.Trim(lic, "()"), " OR ") {
			if allowed[strings.TrimSpace(x)] {
				return true
			}
		}
	}
	return false
}

// bundledNPM reads the list of bundled npm package directories (relative to web/).
func bundledNPM(file string) ([]string, bool) {
	b, err := os.ReadFile(file) // #nosec G304 -- build output of the repository
	if err != nil {
		return nil, false
	}
	var list []string
	if json.Unmarshal(b, &list) != nil {
		return nil, false
	}
	return list, true
}

// npmMeta reads name, version and license of an npm package directory.
func npmMeta(dir string) (name, version, license string) {
	b, err := os.ReadFile(filepath.Join(dir, "package.json")) // #nosec G304 -- package of the repository's node_modules
	if err != nil {
		return filepath.Base(dir), "", ""
	}
	var p struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		License any    `json:"license"`
	}
	_ = json.Unmarshal(b, &p)
	license, _ = p.License.(string)
	return p.Name, p.Version, license
}

var allowed = map[string]bool{"MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true, "Apache-2.0": true, "ISC": true, "Zlib": true, "Unlicense": true, "CC0-1.0": true, "Unicode-3.0": true,
	// approved by the project owner on 11.12.2026 (CLAUDE.md, section 2)
	"0BSD": true, "MIT-0": true, "BlueOak-1.0.0": true, "Python-2.0": true, "BSL-1.0": true}

// classify recognises the common license texts (conservatively: anything
// unknown is reported and must be reviewed).
func classify(t string) string {
	t = strings.Join(strings.Fields(t), " ")
	has := func(s ...string) bool {
		for _, x := range s {
			if !strings.Contains(t, x) {
				return false
			}
		}
		return true
	}
	switch {
	case has("GNU AFFERO GENERAL PUBLIC LICENSE"):
		return "AGPL"
	case has("GNU LESSER GENERAL PUBLIC LICENSE"), has("GNU LIBRARY GENERAL PUBLIC LICENSE"):
		return "LGPL"
	case has("GNU GENERAL PUBLIC LICENSE"):
		return "GPL"
	case has("Server Side Public License"):
		return "SSPL"
	case has("Business Source License"):
		return "BUSL"
	case has("Mozilla Public License"):
		return "MPL-2.0"
	case has("Apache License", "Version 2.0"):
		return "Apache-2.0"
	case has("Permission is hereby granted, free of charge"):
		return "MIT"
	case has("Redistribution and use in source and binary forms", "Neither the name"), has("Redistribution and use in source and binary forms", "names of its contributors"):
		return "BSD-3-Clause"
	case has("Redistribution and use in source and binary forms"):
		return "BSD-2-Clause"
	case has("Permission to use, copy, modify, and/or distribute this software for any purpose"), has("Permission to use, copy, modify, and distribute this software for any purpose"):
		return "ISC"
	case has("This software is provided 'as-is'", "altered source versions must be plainly marked"):
		return "Zlib"
	case has("This is free and unencumbered software released into the public domain"):
		return "Unlicense"
	case has("CC0 1.0 Universal"):
		return "CC0-1.0"
	}
	return "unknown"
}
