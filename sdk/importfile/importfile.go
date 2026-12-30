// Package importfile writes the file Enterprise Wiki imports: one zip
// with a manifest, every object as a line of JSON and every file once
// under its SHA-256 sum. The format is the same for every source system
// (docs/en/developer/import-file.md); an adapter turns an export into
// lines. Writer builds the file on disk (the import helper); StreamWriter
// sends the same lines, files and manifest to the wiki from the Importer
// service of an SDK plugin, which builds and checks the file itself.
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

// The formats of a body.
const (
	FormatMarkdown = "markdown" // a page (core.html) as the wiki stores it
	FormatConfig   = "config"   // the settings of an element type (blog, form)
)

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

// KindIndex is the position of kind in Kinds (-1: no kind).
func KindIndex(kind string) int {
	for i, k := range Kinds {
		if k == kind {
			return i
		}
	}
	return -1
}

// Add appends a line. Lines must come in the order of Kinds.
func (w *Writer) Add(l *Line) error {
	idx := KindIndex(l.Kind)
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
