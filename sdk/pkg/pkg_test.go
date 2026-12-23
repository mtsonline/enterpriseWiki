package pkg

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const manifest = "id: acme.board\nversion: 1.0.0\n"

// layout writes a plugin's directory for PackDir.
func layout(t *testing.T, extra map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"plugin.yaml":                manifest,
		"bin/linux-amd64/acme.board": "\x7fELF program",
		"migrations/0001_cards.sql":  "CREATE TABLE cards (id int);",
		"locales/de.json":            `{"x": "y"}`,
		"sbom.cdx.json":              `{"bomFormat": "CycloneDX"}`,
		"LICENSES/Apache-2.0.txt":    "Apache License",
	}
	for k, v := range extra {
		files[k] = v
	}
	for p, content := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func pack(t *testing.T, dir string) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := PackDir(dir, &b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestPackRead: a packed plugin reads back with every file, its sums and
// the program executable; packing twice gives the same bytes.
func TestPackRead(t *testing.T) {
	dir := layout(t, nil)
	data := pack(t, dir)
	if !bytes.Equal(data, pack(t, dir)) {
		t.Fatal("packing is not reproducible")
	}
	got := map[string]string{}
	exec := map[string]bool{}
	p, err := Read(bytes.NewReader(data), DefaultLimits(), func(path string, size int64, executable bool, r io.Reader) error {
		b, err := io.ReadAll(r)
		got[path], exec[path] = string(b), executable
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(p.Manifest) != manifest || len(p.Paths()) != 6 || got["migrations/0001_cards.sql"] != "CREATE TABLE cards (id int);" {
		t.Fatalf("package %v, files %v", p.Paths(), got)
	}
	if !exec["bin/linux-amd64/acme.board"] || exec["sbom.cdx.json"] {
		t.Fatalf("executable %v", exec)
	}
	if _, err := Read(bytes.NewReader(data), DefaultLimits(), nil); err != nil {
		t.Fatalf("without a sink: %v", err)
	}
	// a file outside the layout is refused when packing, not left out
	if err := PackDir(layout(t, map[string]string{"notes.txt": "x"}), io.Discard); err == nil {
		t.Fatal("a file outside the layout was packed")
	}
}

// entry is one file of a hand-made archive.
type entry struct {
	name    string
	body    string
	typ     byte
	link    string
	rawSums bool // body is MANIFEST.sha256 as given
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// archive makes a package by hand: MANIFEST.sha256 lists the given files
// (sorted as written) unless an entry gives it.
func archive(entries []entry) []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	var sums strings.Builder
	own := false
	for _, e := range entries {
		if e.rawSums {
			own = true
		}
	}
	if !own {
		var lines []string
		for _, e := range entries {
			if e.typ == 0 || e.typ == tar.TypeReg {
				lines = append(lines, SumsLine(sum(e.body), e.name))
			}
		}
		sort.Slice(lines, func(i, j int) bool { return strings.Fields(lines[i])[1] < strings.Fields(lines[j])[1] })
		for _, l := range lines {
			sums.WriteString(l)
		}
		write(tw, entry{name: ManifestSums, body: sums.String()})
	}
	for _, e := range entries {
		write(tw, e)
	}
	_ = tw.Close()
	return b.Bytes()
}

func write(tw *tar.Writer, e entry) {
	if e.rawSums {
		e.name = ManifestSums
	}
	typ := e.typ
	if typ == 0 {
		typ = tar.TypeReg
	}
	size := int64(len(e.body))
	if typ != tar.TypeReg {
		size = 0
	}
	_ = tw.WriteHeader(&tar.Header{Typeflag: typ, Name: e.name, Linkname: e.link, Mode: 0o644, Size: size})
	if size > 0 {
		_, _ = tw.Write([]byte(e.body))
	}
}

var base = []entry{{name: "plugin.yaml", body: manifest}, {name: "bin/linux-amd64/acme.board", body: "prog"}}

// TestReadRefuses: everything outside the rules is refused, with
// ErrInvalid.
func TestReadRefuses(t *testing.T) {
	small := Limits{Files: 4, FileBytes: 200, Bytes: 400}
	sums := SumsLine(sum("prog"), "bin/linux-amd64/acme.board") + SumsLine(sum(manifest), "plugin.yaml")
	cases := map[string][]byte{
		"not tar": []byte("PK\x03\x04 a zip"),
		"empty":   archive(nil)[:0],
		"no sums first": func() []byte {
			var b bytes.Buffer
			tw := tar.NewWriter(&b)
			write(tw, base[0])
			_ = tw.Close()
			return b.Bytes()
		}(),
		"manifest not second": archive([]entry{base[1], base[0]}),
		"path traversal":      archive(append(base[:2:2], entry{name: "../../etc/passwd", body: "x"})),
		"absolute path":       archive(append(base[:2:2], entry{name: "/etc/passwd", body: "x"})),
		"dot segment":         archive(append(base[:2:2], entry{name: "locales/../plugin.yaml", body: "x"})),
		"symlink":             archive(append(base[:2:2], entry{name: "LICENSES/x", typ: tar.TypeSymlink, link: "/etc/passwd"})),
		"hard link":           archive(append(base[:2:2], entry{name: "LICENSES/x", typ: tar.TypeLink, link: "plugin.yaml"})),
		"device":              archive(append(base[:2:2], entry{name: "LICENSES/x", typ: tar.TypeChar})),
		"foreign directory":   archive(append(base[:2:2], entry{name: "etc/", typ: tar.TypeDir})),
		"outside the layout":  archive(append(base[:2:2], entry{name: "run.sh", body: "x"})),
		"no program":          archive(base[:1]),
		"twice":               archive(append(base[:2:2], base[1])),
		"wrong sum": archive([]entry{{rawSums: true, body: SumsLine(sum("prog"), "bin/linux-amd64/acme.board") + SumsLine(sum("other"), "plugin.yaml")},
			base[0], base[1]}),
		"not listed":     archive([]entry{{rawSums: true, body: SumsLine(sum(manifest), "plugin.yaml")}, base[0], base[1]}),
		"listed missing": archive([]entry{{rawSums: true, body: sums + SumsLine(sum("x"), "sbom.cdx.json")}, base[0], base[1]}),
		"unsorted sums": archive([]entry{{rawSums: true, body: SumsLine(sum(manifest), "plugin.yaml") + SumsLine(sum("prog"), "bin/linux-amd64/acme.board")},
			base[0], base[1]}),
		"bad sums line":     archive([]entry{{rawSums: true, body: sum(manifest) + " plugin.yaml\n"}, base[0], base[1]}),
		"sums lists itself": archive([]entry{{rawSums: true, body: SumsLine(sum("x"), ManifestSums) + sums}, base[0], base[1]}),
		"second sums file":  archive(append(base[:2:2], entry{name: ManifestSums, body: sums})),
		"too many files":    archive(append(base[:2:2], entry{name: "LICENSES/a", body: "a"}, entry{name: "LICENSES/b", body: "b"})),
		"file too large":    archive(append(base[:2:2], entry{name: "LICENSES/a", body: strings.Repeat("a", 201)})),
		"package too large": archive(append(base[:2:2], entry{name: "LICENSES/a", body: strings.Repeat("a", 200)})),
	}
	for name, data := range cases {
		if _, err := Read(bytes.NewReader(data), small, nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Read(bytes.NewReader(archive(base)), small, nil); err != nil {
		t.Fatalf("the base package: %v", err)
	}
}

// FuzzRead: no input makes the reader panic, hang or accept a file that is
// not listed with its sum.
func FuzzRead(f *testing.F) {
	f.Add(archive(base))
	f.Add(archive(append(base[:2:2], entry{name: "LICENSES/a", body: "a"})))
	f.Add([]byte("not a tar"))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := Read(bytes.NewReader(data), Limits{Files: 20, FileBytes: 1 << 16, Bytes: 1 << 18}, func(path string, size int64, _ bool, r io.Reader) error {
			_, err := io.Copy(io.Discard, r)
			return err
		})
		if err != nil {
			return
		}
		for path := range p.Sizes {
			if _, ok := p.Sums[path]; !ok || !allowed(path) {
				t.Fatalf("accepted %q", path)
			}
		}
	})
}

// TestAllowedUIScripts: a package may bring scripts of views (ui/<name>.js),
// nothing else below ui/.
func TestAllowedUIScripts(t *testing.T) {
	for path, want := range map[string]bool{
		"ui/board.js": true, "ui/a-1.js": true,
		"ui/Board.js": false, "ui/board.mjs": false, "ui/x/board.js": false, "ui/../plugin.yaml": false, "ui/.js": false,
	} {
		if got := allowed(path); got != want {
			t.Errorf("allowed(%q) = %v, want %v", path, got, want)
		}
	}
	if !reDir.MatchString("ui/") {
		t.Error("the directory ui/ is not allowed")
	}
}

// TestCheckUIScripts: every script the manifest names is in the package,
// and the package holds no script the manifest does not name.
func TestCheckUIImages(t *testing.T) {
	p := &Package{Sums: map[string]string{"ui/images/logo.png": "x", "plugin.yaml": "y"}}
	if !allowed("ui/images/logo.png") || !allowed("ui/images/a-b.webp") || allowed("ui/images/logo.svg") || allowed("ui/images/sub/logo.png") {
		t.Fatal("the layout of pictures")
	}
	if err := p.CheckUIImages([]string{"ui/images/logo.png"}); err != nil {
		t.Fatal(err)
	}
	if err := p.CheckUIImages([]string{"ui/images/logo.png", "ui/images/other.png"}); err == nil {
		t.Error("a missing picture was not refused")
	}
	if err := p.CheckUIImages(nil); err == nil {
		t.Error("a picture the manifest does not name was not refused")
	}
}

func TestCheckUIScripts(t *testing.T) {
	p := &Package{Sums: map[string]string{"ui/board.js": "x", "plugin.yaml": "y"}}
	if err := p.CheckUIScripts([]string{"ui/board.js"}); err != nil {
		t.Fatal(err)
	}
	if err := p.CheckUIScripts([]string{"ui/board.js", "ui/other.js"}); err == nil {
		t.Error("a missing script was not refused")
	}
	if err := p.CheckUIScripts(nil); err == nil {
		t.Error("a script the manifest does not name was not refused")
	}
}
