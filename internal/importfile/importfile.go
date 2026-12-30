// Package importfile checks the file the wiki imports: one zip with a
// manifest, every object as a line of JSON and every file once under its
// SHA-256 sum. The format and its writer are in sdk/importfile; an adapter
// (for example the one for Confluence) turns an export into lines.
//
// The file holds content and personal data. It is created with the mode
// 0600 and must never be put into a repository.
package importfile

import (
	"archive/zip"
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mtsonline/enterprisewiki/sdk/importfile"
)

// The format and its writer live in the SDK (sdk/importfile, Apache-2.0),
// so that SDK plugins and the import helper write the same file; this
// package checks it (Verify) and keeps the helpers of the wiki's side.

// Format and Version identify the format in the manifest.
const (
	Format  = importfile.Format
	Version = importfile.Version
)

// Names of the entries of the zip.
const (
	ManifestName = importfile.ManifestName
	ContentName  = importfile.ContentName
	ReportName   = importfile.ReportName
	FilesDir     = importfile.FilesDir
)

// RefPrefix starts the addresses inside bodies the wiki replaces.
const RefPrefix = importfile.RefPrefix

// Blocks that only exist inside an import file.
const (
	BlockMissing       = importfile.BlockMissing
	BlockRawHTML       = importfile.BlockRawHTML
	BlockCommentAnchor = importfile.BlockCommentAnchor
)

// Limits of addresses.
const (
	MaxAddresses      = importfile.MaxAddresses
	MaxAddressPattern = importfile.MaxAddressPattern
)

// The types of the format (see sdk/importfile).
type (
	Manifest    = importfile.Manifest
	Address     = importfile.Address
	Tool        = importfile.Tool
	Wiki        = importfile.Wiki
	Entry       = importfile.Entry
	Files       = importfile.Files
	Loss        = importfile.Loss
	Body        = importfile.Body
	FileVersion = importfile.FileVersion
	Property    = importfile.Property
	Variable    = importfile.Variable
	Source      = importfile.Source
	Line        = importfile.Line
	Writer      = importfile.Writer
)

// Kinds are the kinds of lines in the order they must appear.
var Kinds = importfile.Kinds

// CheckAddress checks a form of old addresses (see sdk/importfile).
func CheckAddress(a Address) error { return importfile.CheckAddress(a) }

// Create starts a new import file (see sdk/importfile).
func Create(path string) (*Writer, error) { return importfile.Create(path) }

func kindIndex(kind string) int { return importfile.KindIndex(kind) }

// ErrInvalid is wrapped by every error Verify finds in a file.
var ErrInvalid = errors.New("import file is not valid")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

// Verify reads an import file completely and checks everything a reader
// can check without the wiki: the manifest, the checksums of every entry
// and every file, the form and order of the lines, that every reference
// names an earlier line and every file version a stored file, and that the
// counts are those of the manifest. maxLine limits one line.
func Verify(path string, maxLine int) (*Manifest, error) {
	f, err := os.Open(path) // #nosec G304 -- the path is given by the person running the tool
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return VerifyReader(f, st.Size(), maxLine)
}

// VerifyReader is Verify for an import file the caller has opened (the
// wiki opens a file below its import folder through os.Root).
func VerifyReader(r io.ReaderAt, size int64, maxLine int) (*Manifest, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, invalid("%v", err)
	}
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		name := f.Name
		ok := name == ManifestName || name == ContentName || name == ReportName ||
			strings.HasPrefix(name, FilesDir) && len(name) == len(FilesDir)+64 && !strings.ContainsAny(name[len(FilesDir):], "/\\.")
		if !ok || entries[name] != nil {
			return nil, invalid("unexpected or double entry %q", name)
		}
		entries[name] = f
	}
	var m Manifest
	if err := readJSON(entries[ManifestName], 16<<20, &m); err != nil {
		return nil, invalid("manifest: %v", err)
	}
	if m.Format != Format || m.Version != Version {
		return nil, invalid("format %q version %d", m.Format, m.Version)
	}
	if len(m.Addresses) > MaxAddresses {
		return nil, invalid("at most %d forms of old addresses", MaxAddresses)
	}
	for _, a := range m.Addresses {
		if err := CheckAddress(a); err != nil {
			return nil, invalid("%v", err)
		}
	}
	for name, e := range m.Entries {
		sum, size, err := sumOf(entries[name])
		if err != nil || sum != e.SHA256 || size != e.Bytes {
			return nil, invalid("entry %s does not match the manifest", name)
		}
	}
	if _, ok := m.Entries[ContentName]; !ok {
		return nil, invalid("the manifest does not name %s", ContentName)
	}
	files, bytes := 0, int64(0)
	for name, f := range entries {
		if !strings.HasPrefix(name, FilesDir) {
			continue
		}
		sum, size, err := sumOf(f)
		if err != nil || sum != name[len(FilesDir):] {
			return nil, invalid("file %s does not have this checksum", name)
		}
		files++
		bytes += size
	}
	if files != m.Files.Count || bytes != m.Files.Bytes {
		return nil, invalid("files: %d with %d bytes, the manifest says %d with %d", files, bytes, m.Files.Count, m.Files.Bytes)
	}

	rc, err := entries[ContentName].Open()
	if err != nil {
		return nil, invalid("%v", err)
	}
	defer rc.Close()
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 0, 1<<16), maxLine)
	refs := map[string]string{} // ref -> kind
	counts := map[string]int{}
	last, n := 0, 0
	revs := revisions{done: map[string]bool{}}
	for sc.Scan() {
		n++
		var l Line
		dec := json.NewDecoder(strings.NewReader(sc.Text()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&l); err != nil {
			return nil, invalid("line %d: %v", n, err)
		}
		idx := kindIndex(l.Kind)
		if idx < last {
			return nil, invalid("line %d: kind %q is out of order", n, l.Kind)
		}
		last = idx
		counts[l.Kind]++
		if err := checkLine(&l, refs, entries); err != nil {
			return nil, invalid("line %d (%s): %v", n, l.Kind, err)
		}
		if l.Kind == "revision" {
			if err := revs.next(&l); err != nil {
				return nil, invalid("line %d (revision): %v", n, err)
			}
		}
		if l.Ref != "" {
			if refs[l.Ref] != "" {
				return nil, invalid("line %d: ref %q is used twice", n, l.Ref)
			}
			refs[l.Ref] = l.Kind
		}
	}
	if err := sc.Err(); err != nil {
		return nil, invalid("%v", err)
	}
	for kind, c := range counts {
		if m.Counts[kind] != c {
			return nil, invalid("%d lines of kind %s, the manifest says %d", c, kind, m.Counts[kind])
		}
	}
	for kind, c := range m.Counts {
		if counts[kind] != c {
			return nil, invalid("the manifest counts %d lines of kind %s, the file has %d", c, kind, counts[kind])
		}
	}
	return &m, nil
}

// checkLine checks the references of one line.
func checkLine(l *Line, refs map[string]string, entries map[string]*zip.File) error {
	need := func(field, ref string, kinds ...string) error {
		if ref == "" {
			return nil
		}
		got := refs[ref]
		for _, k := range kinds {
			if got == k {
				return nil
			}
		}
		return fmt.Errorf("%s %q does not name an earlier line of kind %s", field, ref, strings.Join(kinds, " or "))
	}
	person := func(field, ref string) error { return need(field, ref, "user") }
	checks := []error{person("created_by", l.CreatedBy), person("author", l.Author)}
	switch l.Kind {
	case "user", "skipped", "redirect":
		checks = append(checks, need("to", l.To, "element", "category"))
	case "group":
		for _, m := range l.Members {
			checks = append(checks, person("member", m))
		}
	case "category":
		checks = append(checks, need("parent", l.Parent, "category"))
	case "element":
		if l.Category == "" {
			return errors.New("without a category")
		}
		checks = append(checks, need("category", l.Category, "category"))
	case "template":
		if l.Body == nil || l.Name == "" {
			return errors.New("needs a name and a body")
		}
		if l.Body.Format != FormatMarkdown && l.Body.Format != FormatConfig {
			return fmt.Errorf("a body of the format %q (markdown or config)", l.Body.Format)
		}
		checks = append(checks, need("category", l.Category, "category"))
	case "revision":
		if l.Element == "" || l.Body == nil || l.Number < 1 {
			return errors.New("needs element, number and body")
		}
		if l.Body.Format != FormatMarkdown && l.Body.Format != FormatConfig {
			return fmt.Errorf("a body of the format %q (markdown or config)", l.Body.Format)
		}
		checks = append(checks, need("element", l.Element, "element"))
	case "file":
		checks = append(checks, need("element", l.Element, "element"))
		if len(l.Versions) == 0 {
			return errors.New("without versions")
		}
		for _, v := range l.Versions {
			if entries[FilesDir+v.SHA256] == nil {
				return fmt.Errorf("version %d names a file that is not stored", v.Number)
			}
			checks = append(checks, person("author", v.Author))
		}
	case "comment":
		if (l.Element == "") == (l.File == "") {
			return errors.New("needs an element or a file")
		}
		if l.Body == nil || l.Body.Format != FormatMarkdown {
			return errors.New("needs a body in Markdown")
		}
		checks = append(checks, need("element", l.Element, "element"), need("file", l.File, "file"), need("parent", l.Parent, "comment"))
	case "watch", "favorite", "like":
		targets := 0
		for _, t := range []string{l.Element, l.File, l.Category, l.OnComment} {
			if t != "" {
				targets++
			}
		}
		if targets != 1 || l.Author == "" {
			return errors.New("needs a person and exactly one target")
		}
		checks = append(checks, need("element", l.Element, "element"), need("file", l.File, "file"),
			need("category", l.Category, "category"), need("on_comment", l.OnComment, "comment"))
	case "calendar":
		if l.Name == "" {
			return errors.New("needs a name")
		}
		checks = append(checks, need("parent", l.Parent, "calendar"), need("category", l.Category, "category"))
		for _, c := range l.ShownIn {
			checks = append(checks, need("shown_in", c, "category"))
		}
	case "event":
		if l.Calendar == "" || l.Start == "" {
			return errors.New("needs a calendar and a start")
		}
		checks = append(checks, need("calendar", l.Calendar, "calendar"))
		for _, p := range l.Invitees {
			checks = append(checks, person("invitee", p))
		}
	case "shortcut":
		if l.Category == "" || (l.To == "") == (l.URL == "") {
			return errors.New("needs a category and either a target or an address")
		}
		checks = append(checks, need("category", l.Category, "category"), need("to", l.To, "element", "category"))
	case "permission":
		targets := 0
		for _, t := range []string{l.Category, l.Element, l.Calendar} {
			if t != "" {
				targets++
			}
		}
		if targets != 1 {
			return errors.New("needs a category, an element or a calendar")
		}
		checks = append(checks, need("category", l.Category, "category"), need("element", l.Element, "element"), need("calendar", l.Calendar, "calendar"))
		if l.Subject != "authenticated" && l.Subject != "anonymous" {
			checks = append(checks, need("subject", l.Subject, "user", "group"))
		}
	}
	return errors.Join(checks...)
}

func readJSON(f *zip.File, limit int64, v any) error {
	if f == nil {
		return errors.New("missing")
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	return json.NewDecoder(io.LimitReader(rc, limit)).Decode(v)
}

func sumOf(f *zip.File) (string, int64, error) {
	if f == nil {
		return "", 0, errors.New("missing")
	}
	rc, err := f.Open()
	if err != nil {
		return "", 0, err
	}
	defer rc.Close()
	h := sha256.New()
	n, err := io.Copy(h, rc) // #nosec G110 -- hashing a stream, nothing is kept
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// revisions follows the versions of the elements: all versions of an
// element stand together, numbered from 1 without gaps, oldest first;
// the languages of a version share its number, each language once.
type revisions struct {
	element string
	number  int
	langs   map[string]bool
	done    map[string]bool
}

func (r *revisions) next(l *Line) error {
	if l.Element != r.element {
		if r.done[l.Element] {
			return fmt.Errorf("the versions of element %q do not stand together", l.Element)
		}
		r.done[l.Element] = true
		r.element, r.number, r.langs = l.Element, 0, nil
	}
	switch l.Number {
	case r.number: // another language of the same version
		if r.langs[l.Lang] {
			return fmt.Errorf("version %d has the language %q twice", l.Number, l.Lang)
		}
	case r.number + 1:
		r.number, r.langs = l.Number, map[string]bool{}
	default:
		return fmt.Errorf("version %d follows version %d (from 1, without gaps)", l.Number, r.number)
	}
	r.langs[l.Lang] = true
	return nil
}
