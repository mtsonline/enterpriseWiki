package app

// Writing the full import (plan-import-technik.md, steps 2 and 3 together,
// decisions of the project owner of 21.12.2026): after the dry run the
// person answers the questions (where to, drafts, trash), a test run goes
// through everything the writing would do without writing and names every
// refusal, then the writing creates categories, elements with their whole
// history and drafts. It runs as a job with the rights of the person who
// started it, element by element, each in one transaction with its ref
// (import_refs): started again, it goes on and creates nothing twice.
//
// People of the import file are matched to accounts by user name or by a
// confirmed e-mail address; a version whose author matches no account
// shows the name of the source and stands with the person who created
// the category the import goes into (on the top level: who imports).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/importer"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/media"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

// JobImportWrite is the job that runs test runs and writings.
const JobImportWrite = "core.import.write"

// ImportAnswers are the answers of the person to the questions of an
// import file.
type ImportAnswers struct {
	// Target is the category the import goes into (0: the top level).
	// The writing needs it to be given.
	Target *int64 `json:"target"`
	// Drafts and Trash: carry over the drafts and the trash of the source.
	Drafts bool `json:"drafts"`
	Trash  bool `json:"trash"`
	// Gaps: write although the wiki lacks something the file needs (what
	// needs it is left out and named).
	Gaps bool `json:"gaps"`
	// Permissions: "target" (the default: the rights of the category the
	// import goes into apply, as for every new category) or "source" (the
	// rights of the source, never more, only what the importing person may
	// give; importrules.go).
	Permissions string `json:"permissions,omitempty"`
	// InlineResolved: comments on a piece of text that were closed in the
	// source are carried over too (marked as resolved); otherwise only the
	// open ones (decision of the project owner of 21.12.2026).
	InlineResolved bool `json:"inline_resolved,omitempty"`
	// SkipMarks: leave out the watches, favorites and likes of the people
	// (by default they are carried over for the people with an account)
	SkipMarks bool `json:"skip_marks,omitempty"`
	// ShowFields: names of fields the source did not show its readers that
	// everybody may see here (question custom_fields); the others are kept
	// for the editors of their page only
	ShowFields []string `json:"show_fields,omitempty"`
	// Accept: per ref of an element, import it although the test run
	// found a refusal that may be passed over; AcceptAll for all of a kind.
	Accept    map[string]ImportAccept `json:"accept,omitempty"`
	AcceptAll ImportAccept            `json:"accept_all"`
	// OverrideReason is the reason for passing over a refusal by a content
	// policy (administrators only, as when saving).
	OverrideReason string `json:"override_reason,omitempty"`
	// SkipCalendars: leave out the calendars and events of the source (by
	// default they are carried over, question calendars)
	SkipCalendars bool `json:"skip_calendars,omitempty"`
	// CalendarSubscriptions: carry over the subscriptions of addresses
	// outside (question calendar_subscriptions; by default not: the
	// address can hold a secret, and the wiki would call it)
	CalendarSubscriptions bool `json:"calendar_subscriptions,omitempty"`
}

// ImportAccept passes over a refusal: Change accepts what the cleaning of
// the wiki changes, Policy a refusal by a content policy.
type ImportAccept struct {
	Change bool `json:"change"`
	Policy bool `json:"policy"`
}

// maxAccepted bounds the refs answered one by one.
const maxAccepted = 10000

// ImportResult is the report of a test run or of a writing.
type ImportResult struct {
	Test bool `json:"test"`
	// Counts: what was (or would be) written, per kind of line.
	Counts map[string]int `json:"counts"`
	// Later: lines of kinds this wiki does not write yet.
	Later map[string]int `json:"later"`
	// Left: watches, favorites and likes not carried over, counted by
	// "kind.reason" (reasons: answer, no_account, no_view, no_target,
	// refused); they are many and personal, so they are counted, not listed.
	Left map[string]int `json:"left"`
	// PropertyTypes: the type found for each key of the properties;
	// HiddenFields: the names of the fields the source did not show, with
	// how many values each (the question custom_fields)
	PropertyTypes map[string]string `json:"property_types"`
	HiddenFields  map[string]int    `json:"hidden_fields"`
	// People: how the people of the file were matched.
	People ImportPeople `json:"people"`
	// Skipped: left out by an answer or because what it needs is missing.
	Skipped []ImportItem `json:"skipped"`
	// Refused: what the checks of the wiki refused, with the reason.
	Refused []ImportItem `json:"refused"`
	// Review: what somebody should look at after the import: links to
	// something not imported (link_missing, the address in Detail), lists
	// whose question the wiki could not ask in full (query_incomplete),
	// placeholders of the source (placeholder), posts the source planned
	// for later (scheduled, the planned date in Detail).
	Review []ImportItem `json:"review"`
	// More counts the entries beyond the lists.
	More int `json:"more"`
}

// ImportPeople says how the people of the file were matched.
type ImportPeople struct {
	Matched int `json:"matched"`
	// Unmatched names the people without an account (their versions show
	// the name of the source).
	Unmatched []string `json:"unmatched"`
	More      int      `json:"more"`
}

// ImportItem is one element or line left out or refused. Code is the
// reason: answer_drafts, answer_trash, needs (something the wiki lacks),
// parent (its category was not written), changed (the cleaning changes it:
// may be accepted), policy (a content policy refuses: may be passed over
// by administrators), rights, invalid.
type ImportItem struct {
	Line   int    `json:"line"`
	Ref    string `json:"ref,omitempty"`
	Kind   string `json:"kind"`
	Title  string `json:"title,omitempty"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
	// Target: the element of the wiki an entry of the review is on
	Target int64 `json:"target,omitempty"`
}

// maxImportItems bounds the lists of a result.
const maxImportItems = 2000

// writableStates are the states a test run or a writing may start from.
var writableStates = []string{"checked", "refused", "tested", "written", "write_failed", "undone"}

// SetImportAnswers keeps the answers of a run. A changed answer asks for a
// new test run before the writing.
func (a *App) SetImportAnswers(ctx context.Context, id int64, in ImportAnswers) (*ImportRun, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	if in.Target != nil && *in.Target < 0 {
		return nil, apperr.BadRequest("choose a category or the top level")
	}
	if in.Target != nil && *in.Target > 0 {
		// the person must see it; the rights to create there are checked
		// by the test run and by every write
		if _, err := a.Content.GetCategory(ctx, *in.Target); err != nil {
			return nil, err
		}
	}
	if len(in.Accept) > maxAccepted {
		return nil, apperr.BadRequest("at most %d refusals can be passed over one by one; pass over all of a kind", maxAccepted)
	}
	in.OverrideReason = strings.TrimSpace(in.OverrideReason)
	switch in.Permissions {
	case "", "target":
		in.Permissions = "target"
	case "source":
	default:
		return nil, apperr.BadRequest("permissions must be target or source")
	}
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		var state string
		var before json.RawMessage
		if err := tx.QueryRow(ctx, `SELECT state, answers FROM import_runs WHERE id = $1 FOR UPDATE`, id).Scan(&state, &before); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("import run")
			}
			return err
		}
		if !contains(writableStates, state) {
			return apperr.Conflict("the answers can be given once the import file is checked and while nothing runs")
		}
		// a changed answer needs a new test run (a writing goes on)
		next := state
		if state == "tested" {
			next = "checked"
		}
		if _, err := tx.Exec(ctx, `UPDATE import_runs SET answers = $2, state = $3, updated_at = now() WHERE id = $1`, id, in, next); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "import.answers", "import", id, before, in)
	})
	if err != nil {
		return nil, err
	}
	return a.importRun(ctx, id)
}

// StartImportTest queues the test run of a run.
func (a *App) StartImportTest(ctx context.Context, id int64) (*ImportRun, error) {
	return a.startImportWriting(ctx, id, true)
}

// StartImportWrite queues the writing of a run: after a test run with the
// same answers, or to go on with a writing.
func (a *App) StartImportWrite(ctx context.Context, id int64) (*ImportRun, error) {
	return a.startImportWriting(ctx, id, false)
}

func (a *App) startImportWriting(ctx context.Context, id int64, test bool) (*ImportRun, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return nil, apperr.Forbidden("an import runs with the rights of a person")
	}
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		var state string
		var answers ImportAnswers
		var report *importer.Report
		if err := tx.QueryRow(ctx, `SELECT state, answers, report FROM import_runs WHERE id = $1 FOR UPDATE`, id).Scan(&state, &answers, &report); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("import run")
			}
			return err
		}
		if answers.Target == nil {
			return apperr.BadRequest("choose where the import goes first")
		}
		if err := writable(report, answers); err != nil {
			return err
		}
		switch {
		case test && !contains(writableStates, state):
			return apperr.Conflict("a test run can start once the import file is checked and while nothing runs")
		case !test && state != "tested" && state != "written" && state != "write_failed":
			return apperr.Conflict("run the test with these answers first")
		}
		next := "write_queued"
		if test {
			next = "test_queued"
		}
		if _, err := tx.Exec(ctx, `UPDATE import_runs SET state = $2, progress = 0, error = '', written_by = $3, updated_at = now() WHERE id = $1`, id, next, uid); err != nil {
			return err
		}
		action := "import.write"
		if test {
			action = "import.test"
		}
		return audit.Log(ctx, tx, action, "import", id, map[string]any{"state": state}, map[string]any{"state": next})
	})
	if err != nil {
		return nil, err
	}
	a.Workers.Trigger(JobImportWrite)
	return a.importRun(ctx, id)
}

// writable says whether a run may be tested and written after its dry
// run. A file whose structure is broken is never written. What the dry run
// refused element by element (a body the cleaning changes, a type or a
// language the wiki lacks) the test run names again for that element, and
// the rest can be written; what the wiki lacks as a whole needs the answer
// to write the rest anyway.
func writable(report *importer.Report, answers ImportAnswers) error {
	if report == nil {
		return apperr.Conflict("the import file is not checked yet")
	}
	for _, p := range report.Problems {
		switch p.Code {
		case "structure":
			return apperr.Conflict("the import file is not built as the format says; it cannot be written")
		case "need":
			if !answers.Gaps {
				return apperr.Conflict("the wiki lacks something the import file needs; allow the gaps to write the rest")
			}
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// WriteImports runs the queued test runs and writings one after the other
// (job core.import.write; one run in the cluster at a time).
func (a *App) WriteImports(ctx context.Context) error {
	// the job holds its lock: a run still running was left by a node that
	// stopped; started again, it goes on
	if _, err := a.DB.Exec(ctx, `UPDATE import_runs SET state = CASE state WHEN 'testing' THEN 'test_queued' ELSE 'write_queued' END, updated_at = now()
		WHERE state IN ('testing', 'writing')`); err != nil {
		return err
	}
	for ctx.Err() == nil {
		var id int64
		var state string
		err := a.DB.QueryRow(ctx, `UPDATE import_runs SET state = CASE state WHEN 'test_queued' THEN 'testing' ELSE 'writing' END, progress = 0, updated_at = now()
			WHERE id = (SELECT id FROM import_runs WHERE state IN ('test_queued', 'write_queued') ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING id, state`).Scan(&id, &state)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := a.writeImport(ctx, id, state == "testing"); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// writeImport runs the test run or the writing of one run.
func (a *App) writeImport(ctx context.Context, id int64, test bool) error {
	failed, done := "write_failed", "written"
	if test {
		failed, done = "checked", "tested"
	}
	var answers ImportAnswers
	var by *int64
	var server *string
	var sum, fileName string
	if err := a.DB.QueryRow(ctx, `SELECT answers, written_by, server_path, file_sha256, file_name FROM import_runs WHERE id = $1`, id).Scan(&answers, &by, &server, &sum, &fileName); err != nil {
		return err
	}
	if by == nil {
		return a.endImportWrite(ctx, id, failed, nil, "the person who started the import no longer exists")
	}
	p, err := a.Auth.LoadPrincipal(ctx, *by)
	if err != nil || p == nil {
		return a.endImportWrite(ctx, id, failed, nil, "the person who started the import cannot sign in any more")
	}
	pctx := identity.With(ctx, p)
	if err := requireImport(pctx); err != nil {
		return a.endImportWrite(ctx, id, failed, nil, "the person who started the import no longer has the permission to import")
	}
	var f *os.File
	if server != nil {
		f, err = a.openServerImport(*server)
	} else {
		f, err = os.Open(a.importPath(id)) // #nosec G304 -- the file of the run in the storage
	}
	if err != nil {
		return a.endImportWrite(ctx, id, failed, nil, err.Error())
	}
	defer f.Close()
	cfg := a.Config.Get()
	pkg, err := importer.Open(f, sum, importer.Limits{FileBytes: a.Files.MaxBytes(),
		LineBytes: int(limits.Bytes(cfg, limits.ImportLineKB)), Entries: int(limits.Value(cfg, limits.ImportEntries))})
	if err != nil {
		return a.endImportWrite(ctx, id, failed, nil, err.Error())
	}
	w, err := a.newImportWriter(pctx, id, test, answers, p)
	if w != nil {
		w.fileName, w.pkg = fileName, pkg
	}
	if err != nil {
		return a.endImportWrite(ctx, id, failed, nil, err.Error())
	}
	last := time.Now()
	progress := func(n, total int64) {
		if time.Since(last) < 2*time.Second || total <= 0 {
			return
		}
		last = time.Now()
		_, _ = a.DB.Exec(ctx, `UPDATE import_runs SET progress = $2, updated_at = now() WHERE id = $1`, id, n*1000/total)
	}
	err = pkg.Lines(pctx, progress, w.line)
	if err == nil {
		err = w.finish()
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err() // stopped: the next run of the job goes on
		}
		return a.endImportWrite(ctx, id, failed, w.res, err.Error())
	}
	return a.endImportWrite(ctx, id, done, w.res, "")
}

// endImportWrite keeps the result of a test run or a writing.
func (a *App) endImportWrite(ctx context.Context, id int64, state string, res *ImportResult, msg string) error {
	return db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE import_runs SET state = $2, progress = 1000, result = COALESCE($3, result), error = $4, updated_at = now(),
			written_at = CASE WHEN $2 IN ('written', 'write_failed') THEN now() ELSE written_at END
			WHERE id = $1`, id, state, res, msg); err != nil {
			return err
		}
		after := map[string]any{"state": state}
		if res != nil {
			after["counts"] = res.Counts
			after["refused"] = len(res.Refused) + res.More
		}
		if msg != "" {
			after["error"] = msg
		}
		if err := a.noticeImportDone(ctx, tx, id, state); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "import.written", "import", id, nil, after)
	})
}

// importWriter writes the lines of one run in their order.
type importWriter struct {
	a       *App
	ctx     context.Context
	run     int64
	test    bool
	answers ImportAnswers
	res     *ImportResult
	// target is the category the import goes into (nil: the top level);
	// standIn is who stands in for an author without an account
	target  *int64
	standIn int64
	// written: ref -> id of what this run created (also in earlier
	// writings of the run)
	written map[string]int64
	// people: user ref -> account (0: none, then names holds the name)
	people map[string]int64
	names  map[string]string
	users  []*importfile.Line
	// elements read whose versions have not come yet, in the order of the file
	pending      map[string]pendingElement
	pendingOrder []string
	// the element whose versions are being read
	elem      *importfile.Line
	elemLine  int
	revisions []content.ImportedRevision
	// after all lines: categories to archive, start pages
	archive    []int64
	startPages [][2]int64
	lineNo     int
	// rights of the source by the ref of their category or page (answer
	// permissions: source), applied after all lines
	rights map[string]*sourceRights
	// kinds of the elements read (element, draft, trash) by ref
	kinds    map[string]string
	fileName string // the name of the import file (descriptions of groups)
	pkg      *importer.Package
	// groups of the file: ref -> group of the wiki (0 in the test run for a
	// group that would be created)
	groups map[string]int64
	// the category ref of each element read
	elemCat    map[string]string
	rightsKeys []string
	// watches, favorites and likes, written after all lines
	marks []pendingMark
	// properties of the elements written, written after all lines
	props []pendingProps
	// calendars read and not written yet; changed occurrences of series,
	// written after all events; the time zone of each calendar and the
	// category ref of each collection; the series of the run by their UID
	calendars    []pendingCalendar
	occurrences  []pendingOccurrence
	calTZ        map[string]string
	calParentCat map[string]string
	eventByUID   map[string]string
	// templates, written after the addresses of the wiki are in place
	templates []pendingTemplate
	// principals of the people with marks, by account (nil: none to load)
	principals map[int64]*identity.Principal
	// files of pages that arrive as drafts, by ref (draftFile): read from
	// their lines in every writing, also when written before
	draftFiles map[string]draftFileOf
}

// draftFileOf is a file of a page that arrives as a draft: its content (the
// SHA-256 of the newest version, which is its name in the wiki), its name
// and type and the ref of the draft that shows it.
type draftFileOf struct {
	hash, name, mime, page string
}

// pendingMark is a watch, a favorite or a like kept until all lines are
// read; exactly one target is set (none: a file).
type pendingMark struct {
	kind, author, element, category, comment, at string
}

func (a *App) newImportWriter(ctx context.Context, run int64, test bool, answers ImportAnswers, p *identity.Principal) (*importWriter, error) {
	w := &importWriter{a: a, ctx: ctx, run: run, test: test, answers: answers,
		res:     &ImportResult{Test: test, Counts: map[string]int{}, Later: map[string]int{}, Left: map[string]int{}, PropertyTypes: map[string]string{}, HiddenFields: map[string]int{}, People: ImportPeople{Unmatched: []string{}}, Skipped: []ImportItem{}, Refused: []ImportItem{}, Review: []ImportItem{}},
		written: map[string]int64{}, people: map[string]int64{}, names: map[string]string{}, standIn: p.ID()}
	if answers.Target != nil && *answers.Target > 0 {
		t := *answers.Target
		w.target = &t
		// who stands in: the creator of the category the import goes into
		// (decision of the project owner of 21.12.2026)
		var creator *int64
		// acl: internal – the creator of the target the person chose (visible to them)
		if err := a.DB.QueryRow(ctx, `SELECT created_by FROM categories WHERE id = $1`, t).Scan(&creator); err != nil {
			return nil, err
		}
		if creator != nil {
			w.standIn = *creator
		}
	}
	rows, err := a.DB.Query(ctx, `SELECT ref, target_id FROM import_refs WHERE run_id = $1`, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ref string
		var tid int64
		if err := rows.Scan(&ref, &tid); err != nil {
			return nil, err
		}
		w.written[ref] = tid
	}
	return w, rows.Err()
}

// line handles one line of the import file.
func (w *importWriter) line(n int, l *importfile.Line) error {
	w.lineNo = n
	if l.Kind != "user" && len(w.users) > 0 {
		if err := w.matchPeople(); err != nil {
			return err
		}
	}
	if l.Kind != "revision" && l.Kind != "element" {
		if err := w.flushElements(); err != nil {
			return err
		}
	}
	if l.Kind != "calendar" {
		if err := w.flushCalendars(); err != nil {
			return err
		}
	}
	switch l.Kind {
	case "user":
		w.users = append(w.users, l)
	case "group":
		return w.group(n, l)
	case "category":
		return w.category(n, l)
	case "element":
		// all elements stand before all versions: kept until their versions
		// come (the lines are small, the bodies come with the versions)
		if w.pending == nil {
			w.pending = map[string]pendingElement{}
		}
		w.pending[l.Ref] = pendingElement{line: l, n: n}
		w.pendingOrder = append(w.pendingOrder, l.Ref)
	case "revision":
		// the versions of an element stand together (importfile checks it):
		// the element is written when the versions of the next one begin
		if w.elem == nil || l.Element != w.elem.Ref {
			if err := w.flush(); err != nil {
				return err
			}
			pe, ok := w.pending[l.Element]
			if !ok {
				return nil // a line of the dry run already named it
			}
			delete(w.pending, l.Element)
			w.elem, w.elemLine, w.revisions = pe.line, pe.n, nil
		}
		at, _ := time.Parse(time.RFC3339, l.At)
		uid, name := w.author(l.Author)
		w.revisions = append(w.revisions, content.ImportedRevision{Lang: l.Lang, Title: l.Title, Comment: l.Comment, Body: bodyJSON(l.Body),
			Author: &uid, AuthorName: name, At: at})
	case "file":
		return w.file(n, l)
	case "comment":
		return w.comment(n, l)
	case "watch", "favorite", "like":
		// after all lines: then the rights of the targets are those they
		// keep (answer permissions: source), and the person keeps only a
		// mark on what they may see
		w.marks = append(w.marks, pendingMark{kind: l.Kind, author: l.Author, element: l.Element, category: l.Category,
			comment: l.OnComment, at: l.At})
	case "calendar":
		if l.Type == "calendar" {
			if w.calParentCat == nil {
				w.calParentCat = map[string]string{}
			}
			w.calParentCat[l.Ref] = w.calendarCategoryRef(l)
		}
		w.calendars = append(w.calendars, pendingCalendar{line: l, n: n})
	case "event":
		return w.event(n, l)
	case "permission":
		w.permission(n, l)
	case "template":
		w.templates = append(w.templates, pendingTemplate{n: n, line: l})
	case "redirect":
		return w.redirect(n, l)
	case "skipped":
		// named in the report of the dry run already
	default:
		w.res.Later[l.Kind]++
	}
	return nil
}

// pendingElement is an element line kept until its versions come.
type pendingElement struct {
	line *importfile.Line
	n    int
}

// flushElements writes the element whose versions were read last, then
// names the elements left without any version (in the order of the file).
func (w *importWriter) flushElements() error {
	if err := w.flush(); err != nil {
		return err
	}
	for _, ref := range w.pendingOrder {
		pe, ok := w.pending[ref]
		if !ok {
			continue
		}
		w.elem, w.elemLine, w.revisions = pe.line, pe.n, nil
		if err := w.flush(); err != nil {
			return err
		}
	}
	w.pending, w.pendingOrder = nil, nil
	return nil
}

// matchPeople matches the people of the file to accounts: by user name
// or by a confirmed e-mail address, one is enough; a name that fits more
// than one account matches none. One query for all.
func (w *importWriter) matchPeople() error {
	users := w.users
	w.users = nil
	refs := make([]string, len(users))
	names := make([]string, len(users))
	mails := make([]string, len(users))
	for i, u := range users {
		refs[i], names[i], mails[i] = u.Ref, strings.ToLower(strings.TrimSpace(u.Username)), strings.ToLower(strings.TrimSpace(u.Email))
	}
	// acl: internal – matching names of the import file to accounts (only ids are kept)
	rows, err := w.a.DB.Query(w.ctx, `SELECT q.ref,
			(SELECT CASE WHEN count(*) = 1 THEN min(u.id) END FROM users u WHERE u.kind <> 'plugin' AND q.name <> '' AND lower(u.username) = q.name),
			(SELECT e.user_id FROM user_emails e JOIN users u ON u.id = e.user_id WHERE u.kind <> 'plugin' AND q.mail <> '' AND e.verified AND lower(e.email) = q.mail)
		FROM unnest($1::text[], $2::text[], $3::text[]) AS q(ref, name, mail)`, refs, names, mails)
	if err != nil {
		return err
	}
	defer rows.Close()
	found := map[string]int64{}
	for rows.Next() {
		var ref string
		var byName, byMail *int64
		if err := rows.Scan(&ref, &byName, &byMail); err != nil {
			return err
		}
		switch {
		case byName != nil && byMail != nil && *byName != *byMail:
			// the name and the address name two accounts: none of them
		case byName != nil:
			found[ref] = *byName
		case byMail != nil:
			found[ref] = *byMail
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range users {
		if id, ok := found[u.Ref]; ok {
			w.people[u.Ref] = id
			w.res.People.Matched++
			continue
		}
		name := strings.TrimSpace(u.DisplayName)
		if name == "" {
			name = strings.TrimSpace(u.Username)
		}
		if name == "" {
			name = u.Ref
		}
		w.names[u.Ref] = name
		if len(w.res.People.Unmatched) < maxImportItems {
			w.res.People.Unmatched = append(w.res.People.Unmatched, name)
		} else {
			w.res.People.More++
		}
	}
	return nil
}

// author is the account of a person of the file and, without one, the
// person standing in with the name of the source.
func (w *importWriter) author(ref string) (int64, string) {
	if id, ok := w.people[ref]; ok {
		return id, ""
	}
	if name, ok := w.names[ref]; ok {
		return w.standIn, name
	}
	return w.standIn, "" // nobody named in the source
}

// category writes a category line.
func (w *importWriter) category(n int, l *importfile.Line) error {
	parent := w.target
	if l.Parent != "" {
		pid, ok := w.written[l.Parent]
		if !ok {
			w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Title, Code: "parent"})
			return nil
		}
		parent = &pid
	}
	if l.Personal {
		// personal spaces belong to people: carried over with the
		// people, not as categories of the import
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Title, Code: "personal"})
		return nil
	}
	if id, ok := w.written[l.Ref]; ok {
		w.res.Counts["category"]++
		w.remember(l, id)
		return nil
	}
	var pos *int
	if l.Position != 0 {
		p := l.Position
		pos = &p
	}
	if w.test {
		// the test run writes no category: what follows is checked in the
		// category the import goes into (its rights and settings are
		// those the new categories inherit)
		if _, err := w.a.Content.ImportCategory(w.ctx, content.ImportedCategory{Run: w.run, ParentID: w.target, Title: l.Title, Position: pos, Test: true}); err != nil {
			w.refuse(n, l.Ref, l.Kind, l.Title, err)
			return nil
		}
		var at int64
		if w.target != nil {
			at = *w.target
		}
		w.written[l.Ref] = at
		w.res.Counts["category"]++
		return nil
	}
	id, err := w.a.Content.ImportCategory(w.ctx, content.ImportedCategory{Run: w.run, ParentID: parent, Title: l.Title, Position: pos,
		InTx: w.keepRef(l.Ref, "category")})
	if err != nil {
		if isFatal(err) {
			return err
		}
		w.refuse(n, l.Ref, l.Kind, l.Title, err)
		return nil
	}
	w.written[l.Ref] = id
	w.res.Counts["category"]++
	w.remember(l, id)
	return nil
}

// remember notes what follows after all lines for a written category.
func (w *importWriter) remember(l *importfile.Line, id int64) {
	if l.Archived {
		w.archive = append(w.archive, id)
	}
}

// flush writes the element read last with its versions.
func (w *importWriter) flush() error {
	l, n, revs := w.elem, w.elemLine, w.revisions
	w.elem, w.revisions = nil, nil
	if l == nil {
		return nil
	}
	title := ""
	if len(revs) > 0 {
		title = revs[len(revs)-1].Title
	}
	if w.kinds == nil {
		w.kinds = map[string]string{}
	}
	w.kinds[l.Ref] = elementKind(l)
	if w.elemCat == nil {
		w.elemCat = map[string]string{}
	}
	w.elemCat[l.Ref] = l.Category
	cat, ok := w.written[l.Category]
	if !ok {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: title, Code: "parent"})
		return nil
	}
	if id, ok := w.written[l.Ref]; ok {
		w.keepProps(l, id, cat)
		w.res.Counts[elementKind(l)]++
		if l.StartPage && l.State != "draft" {
			w.startPages = append(w.startPages, [2]int64{cat, id})
		}
		return nil
	}
	switch {
	case l.State == "draft" && !w.answers.Drafts:
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: title, Code: "answer_drafts"})
		return nil
	case l.State == "trash" && !w.answers.Trash:
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: title, Code: "answer_trash"})
		return nil
	case len(revs) == 0:
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Code: "invalid", Detail: "no version"})
		return nil
	}
	for i := range revs {
		body, missing := w.configCategory(revs[i].Body)
		if missing != "" {
			// the category of the entries is not in the wiki (refused or
			// skipped): the element would show nothing
			w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: title, Code: "parent", Detail: missing})
			return nil
		}
		revs[i].Body = body
	}
	choice := w.choice(l.Ref)
	createdAt, _ := time.Parse(time.RFC3339, l.CreatedAt)
	creator, _ := w.author(l.CreatedBy)
	var err error
	var id int64
	if l.State == "draft" {
		// the wiki keeps one unpublished state: the newest version of the
		// original language
		var last content.ImportedRevision
		for _, r := range revs {
			if r.Lang == revs[0].Lang {
				last = r
			}
		}
		id, err = w.a.Content.ImportDraft(w.ctx, content.ImportedDraft{Run: w.run, CategoryID: cat, Type: l.Type, Tags: l.Tags, Revision: last,
			CreatedBy: &creator, CreatedAt: createdAt, Choice: choice, Test: w.test, InTx: w.keepRef(l.Ref, "draft")})
		if err == nil && last.At.After(time.Now()) {
			// planned for later in the source: a draft that nobody publishes
			// by itself; the planned date is named for review
			w.item(&w.res.Review, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: title, Code: "scheduled", Detail: last.At.UTC().Format(time.RFC3339)})
		}
	} else {
		var pos *int
		if l.Position != 0 {
			p := l.Position
			pos = &p
		}
		id, err = w.a.Content.ImportElement(w.ctx, content.ImportedElement{Run: w.run, CategoryID: cat, Type: l.Type, Tags: l.Tags, Position: pos,
			CreatedBy: &creator, CreatedAt: createdAt, Trash: l.State == "trash", Revisions: revs, Choice: choice, Test: w.test,
			InTx: w.keepRef(l.Ref, "element")})
	}
	if err != nil {
		if isFatal(err) {
			return err
		}
		w.refuse(n, l.Ref, l.Kind, title, err)
		return nil
	}
	w.res.Counts[elementKind(l)]++
	w.res.Counts["revision"] += len(revs)
	if l.State != "draft" {
		w.keepProps(l, id, cat)
	}
	if !w.test {
		w.written[l.Ref] = id
		if l.StartPage && (l.State == "" || l.State == "current") {
			w.startPages = append(w.startPages, [2]int64{cat, id})
		}
	}
	return nil
}

// elementKind counts drafts and elements in the trash apart.
func elementKind(l *importfile.Line) string {
	switch l.State {
	case "draft":
		return "draft"
	case "trash":
		return "trash"
	}
	return "element"
}

// choice is what the person decided for the element ref after the test run.
func (w *importWriter) choice(ref string) content.ImportChoice {
	acc := w.answers.Accept[ref]
	c := content.ImportChoice{AcceptChange: acc.Change || w.answers.AcceptAll.Change}
	if acc.Policy || w.answers.AcceptAll.Policy {
		c.OverrideReason = w.answers.OverrideReason
	}
	return c
}

// keepRef remembers in the transaction of a write what the run created.
func (w *importWriter) keepRef(ref, kind string) func(context.Context, pgx.Tx, int64) error {
	return func(ctx context.Context, tx pgx.Tx, id int64) error {
		_, err := tx.Exec(ctx, `INSERT INTO import_refs (run_id, ref, kind, target_id) VALUES ($1, $2, $3, $4)`, w.run, ref, kind, id)
		return err
	}
}

// finish does what follows after all lines: start pages, then archiving
// (an archived category takes nothing more).
func (w *importWriter) finish() error {
	if err := w.flushElements(); err != nil {
		return err
	}
	if err := w.flushCalendars(); err != nil {
		return err
	}
	if err := w.writeOccurrences(); err != nil {
		return err
	}
	if len(w.users) > 0 {
		if err := w.matchPeople(); err != nil {
			return err
		}
	}
	if err := w.applyRights(); err != nil {
		return err
	}
	for _, m := range w.marks {
		if err := w.mark(m); err != nil {
			return err
		}
	}
	if w.test {
		if err := w.writeProperties(); err != nil {
			return err
		}
		return w.writeTemplates()
	}
	if err := w.resolveLinks(); err != nil {
		return err
	}
	if err := w.writeProperties(); err != nil {
		return err
	}
	if err := w.writeTemplates(); err != nil {
		return err
	}
	if err := w.keepAddresses(); err != nil {
		return err
	}
	ctx := content.WithImporting(w.ctx, w.run)
	shown := true
	for _, sp := range w.startPages {
		if _, err := w.a.Content.SetStartPage(ctx, sp[0], sp[1], &shown); err != nil {
			if isFatal(err) {
				return err
			}
			w.refuse(0, "", "start_page", "", err)
		}
	}
	sort.Slice(w.archive, func(i, j int) bool { return w.archive[i] > w.archive[j] }) // below first
	for _, id := range w.archive {
		if _, err := w.a.Content.SetArchived(ctx, id, true); err != nil {
			if isFatal(err) {
				return err
			}
			w.refuse(0, "", "archive", "", err)
		}
	}
	return nil
}

// refuse notes what the checks of the wiki refused, with the reason.
func (w *importWriter) refuse(n int, ref, kind, title string, err error) {
	code := "invalid"
	st, c, _ := apperr.Status(err)
	switch {
	case errors.Is(err, content.ErrImportChanged):
		code = "changed"
	case c == "policy_refused":
		code = "policy"
	case st == http.StatusForbidden || st == http.StatusUnauthorized || st == http.StatusNotFound:
		code = "rights"
	}
	detail := apperr.Localized(err, "en")
	if code == "changed" {
		// the reason says what storing would change (at most a short piece
		// of the file of the person who imports), not an internal error
		detail = err.Error()
	}
	w.item(&w.res.Refused, ImportItem{Line: n, Ref: ref, Kind: kind, Title: title, Code: code, Detail: detail})
}

// item adds an entry to a list of the result (bounded).
func (w *importWriter) item(list *[]ImportItem, it ImportItem) {
	if len(*list) >= maxImportItems {
		w.res.More++
		return
	}
	*list = append(*list, it)
}

// isFatal: an error of the database or of the run, not of one line.
func isFatal(err error) bool {
	if errors.Is(err, content.ErrImportChanged) {
		return false
	}
	st, _, _ := apperr.Status(err)
	return st >= 500 || st == 0
}

// testCategory stands in for a category the test run would create at the
// top level: the test run writes nothing, so the settings that name such a
// category are checked with a number no category has (it is never stored).
const testCategory = int64(1) << 62

// configCategory puts the category of settings (format config: a blog, a
// FAQ) in place before the element is written: the file names it in
// "category" with an address of the file, the element types take its
// number in "category_id" (see the format of the import file, Blog).
// missing is the address when the run has no such category.
func (w *importWriter) configCategory(raw json.RawMessage) (json.RawMessage, string) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m["category"] == nil || m["format"] != nil {
		return raw, "" // a page body or settings without a category
	}
	var addr string
	if json.Unmarshal(m["category"], &addr) != nil {
		return raw, "" // the element type reports it
	}
	ref, ok := strings.CutPrefix(addr, importfile.RefPrefix+"ref/")
	if !ok {
		return raw, ""
	}
	id, ok := w.written[ref]
	if _, element := w.kinds[ref]; !ok || element {
		return raw, addr // not a category of the run
	}
	if id == 0 && w.test {
		id = testCategory
	}
	num, _ := json.Marshal(id)
	delete(m, "category")
	m["category_id"] = num
	out, err := json.Marshal(m)
	if err != nil {
		return raw, ""
	}
	return out, ""
}

// bodyJSON is a body of the file as the element types take it.
func bodyJSON(b *importfile.Body) json.RawMessage {
	if b == nil {
		return nil
	}
	if b.Format == importfile.FormatConfig {
		return json.RawMessage(b.Source)
	}
	raw, err := json.Marshal(map[string]string{"format": b.Format, "source": b.Source})
	if err != nil {
		return nil
	}
	return raw
}

// sourceRights are the rights of the source on one category or page.
type sourceRights struct {
	line     int
	element  bool
	subjects map[string]*content.ImportedSubject // by the subject of the file
	order    []string
}

// permission collects a permission line when the rights of the source are
// carried over; otherwise it is left out by the answer.
func (w *importWriter) permission(n int, l *importfile.Line) {
	target, element := l.Category, false
	if l.Element != "" {
		target, element = l.Element, true
	}
	if l.Calendar != "" {
		// a calendar is an element: a restriction gives it rights of its own
		if l = w.calendarRights(n, l); l == nil {
			return
		}
		target, element = l.Element, true
	}
	switch {
	case w.answers.Permissions != "source":
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: target, Kind: l.Kind, Code: "answer_permissions"})
		return
	}
	// the rights of the wiki: the six of a category and the named
	// permissions of a category (for example core.comments.write); a name
	// the wiki does not know is a need the check names already
	var bits acl.Perm
	var actions []string
	for _, r := range l.Rights {
		known := false
		for b, name := range acl.Names {
			if name == r {
				bits |= b
				known = true
			}
		}
		if !known && perm.Validate(perm.Category, []string{r}) == nil && !slices.Contains(actions, r) {
			actions = append(actions, r)
		}
	}
	if bits == 0 && len(actions) == 0 {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: target, Kind: l.Kind, Code: "invalid", Detail: "no right of the wiki"})
		return
	}
	if w.rights == nil {
		w.rights = map[string]*sourceRights{}
	}
	sr := w.rights[target]
	if sr == nil {
		sr = &sourceRights{line: n, element: element, subjects: map[string]*content.ImportedSubject{}}
		w.rights[target] = sr
		w.rightsKeys = append(w.rightsKeys, target)
	}
	if id, ok := w.groups[l.Subject]; ok && id == 0 {
		// the test run: the group would be created; its rights are checked
		// when it exists
		return
	}
	sub := sr.subjects[l.Subject]
	if sub == nil {
		typ, id, ok := w.subject(l.Subject)
		if !ok {
			w.item(&w.res.Skipped, ImportItem{Line: n, Ref: target, Kind: l.Kind, Title: l.Subject, Code: "subject"})
			return
		}
		sub = &content.ImportedSubject{Type: typ, ID: id}
		sr.subjects[l.Subject] = sub
		sr.order = append(sr.order, l.Subject)
	}
	sub.Rights |= bits
	for _, a := range actions {
		if !slices.Contains(sub.Actions, a) {
			sub.Actions = append(sub.Actions, a)
		}
	}
}

// subject is the subject of the wiki for a subject of the file: a person
// with an account, everybody signed in, or guests. Groups come with their
// own step; a person without an account gets no rights.
func (w *importWriter) subject(ref string) (string, *int64, bool) {
	switch ref {
	case "authenticated":
		return "authenticated", nil, true
	case "anonymous":
		return "guest", nil, true
	}
	if id, ok := w.people[ref]; ok {
		return "user", &id, true
	}
	if id, ok := w.groups[ref]; ok && id > 0 {
		return "group", &id, true
	}
	return "", nil, false
}

// applyRights gives the categories and pages of the import the rights of the
// source, one category or page at a time, each in one transaction with its
// ref (started again, nothing twice). The test run checks them on the
// category the import goes into.
func (w *importWriter) applyRights() error {
	for _, ref := range w.rightsKeys {
		sr := w.rights[ref]
		if len(sr.subjects) == 0 {
			continue
		}
		key := "rules:" + ref
		if _, done := w.written[key]; done {
			w.res.Counts["rules"]++
			continue
		}
		in := content.ImportedRules{Run: w.run, Test: w.test}
		for _, s := range sr.order {
			sub := *sr.subjects[s]
			if !sr.element || sub.Rights&acl.View != 0 {
				in.View = append(in.View, sub)
			}
			if sr.element && sub.Rights&acl.Edit != 0 {
				in.Edit = append(in.Edit, sub)
			}
		}
		if sr.element && w.kinds[ref] != "element" {
			// drafts and pages in the trash get no rights of their own
			continue
		}
		target, ok := w.written[ref]
		switch {
		case w.test:
			if w.target != nil {
				in.Category = *w.target
			}
			// the page's category will have the rules of the source
			if c := w.rights[w.elemCat[ref]]; sr.element && c != nil && !c.element {
				for _, s := range c.order {
					sub := c.subjects[s]
					in.CategoryRules = append(in.CategoryRules, acl.Rule{SubjectType: sub.Type, SubjectID: sub.ID, Permissions: sub.Rights, Actions: sub.Actions})
				}
			}
		case !ok:
			w.item(&w.res.Skipped, ImportItem{Line: sr.line, Ref: ref, Kind: "permission", Code: "parent"})
			continue
		case sr.element:
			in.Element = target
			// acl: internal – the category of a page this run wrote
			if err := w.a.DB.QueryRow(w.ctx, `SELECT category_id FROM elements WHERE id = $1`, target).Scan(&in.Category); err != nil {
				return err
			}
		default:
			in.Category = target
		}
		if !w.test {
			in.InTx = func(ctx context.Context, tx pgx.Tx) error { return w.keepRef(key, "rules")(ctx, tx, target) }
		}
		var err error
		if sr.element {
			err = w.a.Content.ImportElementRules(w.ctx, in)
		} else {
			err = w.a.Content.ImportCategoryRules(w.ctx, in)
		}
		if err != nil {
			if isFatal(err) {
				return err
			}
			w.refuse(sr.line, ref, "permission", "", err)
			continue
		}
		w.res.Counts["rules"]++
	}
	return nil
}

// group matches a group of the file to a group of the wiki by its name
// (one group of the site or of the category the import goes into), or
// creates it with the members that have an account (decision of the project
// owner of 21.12.2026): a group of the target category, valid below it too,
// or on the top level a group of the site. A group an interrupted run
// created is found by its description and finished.
func (w *importWriter) group(n int, l *importfile.Line) error {
	if w.groups == nil {
		w.groups = map[string]int64{}
	}
	name := strings.TrimSpace(l.Name)
	marker := fmt.Sprintf("Imported from %s (import %d)", previewText(w.fileName, 200), w.run)
	var target int64
	if w.target != nil {
		target = *w.target
	}
	// acl: internal – groups the importing person may name (rules check them again)
	rows, err := w.a.DB.Query(w.ctx, `SELECT id, description = $3 FROM groups WHERE (category_id IS NULL AND name = $1)
		OR (category_site = current_schema() AND category_id = $2 AND lower(name) = lower($1))`, name, target, marker)
	if err != nil {
		return err
	}
	type found struct {
		ID  int64
		Own bool
	}
	matches, err := pgx.CollectRows(rows, pgx.RowToStructByPos[found])
	if err != nil {
		return err
	}
	if len(matches) == 1 && !matches[0].Own {
		w.groups[l.Ref] = matches[0].ID
		w.res.Counts["group_existing"]++
		return nil
	}
	if len(matches) > 1 {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: name, Code: "ambiguous"})
		return nil
	}
	var members []int64
	for _, m := range l.Members {
		if id, ok := w.people[m]; ok && !slices.Contains(members, id) {
			members = append(members, id)
		}
	}
	var id int64
	var skipped []int64
	if target > 0 {
		id, skipped, err = w.a.Content.ImportCategoryGroup(w.ctx, target, name, marker, members, w.test)
	} else {
		id, skipped, err = w.a.Auth.ImportSiteGroup(w.ctx, name, marker, members, w.test)
	}
	if err != nil {
		if isFatal(err) {
			return err
		}
		w.refuse(n, l.Ref, l.Kind, name, err)
		return nil
	}
	if !w.test {
		// the run created it (or an interrupted run did): undoing the run
		// deletes it; the description marks it too, for a run stopped
		// between creating and noting it
		if _, err := w.a.DB.Exec(w.ctx, `INSERT INTO import_refs (run_id, ref, kind, target_id) VALUES ($1, $2, 'group', $3)
			ON CONFLICT (run_id, ref) DO NOTHING`, w.run, l.Ref, id); err != nil {
			return err
		}
	}
	w.groups[l.Ref] = id
	w.res.Counts["group"]++
	if len(skipped) > 0 {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: name, Code: "members", Detail: fmt.Sprintf("%d", len(skipped))})
	}
	return nil
}

// importTime is a time of the source; without one the time of the run.
func importTime(s string) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Now()
}

// pageOf is the page of the run a line belongs to, with its category: in
// the test run the page does not exist yet (0) and its category is the one
// the import goes into. ok is false when the page was left out or is a
// draft or in the trash.
func (w *importWriter) pageOf(ref string) (page, category int64, ok bool) {
	if w.kinds[ref] != "element" {
		return 0, 0, false
	}
	if w.test {
		if w.target != nil {
			category = *w.target
		}
		return 0, category, true
	}
	page, ok = w.written[ref]
	if !ok {
		return 0, 0, false
	}
	// acl: internal – the category of a page this run wrote
	if err := w.a.DB.QueryRow(w.ctx, `SELECT category_id FROM elements WHERE id = $1`, page).Scan(&category); err != nil {
		return 0, 0, false
	}
	return page, category, true
}

// file writes a file of a page with all its versions, attached to the page
// (decisions of the project owner of 21.12.2026): it counts for the person
// it belongs to in the source.
func (w *importWriter) file(n int, l *importfile.Line) error {
	if w.kinds[l.Element] == "draft" {
		return w.draftFile(n, l)
	}
	if _, done := w.written[l.Ref]; done {
		w.res.Counts["file"]++
		return nil
	}
	page, cat, ok := w.pageOf(l.Element)
	if !ok {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Name, Code: "parent"})
		return nil
	}
	in := media.ImportedMedium{CategoryID: cat, Name: l.Name, Test: w.test}
	if !w.test {
		in.ElementID = &page
		in.InTx = w.keepRef(l.Ref, "file")
	}
	for _, v := range l.Versions {
		sum := v.SHA256
		var author *int64
		if id, ok := w.people[v.Author]; ok {
			author = &id
		}
		in.Versions = append(in.Versions, media.ImportedVersion{Author: author, At: importTime(v.At), Note: v.Comment,
			Open: func() (io.ReadCloser, error) { rc, _, err := w.pkg.OpenFile(sum); return rc, err }})
	}
	if len(l.Versions) > 0 {
		in.Owner = w.people[l.Versions[0].Author]
	}
	if _, err := w.a.Media.ImportMedium(w.ctx, in); err != nil {
		if isFatal(err) {
			return err
		}
		w.refuse(n, l.Ref, l.Kind, l.Name, err)
		return nil
	}
	w.res.Counts["file"]++
	w.res.Counts["file_version"] += len(l.Versions)
	if !w.test {
		w.written[l.Ref] = 0 // the id is in import_refs; a later line names it by ref
	}
	return nil
}

// draftFile keeps a file of a page that arrives as a draft in the draft
// itself (decision of the project owner of 26.12.2026): the file is stored
// (for the person it belongs to in the source), and the second pass puts
// it into the draft: pictures and links get the address of the file in the
// wiki, a file the draft does not name comes as the block "file" at its
// end. It is seen by whoever may see the draft, never by the readers of
// the category, and goes with the draft. A draft holds one state: the
// newest version; earlier versions are named in the result.
func (w *importWriter) draftFile(n int, l *importfile.Line) error {
	if len(l.Versions) == 0 {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Name, Code: "invalid", Detail: "no version"})
		return nil
	}
	v := l.Versions[len(l.Versions)-1]
	if !storage.ValidHash(v.SHA256) {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Name, Code: "invalid", Detail: "no content"})
		return nil
	}
	if w.draftFiles == nil {
		w.draftFiles = map[string]draftFileOf{}
	}
	if _, done := w.written[l.Ref]; done {
		w.draftFiles[l.Ref] = draftFileOf{hash: v.SHA256, name: l.Name, mime: l.MediaType, page: l.Element}
		w.res.Counts["file"]++
		return nil
	}
	if !w.answers.Drafts {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Name, Code: "answer_drafts"})
		return nil
	}
	draft, written := w.written[l.Element]
	if !w.test && !written {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Name, Code: "parent"})
		return nil
	}
	owner := w.people[l.Versions[0].Author]
	rc, _, err := w.pkg.OpenFile(v.SHA256)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	var f *storage.File
	if w.test {
		// the checks of an upload (type, size, scanners); nothing is stored
		_, err = w.a.Files.Check(w.ctx, rc, l.Name)
	} else {
		f, err = w.a.Files.Put(storage.ForOwner(w.ctx, owner), rc, l.Name)
	}
	if err != nil {
		if isFatal(err) {
			return err
		}
		w.refuse(n, l.Ref, l.Kind, l.Name, err)
		return nil
	}
	mime := l.MediaType
	if f != nil {
		mime = f.Mime
		// the run remembers the file with its draft: written again, the
		// file is known; undone, it goes with the draft
		if err := pgx.BeginFunc(w.ctx, w.a.DB, func(tx pgx.Tx) error { return w.keepRef(l.Ref, "draft_file")(w.ctx, tx, draft) }); err != nil {
			return err
		}
		w.written[l.Ref] = draft
	}
	w.draftFiles[l.Ref] = draftFileOf{hash: v.SHA256, name: l.Name, mime: mime, page: l.Element}
	w.res.Counts["file"]++
	w.res.Counts["file_version"]++
	if earlier := len(l.Versions) - 1; earlier > 0 {
		w.item(&w.res.Review, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Title: l.Name, Code: "draft_file_versions", Detail: strconv.Itoa(earlier)})
	}
	return nil
}

// comment writes a comment of a page with its author and time, a reply to
// its comment. A comment on a piece of text becomes a comment of the page
// with the text as a quote; closed ones only with the answer to take them.
// Comments on files are not carried over: the wiki has none.
func (w *importWriter) comment(n int, l *importfile.Line) error {
	if _, done := w.written[l.Ref]; done {
		w.res.Counts["comment"]++
		return nil
	}
	if l.Element == "" {
		w.res.Later["comment_on_file"]++
		return nil
	}
	if l.Resolved && !w.answers.InlineResolved {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Code: "answer_inline"})
		return nil
	}
	page, cat, ok := w.pageOf(l.Element)
	if !ok {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Code: "parent"})
		return nil
	}
	in := content.ImportedComment{Run: w.run, ElementID: page, CategoryID: cat, At: importTime(l.At), Quote: l.Quote, Resolved: l.Resolved,
		Test: w.test, AcceptChange: w.choice(l.Ref).AcceptChange}
	if l.Body != nil {
		in.Body = l.Body.Source
	}
	if id, ok := w.people[l.Author]; ok {
		in.Author = &id
	} else if name, ok := w.names[l.Author]; ok {
		in.AuthorName = name
	} else {
		in.AuthorName = l.AuthorName
	}
	if l.Parent != "" && !w.test {
		var parent int64
		// acl: internal – a comment this run wrote
		if err := w.a.DB.QueryRow(w.ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = $2`, w.run, l.Parent).Scan(&parent); err != nil {
			w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Code: "parent"})
			return nil
		}
		in.ParentID = &parent
	}
	if !w.test {
		in.InTx = w.keepRef(l.Ref, "comment")
	}
	if _, err := w.a.Content.ImportComment(w.ctx, in); err != nil {
		if errors.Is(err, content.ErrNoComments) {
			w.item(&w.res.Skipped, ImportItem{Line: n, Ref: l.Ref, Kind: l.Kind, Code: "invalid", Detail: err.Error()})
			return nil
		}
		if isFatal(err) {
			return err
		}
		w.refuse(n, l.Ref, l.Kind, "", err)
		return nil
	}
	w.res.Counts["comment"]++
	if !w.test {
		w.written[l.Ref] = 0
	}
	return nil
}

// mark carries over a watch, a favorite or a like of a person with an
// account, as that person (they keep only what they may see and do), with
// no notification (decisions of the project owner of 21.12.2026). What is
// left out is counted by kind and reason.
func (w *importWriter) mark(l pendingMark) error {
	left := func(reason string) error { w.res.Left[l.kind+"."+reason]++; return nil }
	if w.answers.SkipMarks {
		return left("answer")
	}
	uid := w.people[l.author]
	if uid == 0 {
		return left("no_account")
	}
	// what it is on, in this wiki
	var typ string
	var id int64
	switch {
	case l.element != "":
		page, _, ok := w.pageOf(l.element)
		if !ok {
			return left("no_target")
		}
		typ, id = "element", page
	case l.category != "":
		cat, ok := w.written[l.category]
		if !ok || w.kinds[l.category] != "" {
			return left("no_target")
		}
		typ, id = "category", cat
	case l.comment != "":
		typ = "comment"
		if !w.test {
			// acl: internal – a comment this run wrote
			if err := w.a.DB.QueryRow(w.ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = $2 AND kind = 'comment'`, w.run, l.comment).Scan(&id); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return left("no_target")
				}
				return err
			}
		}
	default:
		// a file: this wiki has no marks on files (the page of the file is
		// not the same)
		w.res.Later[l.kind+"_file"]++
		return nil
	}
	p, err := w.principal(uid)
	if err != nil {
		return err
	}
	if p == nil {
		return left("no_account")
	}
	ctx := identity.With(w.ctx, p)
	at := importTime(l.at)
	if typ == "comment" && l.kind != "like" {
		// watches and favorites of comments: this wiki has none
		w.res.Later[l.kind+"_comment"]++
		return nil
	}
	switch l.kind {
	case "watch":
		err = w.a.Watch.Import(ctx, typ, id, at, w.test)
	default:
		err = w.a.Content.ImportMark(ctx, content.ImportedMark{Run: w.run, Kind: l.kind, TargetType: typ, TargetID: id, At: at, Test: w.test})
	}
	if err != nil {
		if errors.Is(err, content.ErrNoMarks) {
			w.res.Later[l.kind]++
			return nil
		}
		if isFatal(err) {
			return err
		}
		st, _, _ := apperr.Status(err)
		if st == http.StatusForbidden || st == http.StatusUnauthorized || st == http.StatusNotFound {
			return left("no_view")
		}
		return left("refused")
	}
	w.res.Counts[l.kind]++
	return nil
}

// principal loads the person of a mark once (nil: the account is gone or
// disabled).
func (w *importWriter) principal(uid int64) (*identity.Principal, error) {
	if p, ok := w.principals[uid]; ok {
		return p, nil
	}
	if w.principals == nil {
		w.principals = map[int64]*identity.Principal{}
	}
	p, err := w.a.Auth.LoadPrincipal(w.ctx, uid)
	if err != nil {
		if isFatal(err) {
			return nil, err
		}
		p = nil
	}
	w.principals[uid] = p
	return p, nil
}
