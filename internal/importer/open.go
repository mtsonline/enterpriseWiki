package importer

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"regexp"
	"strings"
)

// Limits bound what an import file may hold (the expert settings of the
// wiki fill them).
type Limits struct {
	// FileBytes is the largest file of files/; LineBytes the largest line
	// of content.jsonl; Entries the most entries of the zip.
	FileBytes int64
	LineBytes int
	Entries   int
}

// Package is an import file whose structure and checksums are checked.
type Package struct {
	Manifest Manifest
	zip      *zip.Reader
	content  *zip.File
	report   *zip.File
	files    map[string]*zip.File // by SHA-256
	limits   Limits
}

// manifestLimit bounds manifest.json.
const manifestLimit = 1 << 20

// fileName is the name of a file entry: files/<sha256 in lower case hex>.
var fileName = regexp.MustCompile(`^files/[0-9a-f]{64}$`)

// sha256Hex is a SHA-256 in lower case hex.
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Open checks the import file f: the SHA-256 of the whole file against
// want (given by whoever brings the file, so that a file changed on the
// way is refused before anything is read), the names and sizes of its
// entries, manifest.json as the first entry and the checksums of
// content.jsonl and report.json. The files under files/ are checked when
// they are read (their name is their checksum). f stays open for the
// Package; the caller closes it after the Package.
func Open(f *os.File, want string, lim Limits) (*Package, error) {
	if !sha256Hex.MatchString(want) {
		return nil, errors.New("the checksum of the file must be a SHA-256 in hex")
	}
	h := sha256.New()
	size, err := io.Copy(h, io.NewSectionReader(f, 0, 1<<62))
	if err != nil {
		return nil, err
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return nil, errors.New("the checksum of the file does not match: it changed on the way")
	}
	z, err := zip.NewReader(f, size)
	if err != nil {
		return nil, fmt.Errorf("not a zip file: %w", err)
	}
	p := &Package{zip: z, files: map[string]*zip.File{}, limits: lim}
	if err := p.index(); err != nil {
		return nil, err
	}
	return p, nil
}

// index checks the entries of the zip and reads the manifest.
func (p *Package) index() error {
	entries := p.zip.File
	if len(entries) == 0 || entries[0].Name != "manifest.json" {
		return errors.New("manifest.json must be the first entry")
	}
	if len(entries) > p.limits.Entries {
		return fmt.Errorf("more than %d entries", p.limits.Entries)
	}
	seen := map[string]bool{}
	for _, f := range entries {
		switch {
		case seen[f.Name]:
			return fmt.Errorf("the entry %q stands twice", f.Name)
		case f.Mode()&os.ModeType != 0:
			return fmt.Errorf("the entry %q is not a plain file", f.Name)
		case f.Method != zip.Store && f.Method != zip.Deflate:
			return fmt.Errorf("the entry %q uses an unknown compression", f.Name)
		}
		seen[f.Name] = true
		switch {
		case f.Name == "manifest.json":
		case f.Name == "content.jsonl":
			p.content = f
		case f.Name == "report.json":
			p.report = f
		case fileName.MatchString(f.Name):
			if f.UncompressedSize64 > uint64(p.limits.FileBytes) {
				return fmt.Errorf("the file %s is larger than %d bytes", f.Name, p.limits.FileBytes)
			}
			p.files[strings.TrimPrefix(f.Name, "files/")] = f
		default:
			return fmt.Errorf("the entry %q is not part of the format", f.Name)
		}
	}
	if p.content == nil || p.report == nil {
		return errors.New("content.jsonl and report.json are required")
	}
	r, err := entries[0].Open()
	if err != nil {
		return err
	}
	defer r.Close()
	dec := json.NewDecoder(io.LimitReader(r, manifestLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p.Manifest); err != nil {
		return fmt.Errorf("manifest.json: %w", err)
	}
	m := &p.Manifest
	switch {
	case m.Format != Format || m.Version != Version:
		return fmt.Errorf("not an import file of version %d (format %q, version %d)", Version, m.Format, m.Version)
	case m.Files.Count != int64(len(p.files)):
		return fmt.Errorf("the manifest names %d files, the file holds %d", m.Files.Count, len(p.files))
	}
	for _, q := range m.Questions {
		if !knownQuestions[q] {
			return fmt.Errorf("the manifest asks the unknown question %q", q)
		}
	}
	for _, f := range []*zip.File{p.content, p.report} {
		e, ok := m.Entries[f.Name]
		if !ok {
			return fmt.Errorf("the manifest has no checksum of %s", f.Name)
		}
		if err := checkEntry(f, e); err != nil {
			return err
		}
	}
	return nil
}

// checkEntry reads an entry once and compares its size and SHA-256.
func checkEntry(f *zip.File, e Entry) error {
	if int64(f.UncompressedSize64) != e.Bytes {
		return fmt.Errorf("%s has %d bytes, the manifest says %d", f.Name, f.UncompressedSize64, e.Bytes)
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(r, e.Bytes+1)); err != nil {
		return fmt.Errorf("%s: %w", f.Name, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(e.SHA256) {
		return fmt.Errorf("the checksum of %s does not match the manifest", f.Name)
	}
	return nil
}

// OpenFile opens a file of files/ by its checksum; the caller checks
// what it reads with CheckFile.
func (p *Package) OpenFile(sum string) (io.ReadCloser, int64, error) {
	f, ok := p.files[sum]
	if !ok {
		return nil, 0, fmt.Errorf("the file %s is not in the import file", sum)
	}
	r, err := f.Open()
	return r, int64(f.UncompressedSize64), err
}

// hashReader computes the SHA-256 of what is read through it.
type hashReader struct {
	r io.Reader
	h hash.Hash
}

func newHashReader(r io.Reader) *hashReader { return &hashReader{r: r, h: sha256.New()} }

func (h *hashReader) Read(b []byte) (int, error) {
	n, err := h.r.Read(b)
	h.h.Write(b[:n])
	return n, err
}

// sum is the SHA-256 of what was read, in hex.
func (h *hashReader) sum() string { return hex.EncodeToString(h.h.Sum(nil)) }
