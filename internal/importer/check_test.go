package importer_test

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/importer"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// fakeEnv is a wiki with the types core.html and content.blog, the
// languages de and en and the macro toc. A page or a comment with "unsafe"
// in it would change when stored, a comment with "long" is refused.
type fakeEnv struct{ rejected string }

func (fakeEnv) Need(_ context.Context, need string) error {
	switch need {
	case "macro:toc", "type:core.html", "type:content.blog", "right:view":
		return nil
	}
	return errors.New("not available")
}

func (fakeEnv) CheckBody(_ context.Context, typ string, body json.RawMessage) error {
	if typ != "core.html" {
		return errors.New("unknown type")
	}
	if strings.Contains(string(body), "unsafe") {
		return fmt.Errorf("%w: unsafe", importer.ErrChanged)
	}
	return nil
}

func (fakeEnv) CheckComment(_ context.Context, src string) error {
	switch {
	case strings.Contains(src, "unsafe"):
		return fmt.Errorf("%w: unsafe", importer.ErrChanged)
	case strings.Contains(src, "long"):
		return errors.New("too long")
	}
	return nil
}

func (fakeEnv) ValidLang(lang string) bool { return lang == "de" || lang == "en" }

func (e fakeEnv) CheckFile(_ context.Context, name, _ string, _ int64, r io.Reader) error {
	if name == e.rejected {
		return errors.New("blocked type")
	}
	_, err := io.Copy(io.Discard, r)
	return err
}

var fileBody = []byte("hello")

func page(s string) *importfile.Body {
	return &importfile.Body{Format: importfile.FormatMarkdown, Source: s}
}

// goodLines is a small import file: a person, a space with a page in two
// versions and two languages, a blog, a file, a comment, a right.
func goodLines(sum string) []importfile.Line {
	return []importfile.Line{
		{Kind: "user", Ref: "u-1", Username: "anna", DisplayName: "Anna"},
		{Kind: "category", Ref: "c-1", Title: "Space"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", StartPage: true, CreatedBy: "u-1", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "element", Ref: "e-2", Category: "c-1", Type: "content.blog"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "de", Title: "Start", Body: page("Erste\n"), Author: "u-1", At: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Home", Body: page("First\n"), Author: "u-1"},
		{Kind: "revision", Element: "e-1", Number: 2, Lang: "en", Title: "Home", Body: page("## Second {#second}\n"), Author: "u-1"},
		{Kind: "revision", Element: "e-2", Number: 1, Title: "Blog", Body: &importfile.Body{Format: importfile.FormatConfig, Source: `{"category":"/.ewiki-import/ref/c-1"}`}},
		{Kind: "file", Ref: "f-1", Element: "e-1", Name: "a.txt", MediaType: "text/plain", Versions: []importfile.FileVersion{{Number: 1, SHA256: sum, Bytes: int64(len(fileBody))}}},
		{Kind: "comment", Ref: "k-1", Element: "e-1", Author: "u-1", Body: page("nice\n")},
		{Kind: "permission", Category: "c-1", Subject: "u-1", Rights: []string{"view"}},
		{Kind: "template", Category: "c-1", Name: "Meeting", Title: "Meeting", Body: page("## Agenda\n")},
		{Kind: "skipped", Reason: "no such macro", Source: &importfile.Source{Kind: "macro", ID: "jira"}},
	}
}

// build writes an import file with the one file of the test; change may
// alter the lines and the manifest before they are written.
func build(t *testing.T, change func(lines []importfile.Line, m *importfile.Manifest) []importfile.Line) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	sum, _, err := w.AddFile(strings.NewReader(string(fileBody)))
	if err != nil {
		t.Fatal(err)
	}
	m := &importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"macro:toc", "type:core.html"},
		Questions: []string{"users", "drafts"}, Losses: []importfile.Loss{{What: "a test loss", Count: 2}}}
	lines := goodLines(sum)
	if change != nil {
		lines = change(lines, m)
	}
	for i := range lines {
		if err := w.Add(&lines[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(m, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	return path, sumOf(t, path)
}

func sumOf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- a file of the test
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

var testLimits = importer.Limits{FileBytes: 1 << 20, LineBytes: 1 << 16, Entries: 100}

// open opens the import file at path for the test.
func open(t *testing.T, path, want string, lim importer.Limits) (*importer.Package, error) {
	t.Helper()
	f, err := os.Open(path) // #nosec G304 -- a file of the test
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return importer.Open(f, want, lim)
}

// dryRun opens and checks a file and returns its report.
func dryRun(t *testing.T, env importer.Env, path, want string) *importer.Report {
	t.Helper()
	p, err := open(t, path, want, testLimits)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := importer.Check(context.Background(), p, env, nil)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func codes(rep *importer.Report) []string {
	var out []string
	for _, p := range rep.Problems {
		out = append(out, p.Code)
	}
	return out
}

func TestCheckGoodFile(t *testing.T) {
	path, want := build(t, nil)
	rep := dryRun(t, fakeEnv{}, path, want)
	if !rep.OK() || rep.Counts["revision"] != 4 || len(rep.Losses) != 1 || !slices.Equal(rep.Questions, []string{"drafts", "users"}) {
		t.Fatalf("report of a good file: %+v", rep)
	}
}

// TestOpenRefuses: what is not built as the format says is refused before
// the wiki looks at the content.
func TestOpenRefuses(t *testing.T) {
	path, want := build(t, nil)
	t.Run("checksum of the file", func(t *testing.T) {
		if _, err := open(t, path, strings.Repeat("0", 64), testLimits); !errors.Is(err, importer.ErrStructure) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("not a checksum", func(t *testing.T) {
		if _, err := open(t, path, "x", testLimits); err == nil {
			t.Fatal("opened")
		}
	})
	t.Run("too many entries", func(t *testing.T) {
		if _, err := open(t, path, want, importer.Limits{FileBytes: 1 << 20, LineBytes: 1 << 16, Entries: 2}); !errors.Is(err, importer.ErrStructure) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a file larger than the limit", func(t *testing.T) {
		if _, err := open(t, path, want, importer.Limits{FileBytes: 2, LineBytes: 1 << 16, Entries: 100}); !errors.Is(err, importer.ErrStructure) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a foreign entry", func(t *testing.T) {
		foreign := filepath.Join(t.TempDir(), "b.ewikiimport")
		if err := addEntry(path, foreign, "../evil", []byte("x")); err != nil {
			t.Fatal(err)
		}
		if _, err := open(t, foreign, sumOf(t, foreign), testLimits); !errors.Is(err, importer.ErrStructure) {
			t.Fatalf("got %v", err)
		}
	})
	for name, change := range map[string]func([]importfile.Line, *importfile.Manifest) []importfile.Line{
		"a page as HTML": func(l []importfile.Line, _ *importfile.Manifest) []importfile.Line {
			l[4].Body = &importfile.Body{Format: "html", Source: "<p>x</p>"}
			return l
		},
		"a reference to nothing": func(l []importfile.Line, _ *importfile.Manifest) []importfile.Line {
			l[2].CreatedBy = "u-9"
			return l
		},
		"a gap in the versions": func(l []importfile.Line, _ *importfile.Manifest) []importfile.Line {
			l[6].Number = 3
			return l
		},
	} {
		t.Run(name, func(t *testing.T) {
			path, want := build(t, change)
			if _, err := open(t, path, want, testLimits); !errors.Is(err, importer.ErrStructure) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

// addEntry copies the zip at from to to with one more entry.
func addEntry(from, to, name string, data []byte) error {
	zr, err := zip.OpenReader(from)
	if err != nil {
		return err
	}
	defer zr.Close()
	out, err := os.Create(to) // #nosec G304 -- a file of the test
	if err != nil {
		return err
	}
	defer out.Close()
	zw := zip.NewWriter(out)
	for _, f := range zr.File {
		if err := zw.Copy(f); err != nil {
			return err
		}
	}
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		return err
	}
	return zw.Close()
}

// TestCheckFindsProblems: what only the wiki can tell is named, with its
// line.
func TestCheckFindsProblems(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func([]importfile.Line, *importfile.Manifest) []importfile.Line
		env    importer.Env
		code   string
	}{
		{"need", func(l []importfile.Line, m *importfile.Manifest) []importfile.Line {
			m.Needs = append(m.Needs, "block:import-missing")
			return l
		}, fakeEnv{}, "need"},
		{"element type", func(l []importfile.Line, _ *importfile.Manifest) []importfile.Line {
			l[3].Type = "content.unknown"
			return l
		}, fakeEnv{}, "type"},
		{"language", func(l []importfile.Line, _ *importfile.Manifest) []importfile.Line {
			l[4].Lang = "xx"
			return l
		}, fakeEnv{}, "lang"},
		{"a page storing would change", func(l []importfile.Line, _ *importfile.Manifest) []importfile.Line {
			l[6].Body = page("<p onclick=\"unsafe()\">x</p>\n")
			return l
		}, fakeEnv{}, "body_changed"},
		{"a template storing would change", func(l []importfile.Line, _ *importfile.Manifest) []importfile.Line {
			l[11].Body = page("unsafe\n")
			return l
		}, fakeEnv{}, "body_changed"},
		{"settings that are no object", func(l []importfile.Line, _ *importfile.Manifest) []importfile.Line {
			l[7].Body = &importfile.Body{Format: importfile.FormatConfig, Source: "[1]"}
			return l
		}, fakeEnv{}, "config"},
		{"a comment storing would change", func(l []importfile.Line, _ *importfile.Manifest) []importfile.Line {
			l[9].Body = page("<span onclick=\"unsafe()\">x</span>\n")
			return l
		}, fakeEnv{}, "comment_changed"},
		{"a comment the wiki refuses", func(l []importfile.Line, _ *importfile.Manifest) []importfile.Line {
			l[9].Body = page("long\n")
			return l
		}, fakeEnv{}, "comment"},
		{"a file the upload checks refuse", nil, fakeEnv{rejected: "a.txt"}, "file_rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, want := build(t, tc.change)
			rep := dryRun(t, tc.env, path, want)
			if !slices.Contains(codes(rep), tc.code) {
				t.Fatalf("want %s, got %+v", tc.code, rep.Problems)
			}
			if rep.Problems[0].Line == 0 && tc.code != "need" {
				t.Errorf("no line for %s", tc.code)
			}
		})
	}
}

func TestStructureReport(t *testing.T) {
	rep := importer.StructureReport(fmt.Errorf("%w: line 3: bad", importer.ErrStructure))
	if rep.OK() || rep.Problems[0].Code != "structure" || rep.Problems[0].Detail != "line 3: bad" {
		t.Fatalf("%+v", rep)
	}
}
