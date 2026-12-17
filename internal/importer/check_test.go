package importer_test

import (
	"context"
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
	"github.com/mtsonline/enterprisewiki/internal/importer/importtest"
)

// fakeEnv is a wiki with the type core.html (bodies are kept as they
// are, except a field "unsafe" that storing would drop), the languages de
// and en and the need "macro:toc".
type fakeEnv struct{ rejected string }

func (fakeEnv) Need(_ context.Context, need string) error {
	if need == "macro:toc" || need == "type:core.html" {
		return nil
	}
	return errors.New("missing")
}

func (fakeEnv) CheckBody(_ context.Context, typ string, body json.RawMessage) error {
	if typ != "core.html" {
		return errors.New("unknown type")
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return err
	}
	if _, ok := m["unsafe"]; ok {
		return fmt.Errorf("%w: the field unsafe", importer.ErrChanged)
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

// file is the content of a good import file.
var fileBody = []byte("hello")

func goodLines() []string {
	f := importtest.Sum(fileBody)
	return []string{
		`{"kind":"user","ref":"u:1","username":"anna","display_name":"Anna","source_key":"k1","active":true}`,
		`{"kind":"group","ref":"g:1","name":"team","members":["u:1"]}`,
		`{"kind":"category","ref":"s:1","titles":{"en":"Space"},"position":0,"source":{"type":"space","id":"1"},"archived":false}`,
		`{"kind":"property_definition","ref":"pd:1","category":"s:1","key":"owner","label":{"en":"Owner"},"type":"text"}`,
		`{"kind":"element","ref":"p:1","category":"s:1","type":"core.html","start_page":true,"position":0,"created_by":"u:1","created_at":"2025-01-02T03:04:05Z","source":{"type":"page","id":"9"},"state":"current","properties":{"owner":"Anna"}}`,
		`{"kind":"revision","element":"p:1","number":1,"lang":"en","title":"Home","body":{"format":"html","source":"<p>a</p>"},"author":"u:1","at":"2025-01-02T03:04:05Z","minor":false}`,
		`{"kind":"revision","element":"p:1","number":2,"lang":"en","title":"Home","body":{"format":"html","source":"<p>b</p>"},"author":"u:1","at":"2025-01-03T03:04:05Z","minor":true}`,
		`{"kind":"file","ref":"f:1","element":"p:1","name":"a.txt","media_type":"text/plain","versions":[{"number":1,"sha256":"` + f + `","bytes":5,"author":"u:1","at":"2025-01-02T03:04:05Z"}]}`,
		`{"kind":"comment","ref":"c:1","element":"p:1","author":"u:1","at":"2025-01-02T03:04:05Z","body":"nice","state":"open"}`,
		`{"kind":"permission","category":"s:1","subject":"g:1","rights":["view","edit"],"inherit":true}`,
		`{"kind":"watch","user":"u:1","element":"p:1"}`,
		`{"kind":"reaction","user":"u:1","element":"p:1","reaction":"👍"}`,
		`{"kind":"template","category":"s:1","name":"Meeting","lang":"en","title":"Meeting","type":"core.html","body":{"format":"html","source":""}}`,
		`{"kind":"redirect","from":"/display/X/Home","to":"p:1"}`,
		`{"kind":"skipped","source":{"type":"macro","id":"jira"},"reason":"no such macro"}`,
	}
}

// build writes an import file with the one file of the test.
func build(t *testing.T, lines []string, change func(m map[string]any, entries map[string][]byte)) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.ewikiimport")
	want, err := importtest.Write(path, lines, [][]byte{fileBody}, change)
	if err != nil {
		t.Fatal(err)
	}
	return path, want
}

var testLimits = importer.Limits{FileBytes: 1 << 20, LineBytes: 1 << 16, Entries: 100}

// dryRun opens and checks a file and returns the codes of its problems.
func dryRun(t *testing.T, env importer.Env, path, want string) []string {
	t.Helper()
	p, err := openPath(t, path, want)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := importer.Check(context.Background(), p, env, nil)
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, pr := range rep.Problems {
		codes = append(codes, pr.Code)
	}
	return codes
}

func TestCheckGoodFile(t *testing.T) {
	path, want := build(t, goodLines(), nil)
	if codes := dryRun(t, fakeEnv{}, path, want); len(codes) != 0 {
		t.Fatalf("problems in a good file: %v", codes)
	}
}

func TestOpenRefuses(t *testing.T) {
	for name, change := range map[string]func(m map[string]any, e map[string][]byte){
		"foreign entry":   func(_ map[string]any, e map[string][]byte) { e["../evil"] = []byte("x") },
		"file name":       func(_ map[string]any, e map[string][]byte) { e["files/abc"] = []byte("x") },
		"no report":       func(_ map[string]any, e map[string][]byte) { delete(e, "report.json") },
		"content changed": func(_ map[string]any, e map[string][]byte) { e["content.jsonl"] = append(e["content.jsonl"], ' ') },
		"version":         func(m map[string]any, _ map[string][]byte) { m["version"] = 2 },
		"unknown field":   func(m map[string]any, _ map[string][]byte) { m["signature"] = "x" },
		"question":        func(m map[string]any, _ map[string][]byte) { m["questions"] = []string{"everything"} },
		"file count":      func(m map[string]any, _ map[string][]byte) { m["files"] = map[string]any{"count": 2} },
	} {
		t.Run(name, func(t *testing.T) {
			path, want := build(t, goodLines(), change)
			if _, err := openPath(t, path, want); err == nil {
				t.Fatal("opened")
			}
		})
	}
	t.Run("checksum of the file", func(t *testing.T) {
		path, _ := build(t, goodLines(), nil)
		if _, err := openPath(t, path, importtest.Sum([]byte("other"))); err == nil {
			t.Fatal("opened")
		}
	})
}

func TestCheckFindsProblems(t *testing.T) {
	good := goodLines()
	with := func(i int, l string) []string {
		out := append([]string{}, good...)
		out[i] = l
		return out
	}
	for _, tc := range []struct {
		name  string
		lines []string
		env   importer.Env
		code  string
	}{
		{"unknown field", with(0, `{"kind":"user","ref":"u:1","username":"anna","source_key":"k","active":true,"admin":true}`), fakeEnv{}, "schema"},
		{"unknown kind", append(append([]string{}, good...), `{"kind":"macro"}`), fakeEnv{}, "kind"},
		{"order of kinds", append(append([]string{}, good...), `{"kind":"user","ref":"u:2","username":"b","source_key":"k2","active":true}`), fakeEnv{}, "order"},
		{"ref unknown", with(1, `{"kind":"group","ref":"g:1","name":"team","members":["u:9"]}`), fakeEnv{}, "ref"},
		{"body changed", with(5, `{"kind":"revision","element":"p:1","number":1,"lang":"en","title":"Home","body":{"format":"html","source":"<p>a</p>","unsafe":1},"author":"u:1","at":"2025-01-02T03:04:05Z","minor":false}`), fakeEnv{}, "body_changed"},
		{"revision number", with(6, strings.Replace(good[6], `"number":2`, `"number":1`, 1)), fakeEnv{}, "revision_number"},
		{"language", with(5, strings.Replace(good[5], `"lang":"en"`, `"lang":"xx"`, 1)), fakeEnv{}, "lang"},
		{"property", with(4, strings.Replace(good[4], `"owner"`, `"other"`, 1)), fakeEnv{}, "property"},
		{"rights", with(9, strings.Replace(good[9], `"edit"`, `"admin"`, 1)), fakeEnv{}, "right"},
		{"file rejected", good, fakeEnv{rejected: "a.txt"}, "file_rejected"},
		{"need", good, needless{}, "need"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, want := build(t, tc.lines, nil)
			codes := dryRun(t, tc.env, path, want)
			if !slices.Contains(codes, tc.code) {
				t.Fatalf("want %s, got %v", tc.code, codes)
			}
		})
	}
	t.Run("count", func(t *testing.T) {
		path, want := build(t, good, func(m map[string]any, _ map[string][]byte) { m["counts"].(map[string]int64)["element"] = 2 })
		if codes := dryRun(t, fakeEnv{}, path, want); !slices.Contains(codes, "count") {
			t.Fatalf("got %v", codes)
		}
	})
	t.Run("unused file", func(t *testing.T) {
		path, want := build(t, good[:7], nil)
		if codes := dryRun(t, fakeEnv{}, path, want); !slices.Contains(codes, "file_unused") {
			t.Fatalf("got %v", codes)
		}
	})
	t.Run("element without revision", func(t *testing.T) {
		lines := append(append([]string{}, good[:5]...), good[7:]...)
		path, want := build(t, lines, nil)
		if codes := dryRun(t, fakeEnv{}, path, want); !slices.Contains(codes, "no_revision") {
			t.Fatalf("got %v", codes)
		}
	})
}

// needless is a wiki that lacks every need.
type needless struct{ fakeEnv }

func (needless) Need(context.Context, string) error { return errors.New("missing") }

// openPath opens the import file at path for the test.
func openPath(t *testing.T, path, want string) (*importer.Package, error) {
	f, err := os.Open(path) // #nosec G304 -- a file of the test
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return importer.Open(f, want, testLimits)
}
