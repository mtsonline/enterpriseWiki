package safe

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestDo(t *testing.T) {
	want := errors.New("plain")
	if err := Do(quiet, "plain", func() error { return want }); err != want {
		t.Fatalf("the error of f: %v", err)
	}
	err := Do(quiet, "work", func() error { panic("boom") })
	if err == nil || !strings.Contains(err.Error(), "work panicked: boom") {
		t.Fatalf("a panic: %v", err)
	}
}

// TestGo: a panic ends only the goroutine, and its deferred calls run.
func TestGo(t *testing.T) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	wg.Add(1)
	Go(quiet, "work", func() {
		defer wg.Done()
		mu.Lock()
		defer mu.Unlock()
		panic("boom")
	})
	wg.Wait()
	if !mu.TryLock() {
		t.Fatal("the lock was not released by the deferred call")
	}
	mu.Unlock()

	done := make(chan error, 1)
	GoErr(quiet, "copy", done, func() error { panic("boom") })
	if err := <-done; err == nil {
		t.Fatal("GoErr sent no error for a panic")
	}
	GoErr(quiet, "copy", done, func() error { return nil })
	if err := <-done; err != nil {
		t.Fatalf("GoErr: %v", err)
	}
}

// TestGoroutines finds go statements in the wiki that do not start
// through this package: a panic in them would end the whole process. An
// exception carries a comment "// safe: reason" on the line before.
func TestGoroutines(t *testing.T) {
	var bad []string
	for _, dir := range []string{"../../internal", "../../plugins"} {
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || p == "../../internal/safe" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			fs := token.NewFileSet()
			f, err := parser.ParseFile(fs, p, nil, parser.ParseComments)
			if err != nil {
				return err
			}
			excused := map[int]bool{}
			for _, cg := range f.Comments {
				for _, c := range cg.List {
					if strings.HasPrefix(c.Text, "// safe: ") && len(strings.TrimPrefix(c.Text, "// safe: ")) > 10 {
						excused[fs.Position(c.End()).Line+1] = true
					}
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if g, ok := n.(*ast.GoStmt); ok {
					if pos := fs.Position(g.Pos()); !excused[pos.Line] {
						bad = append(bad, pos.String())
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(bad) > 0 {
		t.Fatalf("go statements that a panic would take the wiki down with (use safe.Go or safe.GoErr, or explain with \"// safe: reason\" on the line before):\n%s", strings.Join(bad, "\n"))
	}
}
