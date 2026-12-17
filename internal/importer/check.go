package importer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// Env is what the check needs from the wiki: the current state for the
// needs of the manifest, the storing of bodies and the checks of uploads.
type Env interface {
	// Need reports why a need of the manifest ("macro:toc", "right:view",
	// "type:core.html", "block:import-missing", "kind:calendar") is not
	// met here, or nil.
	Need(ctx context.Context, need string) error
	// CheckBody checks a page of the element type as saving it would: an
	// error wrapping ErrChanged names what storing would change or lose,
	// any other error says that the body is not valid.
	CheckBody(ctx context.Context, typ string, body json.RawMessage) error
	// CheckComment checks the Markdown of a comment as saving it would, in
	// the same way (ErrChanged or another error).
	CheckComment(ctx context.Context, src string) error
	// ValidLang reports whether lang is a language of this wiki.
	ValidLang(lang string) bool
	// CheckFile runs the checks of uploads (size, type, virus scan) on a
	// file; r is read to the end.
	CheckFile(ctx context.Context, name, mediaType string, size int64, r io.Reader) error
}

// ErrChanged marks a body that storing would change: an error of the file,
// never changed quietly.
var ErrChanged = errors.New("storing would change the content")

// Problem is an error of the file the wiki finds. Code names the rule
// (translated in the interface: import.problem.<code>); Detail is the
// value concerned.
type Problem struct {
	Line   int    `json:"line,omitempty"`
	Ref    string `json:"ref,omitempty"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Report is the result of the dry run.
type Report struct {
	Counts   map[string]int    `json:"counts"`
	Losses   []importfile.Loss `json:"losses"`
	Problems []Problem         `json:"problems"`
	// More is the number of problems beyond MaxProblems.
	More      int      `json:"more"`
	Questions []string `json:"questions"`
}

// OK reports whether the file can be imported.
func (r *Report) OK() bool { return len(r.Problems) == 0 }

// MaxProblems bounds the problems a report lists.
const MaxProblems = 500

// StructureReport is the report of a file whose structure is wrong (Open
// failed): one problem with the first fault.
func StructureReport(err error) *Report {
	return &Report{Counts: map[string]int{}, Losses: []importfile.Loss{}, Questions: []string{},
		Problems: []Problem{{Code: "structure", Detail: strings.TrimPrefix(err.Error(), ErrStructure.Error()+": ")}}}
}

// checker holds the state of one dry run.
type checker struct {
	ctx context.Context
	p   *Package
	env Env
	// progress is told how much of content.jsonl was read (may be nil)
	progress func(done, total int64)
	rep      *Report
	line     int
	types    map[string]string // element type per element ref
	scanned  map[string]bool   // files checked as uploads
}

// Check runs the checks only the wiki can make on a file Open checked:
// every need of the manifest against the wiki, every element type, every
// language, every page and template as the wiki would store it, every
// file through the checks of uploads (once per file). It writes nothing.
// A non-nil error means the run itself failed (e.g. cancelled); problems
// of the file are in the report.
func Check(ctx context.Context, p *Package, env Env, progress func(done, total int64)) (*Report, error) {
	m := p.Manifest
	c := &checker{ctx: ctx, p: p, env: env, progress: progress,
		rep: &Report{Counts: map[string]int{}, Losses: append([]importfile.Loss{}, m.Losses...), Problems: []Problem{},
			Questions: append([]string{}, m.Questions...)},
		types: map[string]string{}, scanned: map[string]bool{}}
	for k, n := range m.Counts {
		c.rep.Counts[k] = n
	}
	for _, need := range m.Needs {
		if err := env.Need(ctx, need); err != nil {
			c.fail("", "need", need+": "+err.Error())
		}
	}
	if err := c.lines(); err != nil {
		return nil, err
	}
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

// lines reads content.jsonl line by line (Verify checked form, order and
// references before).
func (c *checker) lines() error {
	r, err := c.p.content.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	cr := &countReader{r: r}
	sc := bufio.NewScanner(cr)
	sc.Buffer(make([]byte, 64<<10), c.p.limits.LineBytes)
	total := int64(c.p.content.UncompressedSize64)
	for sc.Scan() {
		c.line++
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if c.progress != nil {
			c.progress(cr.n, total)
		}
		var l importfile.Line
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return fmt.Errorf("line %d changed after the check: %w", c.line, err)
		}
		c.check(&l)
	}
	return sc.Err()
}

// check runs the checks of the wiki on one line.
func (c *checker) check(l *importfile.Line) {
	switch l.Kind {
	case "element":
		c.types[l.Ref] = l.Type
		if err := c.env.Need(c.ctx, "type:"+l.Type); err != nil {
			c.fail(l.Ref, "type", l.Type)
		}
	case "revision":
		if l.Lang != "" && !c.env.ValidLang(l.Lang) {
			c.fail(l.Element, "lang", l.Lang)
		}
		c.body(l.Element, c.types[l.Element], l.Body)
	case "template":
		c.body(l.Name, "core.html", l.Body)
	case "comment":
		switch err := c.env.CheckComment(c.ctx, l.Body.Source); {
		case errors.Is(err, ErrChanged):
			c.fail(l.Ref, "comment_changed", err.Error())
		case err != nil:
			c.fail(l.Ref, "comment", err.Error())
		}
	case "file":
		for _, v := range l.Versions {
			c.file(l, v)
		}
	}
}

// body checks a body as the wiki stores it: a page that storing would
// change is an error of the file, never changed quietly. Settings of an
// element type must be a JSON object; the type checks them when the
// element is written (they name refs that exist only then).
func (c *checker) body(ref, typ string, b *importfile.Body) {
	switch b.Format {
	case importfile.FormatConfig:
		var settings map[string]any
		if err := json.Unmarshal([]byte(b.Source), &settings); err != nil {
			c.fail(ref, "config", err.Error())
		}
		return
	case importfile.FormatMarkdown:
	default:
		c.fail(ref, "body", "format "+b.Format)
		return
	}
	raw, err := json.Marshal(b)
	if err != nil {
		c.fail(ref, "body", err.Error())
		return
	}
	switch err := c.env.CheckBody(c.ctx, typ, raw); {
	case errors.Is(err, ErrChanged):
		c.fail(ref, "body_changed", err.Error())
	case err != nil:
		c.fail(ref, "body", err.Error())
	}
}

// file checks the bytes of a file version once per checksum: its
// checksum again (what the upload checks saw) and the checks of uploads.
func (c *checker) file(l *importfile.Line, v importfile.FileVersion) {
	if c.scanned[v.SHA256] {
		return
	}
	c.scanned[v.SHA256] = true
	r, size, err := c.p.OpenFile(v.SHA256)
	if err != nil {
		c.fail(l.Ref, "file_read", err.Error())
		return
	}
	defer r.Close()
	h := newHashReader(r)
	if err := c.env.CheckFile(c.ctx, l.Name, l.MediaType, size, h); err != nil {
		c.fail(l.Ref, "file_rejected", err.Error())
		return
	}
	if _, err := io.Copy(io.Discard, h); err != nil {
		c.fail(l.Ref, "file_read", err.Error())
		return
	}
	if h.sum() != v.SHA256 {
		c.fail(l.Ref, "file_checksum", v.SHA256)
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
