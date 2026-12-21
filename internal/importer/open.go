// Package importer is the wiki's side of the full import (plan-import-
// technik.md): it opens an import file (.ewikiimport, the format of
// internal/importfile and docs/*/developer/import-file.md), checks its
// structure with the same Verify the import helper uses, and then runs the
// checks only the wiki can make (Check): what the file needs, every page
// as the wiki would store it, every file as an upload. The file is foreign
// input: nothing in it is trusted, whatever its checksums say. This
// package only reads; writing the content is the next step of the plan.
package importer

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"regexp"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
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

// Package is an import file whose structure is checked.
type Package struct {
	Manifest *importfile.Manifest
	content  *zip.File
	files    map[string]*zip.File // by SHA-256
	limits   Limits
}

// sha256Hex is a SHA-256 in lower case hex.
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ErrStructure marks an import file that is not built as the format
// says (the message names the first fault).
var ErrStructure = errors.New("the import file is not built correctly")

// Open checks the import file f: the SHA-256 of the whole file against
// want (given by whoever brings the file, so that a file changed on the
// way is refused before anything else is read), the bounds of the wiki
// on the zip (entries, size of every file) and then everything
// importfile.VerifyReader checks: manifest, checksums of every entry and
// file, form, order and references of every line, counts. f stays open
// for the Package; the caller closes it after the Package.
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
		return nil, fmt.Errorf("%w: the checksum of the file does not match, it changed on the way", ErrStructure)
	}
	z, err := zip.NewReader(f, size)
	if err != nil {
		return nil, fmt.Errorf("%w: not a zip file: %v", ErrStructure, err)
	}
	if len(z.File) > lim.Entries {
		return nil, fmt.Errorf("%w: more than %d entries", ErrStructure, lim.Entries)
	}
	p := &Package{files: map[string]*zip.File{}, limits: lim}
	for _, e := range z.File {
		switch {
		case e.Name == importfile.ContentName:
			p.content = e
		case len(e.Name) == len(importfile.FilesDir)+64 && e.Name[:len(importfile.FilesDir)] == importfile.FilesDir:
			// the declared size bounds what is read: archive/zip refuses
			// more bytes than the header names
			if entrySize(e) > lim.FileBytes {
				return nil, fmt.Errorf("%w: the file %s is larger than %d bytes", ErrStructure, e.Name, lim.FileBytes)
			}
			p.files[e.Name[len(importfile.FilesDir):]] = e
		}
	}
	m, err := importfile.VerifyReader(f, size, lim.LineBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStructure, err)
	}
	if p.content == nil {
		return nil, fmt.Errorf("%w: %s is missing", ErrStructure, importfile.ContentName)
	}
	p.Manifest = m
	return p, nil
}

// OpenFile opens a file of files/ by its checksum.
func (p *Package) OpenFile(sum string) (io.ReadCloser, int64, error) {
	f, ok := p.files[sum]
	if !ok {
		return nil, 0, fmt.Errorf("the file %s is not in the import file", sum)
	}
	r, err := f.Open()
	return r, entrySize(f), err
}

// entrySize is the declared size of a zip entry as int64; a size beyond
// what int64 holds counts as the largest one (it is refused by every limit).
func entrySize(f *zip.File) int64 {
	if f.UncompressedSize64 > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(f.UncompressedSize64) // #nosec G115 -- checked against math.MaxInt64 above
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

// Lines reads content.jsonl line by line and hands each line with its
// number to fn (fn may stop with an error). Open checked the form, order
// and references of the lines before; a line that no longer reads is an
// error (the file changed). progress is told how much was read (may be
// nil).
func (p *Package) Lines(ctx context.Context, progress func(done, total int64), fn func(n int, l *importfile.Line) error) error {
	r, err := p.content.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	cr := &countReader{r: r}
	sc := bufio.NewScanner(cr)
	sc.Buffer(make([]byte, 64<<10), p.limits.LineBytes)
	total := entrySize(p.content)
	n := 0
	for sc.Scan() {
		n++
		if err := ctx.Err(); err != nil {
			return err
		}
		if progress != nil {
			progress(cr.n, total)
		}
		var l importfile.Line
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return fmt.Errorf("line %d changed after the check: %w", n, err)
		}
		if err := fn(n, &l); err != nil {
			return err
		}
	}
	return sc.Err()
}
