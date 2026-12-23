// Package importfile writes and checks the file the wiki imports: one zip
// with a manifest, every object as a line of JSON and every file once under
// its SHA-256 sum. The format is the same for every source system; an
// adapter (for example the one for Confluence) turns an export into lines.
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
	"hash"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

// Format and Version identify the format in the manifest.
const (
	Format  = "ewiki-import"
	Version = 1
)

// Names of the entries of the zip.
const (
	ManifestName = "manifest.json"
	ContentName  = "content.jsonl"
	ReportName   = "report.json"
	FilesDir     = "files/"
)

// The prefix of addresses inside bodies that the wiki replaces while
// importing: RefPrefix+"ref/<ref>" for an element or a category,
// "file/<ref>" for a file, "user/<ref>" for a person. The addresses are
// relative on purpose: the sanitizer of the wiki keeps relative addresses
// and removes unknown schemes.
const RefPrefix = "/.ewiki-import/"

// Blocks that only exist inside an import file. The wiki replaces each of
// them while importing (see the documentation of the format).
const (
	BlockMissing       = "import-missing"        // a macro or element of the source without a place in the wiki
	BlockRawHTML       = "import-raw-html"       // raw HTML of the source; the import asks what to do with it
	BlockCommentAnchor = "import-comment-anchor" // the text a comment belongs to
)

// Manifest describes an import file.
type Manifest struct {
	Format    string            `json:"format"`
	Version   int               `json:"version"`
	CreatedAt string            `json:"created_at"`
	Tool      Tool              `json:"tool"`
	Source    map[string]string `json:"source"`
	Wiki      Wiki              `json:"wiki"`
	Counts    map[string]int    `json:"counts"`
	Entries   map[string]Entry  `json:"entries"`
	Files     Files             `json:"files"`
	// Needs lists what the wiki must have: "macro:<name>", "right:<name>",
	// "type:<element type>", "block:<import block>".
	Needs []string `json:"needs"`
	// Questions lists the decisions the import needs before it writes.
	Questions []string `json:"questions"`
	// Losses counts what the conversion could not carry over in full (kinds
	// only, never content). What a line says is lost is named there too.
	Losses []Loss `json:"losses"`
	// Addresses are the forms of the old addresses of the source that name
	// a page or space by its identifier, space and title rather than
	// a path (a link to /pages/viewpage.action?pageId=123). The wiki keeps
	// identifier, space and title of every line it writes and leads such
	// an address to what it became (CheckAddress says what is allowed).
	Addresses []Address `json:"addresses,omitempty"`
}

// Address is a form of old addresses: Pattern is a path with an optional
// query; the placeholders {id}, {space} and {title} stand for a whole
// segment of the path or the whole value of a parameter. Kind is what the
// address names: element or category.
type Address struct {
	Pattern string `json:"pattern"`
	Kind    string `json:"kind"`
}

// Limits of addresses.
const (
	MaxAddresses      = 20
	MaxAddressPattern = 200
)

var addressPart = regexp.MustCompile(`^([A-Za-z0-9._~!$'()*,;:@-]+|\{(id|space|title)\})$`)

// CheckAddress checks a form of old addresses: a path from the root of
// at most MaxAddressPattern characters, its segments either literal or one
// placeholder (the first literal), the same for the values of its query,
// with {id} or {title} somewhere (else it names nothing), each
// placeholder once.
func CheckAddress(a Address) error {
	if a.Kind != "element" && a.Kind != "category" {
		return fmt.Errorf("address %q: kind must be element or category", a.Pattern)
	}
	if len(a.Pattern) > MaxAddressPattern || !strings.HasPrefix(a.Pattern, "/") || strings.HasPrefix(a.Pattern, "//") {
		return fmt.Errorf("address %q: a path from the root of at most %d characters", a.Pattern, MaxAddressPattern)
	}
	path, query, _ := strings.Cut(a.Pattern, "?")
	seen := map[string]bool{}
	check := func(part string) error {
		if !addressPart.MatchString(part) {
			return fmt.Errorf("address %q: %q must be literal or one of {id}, {space}, {title}", a.Pattern, part)
		}
		if strings.HasPrefix(part, "{") {
			if seen[part] {
				return fmt.Errorf("address %q: %s twice", a.Pattern, part)
			}
			seen[part] = true
		}
		return nil
	}
	for i, seg := range strings.Split(path[1:], "/") {
		if err := check(seg); err != nil {
			return err
		}
		if i == 0 && strings.HasPrefix(seg, "{") {
			// every address that is no page would be asked
			return fmt.Errorf("address %q: the first segment must be literal", a.Pattern)
		}
	}
	if query != "" {
		for _, kv := range strings.Split(query, "&") {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || strings.HasPrefix(k, "{") {
				return fmt.Errorf("address %q: the query is name=value, the name literal", a.Pattern)
			}
			if err := check(k); err != nil {
				return err
			}
			if err := check(v); err != nil {
				return err
			}
		}
	}
	if !seen["{id}"] && !seen["{title}"] {
		return fmt.Errorf("address %q: names nothing without {id} or {title}", a.Pattern)
	}
	return nil
}

// Tool names the program that wrote the file.
type Tool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Wiki names the versions of the list of capabilities and of the mapping
// the file was built with.
type Wiki struct {
	Capabilities string `json:"capabilities"`
	Mapping      string `json:"mapping"`
}

// Entry is the checksum and size of an entry of the zip.
type Entry struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Files counts the files under files/.
type Files struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

// Loss is a kind of thing that was not carried over in full.
type Loss struct {
	What  string `json:"what"`
	Count int    `json:"count"`
}

// The kinds of lines, in the order they must appear in the file: a line
// only refers to lines before it.
var Kinds = []string{"user", "group", "category", "element", "revision", "file", "comment", "watch", "favorite", "like", "calendar", "event", "shortcut", "permission", "template", "redirect", "skipped"}

// Body is the content of a revision or a template. Format "markdown" is
// a page as the wiki stores it (see PageBody). Format "config" is for
// element types whose content is settings (for example a blog): Source is
// a JSON object with the settings that differ from the defaults of the
// type; a value that names a category is an address under RefPrefix.
type Body struct {
	Format string `json:"format"` // markdown | config
	Source string `json:"source"`
}

// FileVersion is one version of a file.
type FileVersion struct {
	Number  int    `json:"number"`
	SHA256  string `json:"sha256"`
	Bytes   int64  `json:"bytes"`
	Author  string `json:"author,omitempty"`
	At      string `json:"at,omitempty"`
	Comment string `json:"comment,omitempty"`
}

// Property is a named value of an element. Value is HTML like a body
// (links, people and dates inside it use the same addresses). Group names
// the box of the source the property stood in, when the page has several;
// Hidden says that the source did not show the box to readers. Key is
// the key the property gets in the wiki (see PropertyKey); reports in
// the bodies of the same file name their columns by these keys.
type Property struct {
	Group  string `json:"group,omitempty"`
	Name   string `json:"name"`
	Key    string `json:"key,omitempty"`
	Value  string `json:"value"`
	Hidden bool   `json:"hidden,omitempty"`
}

// Variable is a value a template asks for when a page is created from
// it. Type is "text", "textarea" or "list" (with Options). In the body
// the variable stands as a block import-missing with the source
// "template variable" and its name.
type Variable struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Options []string `json:"options,omitempty"`
}

// Source says where a line comes from in the source system.
type Source struct {
	Kind  string `json:"kind"`
	ID    string `json:"id,omitempty"`
	Title string `json:"title,omitempty"`
	Space string `json:"space,omitempty"`
	// Path is the path of the old address (for a redirect).
	Path string `json:"path,omitempty"`
}

// Line is one object of content.jsonl. Which fields are set depends on
// Kind; references name the Ref of an earlier line.
type Line struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref,omitempty"`

	// user
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Email       string `json:"email,omitempty"`

	// group
	Name    string   `json:"name,omitempty"`
	Members []string `json:"members,omitempty"`

	// category
	Parent   string `json:"parent,omitempty"`
	Position int    `json:"position,omitempty"`
	Archived bool   `json:"archived,omitempty"`
	Personal bool   `json:"personal,omitempty"`

	// element (Title also names a category)
	Category  string `json:"category,omitempty"`
	Type      string `json:"type,omitempty"`
	StartPage bool   `json:"start_page,omitempty"`
	State     string `json:"state,omitempty"` // current | draft | trash
	CreatedBy string `json:"created_by,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`

	// revision
	Element string `json:"element,omitempty"`
	Number  int    `json:"number,omitempty"`
	Lang    string `json:"lang,omitempty"`
	Title   string `json:"title,omitempty"`
	Body    *Body  `json:"body,omitempty"`
	Author  string `json:"author,omitempty"`
	At      string `json:"at,omitempty"`
	Comment string `json:"comment,omitempty"`

	// file
	MediaType string        `json:"media_type,omitempty"`
	Versions  []FileVersion `json:"versions,omitempty"`

	// comment (Element, Parent, Author, At, Body)
	File string `json:"file,omitempty"`
	// comment on a piece of text: Anchor is the ref of the block
	// import-comment-anchor in the body of the page, Quote the text that
	// was marked, Resolved whether the comment was closed.
	Anchor   string `json:"anchor,omitempty"`
	Quote    string `json:"quote,omitempty"`
	Resolved bool   `json:"resolved,omitempty"`

	// watch, favorite, like: Author is the person, At the time; the target
	// is Element, File, Category or OnComment (a comment).
	OnComment string `json:"on_comment,omitempty"`

	// AuthorName names the author of a comment who has no account in
	// the source (a visitor of a public site). No other data of a
	// visitor is carried over.
	AuthorName string `json:"author_name,omitempty"`

	// calendar: Name, Description, Type ("calendar": holds other
	// calendars; "events": holds events; "subscription": follows an
	// address outside; "external": shows data of another system; "other"),
	// Parent (a calendar), Category (where it lives), ShownIn (further
	// categories that show it), Color, TimeZone, Settings (what the source
	// keeps about it, for example the address of a subscription).
	Color    string            `json:"color,omitempty"`
	TimeZone string            `json:"time_zone,omitempty"`
	ShownIn  []string          `json:"shown_in,omitempty"`
	Settings map[string]string `json:"settings,omitempty"`

	// event: Calendar, Title, Description, Location, URL, Start and End
	// (the end is exclusive), AllDay, Recurrence (a rule in the notation of
	// iCalendar), RecurrenceID (the time of the one occurrence of a series
	// that this event replaces), Exclusions (occurrences that do not take
	// place), Invitees (people), Author (who organises), UID.
	Calendar     string   `json:"calendar,omitempty"`
	Location     string   `json:"location,omitempty"`
	URL          string   `json:"url,omitempty"`
	Start        string   `json:"start,omitempty"`
	End          string   `json:"end,omitempty"`
	AllDay       bool     `json:"all_day,omitempty"`
	Recurrence   string   `json:"recurrence,omitempty"`
	RecurrenceID string   `json:"recurrence_id,omitempty"`
	Exclusions   []string `json:"exclusions,omitempty"`
	Invitees     []string `json:"invitees,omitempty"`
	UID          string   `json:"uid,omitempty"`

	// shortcut: a link in the navigation of a category: Category, Title,
	// Position, Hidden and either To (an element) or URL.
	Hidden bool `json:"hidden,omitempty"`

	// permission (Category, Element or Calendar)
	Subject      string   `json:"subject,omitempty"` // ref of a user or group, "authenticated" or "anonymous"
	Rights       []string `json:"rights,omitempty"`
	SourceRights []string `json:"source_rights,omitempty"`
	// Restrict: only the subjects of such lines keep the right on the
	// target (a restriction of the source), instead of an added right.
	Restrict bool `json:"restrict,omitempty"`

	// template (Category, Name, Title, Body); without a category it is a
	// template of the whole site. Variables are asked for when a page is
	// created from the template.
	Description string     `json:"description,omitempty"`
	Variables   []Variable `json:"variables,omitempty"`

	// redirect
	To string `json:"to,omitempty"`

	// element, file: labels
	Tags []string `json:"tags,omitempty"`
	// element: properties read from the content of the page
	Properties []Property `json:"properties,omitempty"`

	// skipped
	Reason string `json:"reason,omitempty"`

	Source *Source `json:"source,omitempty"`
}

// Writer builds an import file.
type Writer struct {
	path    string
	out     *os.File
	zw      *zip.Writer
	content *os.File // lines are collected here and added to the zip at the end
	lines   *bufio.Writer
	hash    hash.Hash
	bytes   int64
	counts  map[string]int
	files   map[string]int64 // sha256 -> size
	lastIdx int
}

// Create starts a new import file. path must not exist.
func Create(path string) (*Writer, error) {
	// #nosec G304 -- the path is given by the person running the tool
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create import file: %w", err)
	}
	// #nosec G304 -- next to the import file
	content, err := os.OpenFile(path+".content.tmp", os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = out.Close()
		_ = os.Remove(path)
		return nil, err
	}
	w := &Writer{path: path, out: out, zw: zip.NewWriter(out), content: content, hash: sha256.New(),
		counts: map[string]int{}, files: map[string]int64{}}
	w.lines = bufio.NewWriterSize(io.MultiWriter(content, w.hash), 1<<20)
	return w, nil
}

func kindIndex(kind string) int {
	for i, k := range Kinds {
		if k == kind {
			return i
		}
	}
	return -1
}

// Add appends a line. Lines must come in the order of Kinds.
func (w *Writer) Add(l *Line) error {
	idx := kindIndex(l.Kind)
	if idx < 0 {
		return fmt.Errorf("unknown kind %q", l.Kind)
	}
	if idx < w.lastIdx {
		return fmt.Errorf("line of kind %q after a line of kind %q", l.Kind, Kinds[w.lastIdx])
	}
	w.lastIdx = idx
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	n, err := w.lines.Write(data)
	w.bytes += int64(n)
	w.counts[l.Kind]++
	return err
}

// AddFile stores a file and returns its SHA-256 sum and size. The same
// content is stored once.
func (w *Writer) AddFile(r io.Reader) (sum string, size int64, err error) {
	// #nosec G304 -- next to the import file
	tmp, err := os.OpenFile(w.path+".file.tmp", os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	h := sha256.New()
	if size, err = io.Copy(io.MultiWriter(tmp, h), r); err != nil {
		return "", 0, err
	}
	sum = hex.EncodeToString(h.Sum(nil))
	if _, ok := w.files[sum]; ok {
		return sum, size, nil
	}
	if _, err = tmp.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	// files are stored, not compressed: most are compressed already
	zf, err := w.zw.CreateHeader(&zip.FileHeader{Name: FilesDir + sum, Method: zip.Store})
	if err != nil {
		return "", 0, err
	}
	if _, err = io.Copy(zf, tmp); err != nil {
		return "", 0, err
	}
	w.files[sum] = size
	return sum, size, nil
}

// Abort removes the unfinished file.
func (w *Writer) Abort() {
	_ = w.content.Close()
	_ = os.Remove(w.content.Name())
	_ = w.out.Close()
	_ = os.Remove(w.path)
}

// Close writes the lines, the report and the manifest and finishes the
// file. It fills the counts, entries and files of the manifest.
func (w *Writer) Close(m *Manifest, report []byte) error {
	err := w.finish(m, report)
	_ = w.content.Close()
	_ = os.Remove(w.content.Name())
	if cerr := w.out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(w.path)
	}
	return err
}

func (w *Writer) finish(m *Manifest, report []byte) error {
	if err := w.lines.Flush(); err != nil {
		return err
	}
	if _, err := w.content.Seek(0, io.SeekStart); err != nil {
		return err
	}
	zf, err := w.zw.Create(ContentName)
	if err != nil {
		return err
	}
	if _, err := io.Copy(zf, w.content); err != nil {
		return err
	}
	m.Format, m.Version = Format, Version
	m.Counts = w.counts
	m.Entries = map[string]Entry{ContentName: {SHA256: hex.EncodeToString(w.hash.Sum(nil)), Bytes: w.bytes}}
	if report != nil {
		zf, err := w.zw.Create(ReportName)
		if err != nil {
			return err
		}
		if _, err := zf.Write(report); err != nil {
			return err
		}
		sum := sha256.Sum256(report)
		m.Entries[ReportName] = Entry{SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(report))}
	}
	m.Files = Files{Count: len(w.files)}
	for _, size := range w.files {
		m.Files.Bytes += size
	}
	sort.Strings(m.Needs)
	sort.Strings(m.Questions)
	data, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return err
	}
	if zf, err = w.zw.Create(ManifestName); err != nil {
		return err
	}
	if _, err := zf.Write(data); err != nil {
		return err
	}
	return w.zw.Close()
}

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
