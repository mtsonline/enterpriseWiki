// Package importtest writes import files (.ewikiimport) for tests, the way
// the import helper writes them: manifest.json first, then content.jsonl,
// report.json and files/<sha256>, with the checksums and counts in the
// manifest.
package importtest

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"strings"
)

// Sum is the SHA-256 of b in hex.
func Sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Write writes an import file with the lines of content.jsonl and the
// files (stored under their checksum) to path and returns its SHA-256.
// change may alter the manifest and the entries before they are written
// (to build broken files).
func Write(path string, lines []string, files [][]byte, change func(manifest map[string]any, entries map[string][]byte)) (string, error) {
	content := []byte(strings.Join(lines, "\n") + "\n")
	report := []byte(`{}`)
	entries := map[string][]byte{"content.jsonl": content, "report.json": report}
	var bytes int64
	for _, f := range files {
		entries["files/"+Sum(f)] = f
		bytes += int64(len(f))
	}
	counts := map[string]int64{}
	for _, l := range lines {
		var head struct {
			Kind string `json:"kind"`
		}
		_ = json.Unmarshal([]byte(l), &head)
		counts[head.Kind]++
	}
	entry := func(b []byte) map[string]any { return map[string]any{"sha256": Sum(b), "bytes": len(b)} }
	m := map[string]any{
		"format": "ewiki-import", "version": 1, "created_at": "2026-12-03T18:50:00Z",
		"tool":    map[string]any{"name": "ewiki-import-helper", "version": "0.6.0"},
		"source":  map[string]any{"system": "test", "format": "xml", "export_type": "space", "build": "1"},
		"wiki":    map[string]any{"capabilities": "x", "mapping": "y"},
		"counts":  counts,
		"entries": map[string]any{"content.jsonl": entry(content), "report.json": entry(report)},
		"files":   map[string]any{"count": len(files), "bytes": bytes},
		"needs":   []string{"type:core.html"}, "questions": []string{"users", "drafts"},
	}
	if change != nil {
		change(m, entries)
	}
	out, err := os.Create(path) // #nosec G304 -- a path of the test
	if err != nil {
		return "", err
	}
	z := zip.NewWriter(out)
	write := func(name string, b []byte) error {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err == nil {
			_, err = w.Write(b)
		}
		return err
	}
	man, err := json.Marshal(m)
	if err == nil {
		err = write("manifest.json", man)
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	// content.jsonl and report.json before the files, as the helper writes them
	sort.Slice(names, func(i, j int) bool {
		fi, fj := strings.HasPrefix(names[i], "files/"), strings.HasPrefix(names[j], "files/")
		if fi != fj {
			return fj
		}
		return names[i] < names[j]
	})
	for _, name := range names {
		if err == nil {
			err = write(name, entries[name])
		}
	}
	if err == nil {
		err = z.Close()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(path) // #nosec G304 -- a path of the test
	if err != nil {
		return "", err
	}
	return Sum(b), nil
}
