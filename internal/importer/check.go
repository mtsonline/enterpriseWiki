package importer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Env is what the check needs from the wiki: the current state for the
// needs of the manifest, the cleaning of bodies and the checks of uploads.
type Env interface {
	// Need reports why a need of the manifest ("macro:toc", "right:view",
	// "type:core.html") is not met here, or nil.
	Need(ctx context.Context, need string) error
	// CheckBody checks a body of the element type as saving it would: an
	// error wrapping ErrChanged names what storing would change or lose,
	// any other error says that the body is not valid.
	CheckBody(ctx context.Context, typ string, body json.RawMessage) error
	// ValidLang reports whether lang is a language of this wiki.
	ValidLang(lang string) bool
	// CheckFile runs the checks of uploads (size, type, virus scan) on a
	// file; r is read to the end.
	CheckFile(ctx context.Context, name, mediaType string, size int64, r io.Reader) error
}

// ErrChanged marks a body that storing would change: an error of the file,
// never changed quietly.
var ErrChanged = errors.New("storing would change the content")

// Problem is an error of the file. Code names the rule (translated in the
// interface: import.problem.<code>); Detail is the value concerned.
type Problem struct {
	Line   int    `json:"line,omitempty"`
	Ref    string `json:"ref,omitempty"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Report is the result of the dry run.
type Report struct {
	Counts   map[string]int64 `json:"counts"`
	Problems []Problem        `json:"problems"`
	// More is the number of problems beyond MaxProblems.
	More      int      `json:"more"`
	Questions []string `json:"questions"`
}

// OK reports whether the file can be imported.
func (r *Report) OK() bool { return len(r.Problems) == 0 }

// MaxProblems bounds the problems a report lists.
const MaxProblems = 500

// maxRef bounds refs and other short texts of a line.
const maxRef = 512

// rank is the place of each kind in the file; watch, favorite and
// reaction share theirs.
var rank = func() map[string]int {
	m := map[string]int{}
	n := 0
	for _, k := range kindOrder {
		if k != "favorite" && k != "reaction" {
			n++
		}
		m[k] = n
	}
	return m
}()

// checker holds the state of one dry run.
type checker struct {
	ctx context.Context
	p   *Package
	// progress is told how much of content.jsonl was read (may be nil)
	progress func(done, total int64)
	env      Env
	rep      *Report
	line     int
	// refs: kind of each ref seen; parents: parent of each category;
	// props: property keys per category; revised: elements with
	// revisions; files: checksums used.
	refs    map[string]string
	parents map[string]string
	props   map[string]map[string]bool
	revised map[string]bool
	types   map[string]string // element type per element ref
	lastRev struct {
		element string
		number  int
	}
	files   map[string]bool
	scanned map[string]bool
}

// Check reads the whole file once without writing anything: the needs of
// the manifest against the wiki, every line against the schema of its
// kind and its references, every body against the cleaning of the wiki
// and every file against its checksum and the checks of uploads. A
// non-nil error means the run itself failed (e.g. cancelled); problems of
// the file are in the report.
func Check(ctx context.Context, p *Package, env Env, progress func(done, total int64)) (*Report, error) {
	c := &checker{ctx: ctx, p: p, env: env, progress: progress,
		rep:  &Report{Counts: map[string]int64{}, Problems: []Problem{}, Questions: append([]string{}, p.Manifest.Questions...)},
		refs: map[string]string{}, parents: map[string]string{}, props: map[string]map[string]bool{},
		revised: map[string]bool{}, types: map[string]string{}, files: map[string]bool{}, scanned: map[string]bool{}}
	for _, need := range p.Manifest.Needs {
		if err := env.Need(ctx, need); err != nil {
			c.fail("", "need", need+": "+err.Error())
		}
	}
	if err := c.lines(); err != nil {
		return nil, err
	}
	c.finish()
	return c.rep, nil
}

// fail notes a problem of the current line.
func (c *checker) fail(ref, code, detail string) {
	if len(c.rep.Problems) >= MaxProblems {
		c.rep.More++
		return
	}
	c.rep.Problems = append(c.rep.Problems, Problem{Line: c.line, Ref: ref, Code: code, Detail: detail})
}

// lines reads content.jsonl line by line.
func (c *checker) lines() error {
	r, err := c.p.content.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	cr := &countReader{r: r}
	sc := bufio.NewScanner(cr)
	sc.Buffer(make([]byte, 64<<10), c.p.limits.LineBytes)
	last := 0
	for sc.Scan() {
		c.line++
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if c.progress != nil {
			c.progress(cr.n, int64(c.p.content.UncompressedSize64))
		}
		raw := sc.Bytes()
		var head line
		if err := json.Unmarshal(raw, &head); err != nil {
			c.fail("", "json", err.Error())
			continue
		}
		n, ok := rank[head.Kind]
		if !ok {
			c.fail(head.Ref, "kind", head.Kind)
			continue
		}
		if n < last {
			c.fail(head.Ref, "order", head.Kind)
		}
		last = max(last, n)
		c.rep.Counts[head.Kind]++
		c.kind(head.Kind, raw)
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			c.line++
			c.fail("", "line_too_long", fmt.Sprint(c.p.limits.LineBytes))
			return nil
		}
		return err
	}
	return nil
}

// decode reads a line strictly: unknown fields are an error (the version
// of the format fixes the fields).
func (c *checker) decode(raw []byte, v any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		c.fail("", "schema", err.Error())
		return false
	}
	return true
}

// kind checks a line of the kind.
func (c *checker) kind(kind string, raw []byte) {
	switch kind {
	case "user":
		var v User
		if c.decode(raw, &v) && c.newRef(kind, v.Ref) {
			c.text(v.Ref, "username", v.Username, true)
			c.text(v.Ref, "display_name", v.DisplayName, false)
			c.text(v.Ref, "email", v.Email, false)
			c.text(v.Ref, "source_key", v.SourceKey, true)
		}
	case "group":
		var v Group
		if c.decode(raw, &v) && c.newRef(kind, v.Ref) {
			c.text(v.Ref, "name", v.Name, true)
			for _, m := range v.Members {
				c.refTo(v.Ref, m, "user")
			}
		}
	case "category":
		var v Category
		if c.decode(raw, &v) && c.newRef(kind, v.Ref) {
			if v.Parent != "" {
				c.refTo(v.Ref, v.Parent, "category")
			}
			c.parents[v.Ref] = v.Parent
			c.titles(v.Ref, v.Titles)
			c.source(v.Ref, v.Source)
			if v.PersonalOf != "" {
				c.refTo(v.Ref, v.PersonalOf, "user")
			}
			c.tags(v.Ref, v.Tags)
		}
	case "property_definition":
		var v PropertyDefinition
		if c.decode(raw, &v) && c.newRef(kind, v.Ref) && c.refTo(v.Ref, v.Category, "category") {
			c.text(v.Ref, "key", v.Key, true)
			c.text(v.Ref, "type", v.Type, true)
			if c.props[v.Category] == nil {
				c.props[v.Category] = map[string]bool{}
			}
			if c.props[v.Category][v.Key] {
				c.fail(v.Ref, "duplicate", v.Key)
			}
			c.props[v.Category][v.Key] = true
		}
	case "element":
		var v Element
		if c.decode(raw, &v) {
			c.element(&v)
		}
	case "revision":
		var v Revision
		if c.decode(raw, &v) {
			c.revision(&v)
		}
	case "file":
		var v File
		if c.decode(raw, &v) {
			c.file(&v)
		}
	case "comment":
		var v Comment
		if c.decode(raw, &v) && c.newRef(kind, v.Ref) {
			c.comment(&v)
		}
	case "permission":
		var v Permission
		if c.decode(raw, &v) {
			c.permission(&v)
		}
	case "watch", "favorite", "reaction":
		var v Mark
		if c.decode(raw, &v) {
			c.refTo("", v.User, "user")
			c.refTo("", v.Element, "element")
			if (kind == "reaction") != (v.Reaction != "") {
				c.fail("", "reaction", v.Reaction)
			}
			c.text("", "reaction", v.Reaction, false)
		}
	case "template":
		var v Template
		if c.decode(raw, &v) && c.refTo("", v.Category, "category") {
			c.text("", "name", v.Name, true)
			c.text("", "description", v.Description, false)
			c.lang("", v.Lang)
			c.body("", v.Type, v.Body)
		}
	case "redirect":
		var v Redirect
		if c.decode(raw, &v) {
			c.text("", "from", v.From, true)
			if k := c.refs[v.To]; k != "category" && k != "element" && k != "file" {
				c.fail("", "ref", v.To)
			}
		}
	case "skipped":
		var v Skipped
		if c.decode(raw, &v) {
			c.source("", v.Source)
			c.text("", "reason", v.Reason, true)
		}
	}
}

// element checks an element line.
func (c *checker) element(v *Element) {
	if !c.newRef("element", v.Ref) || !c.refTo(v.Ref, v.Category, "category") {
		return
	}
	c.text(v.Ref, "type", v.Type, true)
	c.types[v.Ref] = v.Type
	c.refTo(v.Ref, v.CreatedBy, "user")
	c.time(v.Ref, v.CreatedAt.IsZero())
	c.source(v.Ref, v.Source)
	c.tags(v.Ref, v.Tags)
	if v.State != "current" && v.State != "draft" && v.State != "trash" {
		c.fail(v.Ref, "state", v.State)
	}
	if v.PropertiesVisible != "" && v.PropertiesVisible != "always" && v.PropertiesVisible != "edit" {
		c.fail(v.Ref, "properties_visible", v.PropertiesVisible)
	}
	for key := range v.Properties {
		if !c.propertyOf(v.Category, key) {
			c.fail(v.Ref, "property", key)
		}
	}
}

// propertyOf reports whether key is a property of the category or of one
// above it.
func (c *checker) propertyOf(cat, key string) bool {
	for seen := 0; cat != "" && seen <= len(c.parents); seen++ {
		if c.props[cat][key] {
			return true
		}
		cat = c.parents[cat]
	}
	return false
}

// revision checks a version: all versions of an element stand together,
// numbered upwards, and its body is what the cleaning of the wiki keeps.
func (c *checker) revision(v *Revision) {
	if !c.refTo(v.Element, v.Element, "element") {
		return
	}
	if v.Element != c.lastRev.element {
		if c.revised[v.Element] {
			c.fail(v.Element, "revisions_apart", "")
		}
		c.revised[v.Element] = true
		c.lastRev.element, c.lastRev.number = v.Element, 0
	}
	if v.Number <= c.lastRev.number {
		c.fail(v.Element, "revision_number", fmt.Sprint(v.Number))
	}
	c.lastRev.number = v.Number
	c.lang(v.Element, v.Lang)
	c.text(v.Element, "title", v.Title, true)
	c.refTo(v.Element, v.Author, "user")
	c.time(v.Element, v.At.IsZero())
	c.text(v.Element, "comment", v.Comment, false)
	c.body(v.Element, c.types[v.Element], v.Body)
}

// file checks a file and each of its versions.
func (c *checker) file(v *File) {
	if !c.newRef("file", v.Ref) || !c.refTo(v.Ref, v.Element, "element") {
		return
	}
	c.text(v.Ref, "name", v.Name, true)
	if strings.ContainsAny(v.Name, "/\\\x00") {
		c.fail(v.Ref, "file_name", v.Name)
	}
	c.text(v.Ref, "media_type", v.MediaType, true)
	c.tags(v.Ref, v.Tags)
	if len(v.Versions) == 0 {
		c.fail(v.Ref, "file_versions", "")
	}
	last := 0
	for _, fv := range v.Versions {
		if fv.Number <= last {
			c.fail(v.Ref, "file_version_number", fmt.Sprint(fv.Number))
		}
		last = fv.Number
		c.refTo(v.Ref, fv.Author, "user")
		c.time(v.Ref, fv.At.IsZero())
		c.text(v.Ref, "comment", fv.Comment, false)
		c.content(v, fv)
	}
}

// content checks the bytes of a file version once per checksum.
func (c *checker) content(v *File, fv FileVersion) {
	sum := strings.ToLower(fv.SHA256)
	f, ok := c.p.files[sum]
	if !ok {
		c.fail(v.Ref, "file_missing", fv.SHA256)
		return
	}
	c.files[sum] = true
	if int64(f.UncompressedSize64) != fv.Bytes {
		c.fail(v.Ref, "file_size", fmt.Sprint(fv.Bytes))
	}
	if c.scanned[sum] {
		return
	}
	c.scanned[sum] = true
	r, size, err := c.p.OpenFile(sum)
	if err != nil {
		c.fail(v.Ref, "file_read", err.Error())
		return
	}
	defer r.Close()
	h := newHashReader(r)
	if err := c.env.CheckFile(c.ctx, v.Name, v.MediaType, size, h); err != nil {
		c.fail(v.Ref, "file_rejected", err.Error())
		return
	}
	if _, err := io.Copy(io.Discard, h); err != nil {
		c.fail(v.Ref, "file_read", err.Error())
		return
	}
	if h.sum() != sum {
		c.fail(v.Ref, "file_checksum", sum)
	}
}

// comment checks a comment.
func (c *checker) comment(v *Comment) {
	switch {
	case (v.Element == "") == (v.File == ""):
		c.fail(v.Ref, "comment_target", "")
	case v.Element != "":
		c.refTo(v.Ref, v.Element, "element")
	default:
		c.refTo(v.Ref, v.File, "file")
	}
	if v.Parent != "" {
		c.refTo(v.Ref, v.Parent, "comment")
	}
	c.refTo(v.Ref, v.Author, "user")
	c.time(v.Ref, v.At.IsZero())
	if strings.TrimSpace(v.Body) == "" || !utf8.ValidString(v.Body) {
		c.fail(v.Ref, "empty", "body")
	}
	if v.State != "open" && v.State != "resolved" {
		c.fail(v.Ref, "state", v.State)
	}
	c.text(v.Ref, "anchor", v.Anchor, false)
}

// permission checks a permission.
func (c *checker) permission(v *Permission) {
	switch {
	case (v.Category == "") == (v.Element == ""):
		c.fail("", "permission_target", "")
	case v.Category != "":
		c.refTo("", v.Category, "category")
	default:
		c.refTo("", v.Element, "element")
	}
	if v.Subject != "authenticated" && v.Subject != "anonymous" {
		if k := c.refs[v.Subject]; k != "user" && k != "group" {
			c.fail("", "ref", v.Subject)
		}
	}
	if len(v.Rights) == 0 {
		c.fail("", "rights", "")
	}
	for _, r := range v.Rights {
		if !knownRights[r] {
			c.fail("", "right", r)
		}
	}
}

// finish checks what only the whole file shows.
func (c *checker) finish() {
	c.line = 0
	for ref, kind := range c.refs {
		if kind == "element" && !c.revised[ref] {
			c.fail(ref, "no_revision", "")
		}
	}
	for sum := range c.p.files {
		if !c.files[sum] {
			c.fail("", "file_unused", sum)
		}
	}
	for kind, n := range c.p.Manifest.Counts {
		if _, ok := rank[kind]; !ok {
			c.fail("", "count_kind", kind)
		} else if c.rep.Counts[kind] != n {
			c.fail("", "count", fmt.Sprintf("%s: %d ≠ %d", kind, n, c.rep.Counts[kind]))
		}
	}
	for kind, n := range c.rep.Counts {
		if _, ok := c.p.Manifest.Counts[kind]; !ok && n > 0 {
			c.fail("", "count", fmt.Sprintf("%s: – ≠ %d", kind, n))
		}
	}
}

// newRef notes the ref of a line; refs are unique in the file.
func (c *checker) newRef(kind, ref string) bool {
	if ref == "" || len(ref) > maxRef || !utf8.ValidString(ref) {
		c.fail(ref, "ref_invalid", ref)
		return false
	}
	if _, ok := c.refs[ref]; ok {
		c.fail(ref, "duplicate", ref)
		return false
	}
	c.refs[ref] = kind
	return true
}

// refTo checks that ref names an earlier line of the kind.
func (c *checker) refTo(from, ref, kind string) bool {
	if c.refs[ref] != kind {
		c.fail(from, "ref", ref)
		return false
	}
	return true
}

// text checks a short text field.
func (c *checker) text(ref, field, s string, required bool) {
	switch {
	case required && strings.TrimSpace(s) == "":
		c.fail(ref, "empty", field)
	case len(s) > maxRef*8 || !utf8.ValidString(s) || strings.ContainsRune(s, 0):
		c.fail(ref, "text", field)
	}
}

// titles checks the titles per language.
func (c *checker) titles(ref string, m map[string]string) {
	if len(m) == 0 {
		c.fail(ref, "empty", "titles")
	}
	for lang, t := range m {
		c.lang(ref, lang)
		c.text(ref, "titles", t, true)
	}
}

// tags checks tags.
func (c *checker) tags(ref string, tags []string) {
	for _, t := range tags {
		c.text(ref, "tags", t, true)
	}
}

// source checks the name of an object in the source system.
func (c *checker) source(ref string, s Source) {
	c.text(ref, "source", s.Type, true)
	c.text(ref, "source", s.ID, true)
	c.text(ref, "source", s.Title, false)
}

// lang checks a language.
func (c *checker) lang(ref, lang string) {
	if !c.env.ValidLang(lang) {
		c.fail(ref, "lang", lang)
	}
}

// time checks that a time is given.
func (c *checker) time(ref string, zero bool) {
	if zero {
		c.fail(ref, "time", "")
	}
}

// body checks a body as the wiki stores it: a body storing would change
// is an error of the file, never changed quietly.
func (c *checker) body(ref, typ string, body json.RawMessage) {
	if len(body) == 0 {
		c.fail(ref, "empty", "body")
		return
	}
	switch err := c.env.CheckBody(c.ctx, typ, body); {
	case errors.Is(err, ErrChanged):
		c.fail(ref, "body_changed", err.Error())
	case err != nil:
		c.fail(ref, "body", err.Error())
	}
}

// countReader counts what is read through it.
type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n += int64(n)
	return n, err
}
