package app

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestTarDir: the backup holds the plugin's files and folders, never what
// a link of the plugin points to (the plugin writes into its directory and
// could set one there).
func TestTarDir(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "plugin")
	secret := filepath.Join(base, "secret.txt")
	for p, c := range map[string]string{"a.txt": "A", "sub/b.txt": "BB"} {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(secret, []byte("not the plugin's"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(base, filepath.Join(dir, "up")); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(base, "backup.tar")
	if ok, err := tarDir(dir, out); err != nil || !ok {
		t.Fatalf("tarDir: %v %v", ok, err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var names []string
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
	slices.Sort(names)
	if want := []string{"a.txt", "sub", "sub/b.txt"}; !slices.Equal(names, want) {
		t.Fatalf("backup holds %v, want %v", names, want)
	}
	if ok, err := tarDir(filepath.Join(base, "none"), filepath.Join(base, "none.tar")); ok || err != nil {
		t.Fatalf("no directory: %v %v", ok, err)
	}
}
