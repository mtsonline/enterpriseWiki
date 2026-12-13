package sdkhost

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoUmask: no code of the wiki changes the process-wide umask. A
// change for one socket also applies to every file and directory other
// goroutines create at that moment, and two overlapping changes can leave
// it changed for good (directories without the x bit: uploads failed with
// "permission denied"). Sockets get their mode in a private directory.
func TestNoUmask(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", "testdata", "web":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p) // #nosec G304 -- a file of the repository
		if err != nil {
			return err
		}
		if strings.Contains(string(b), "Umask(") {
			t.Errorf("%s changes the umask of the whole process", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
