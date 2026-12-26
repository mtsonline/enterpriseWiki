package content

// Writing the full import (plan-import-technik.md, step 2): categories and
// elements with their whole history, as the source had them. Everything
// goes through the checks of the API with the rights of the person who
// imports (the file is hostile input); author and time of every version
// are those of the source. An import has no effects to the outside: no
// notifications, e-mails, webhooks or events to plugins. What follows
// inside the wiki (caches, readable paths, the use of media) follows as
// for every change.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

type importingKey struct{}

// WithImporting marks the changes made with ctx as part of the full import
// of run: they are noted for nothing that reaches outside the wiki.
func WithImporting(ctx context.Context, run int64) context.Context {
	return context.WithValue(ctx, importingKey{}, run)
}

// importRun is the run of the full import ctx writes for (0: none).
func importRun(ctx context.Context) int64 {
	run, _ := ctx.Value(importingKey{}).(int64)
	return run
}

// Importing reports whether ctx writes for the full import. Element types
// use it to create nothing on their own while preparing an imported body
// (see catlist.PrepareSource): what an import creates is named in its file.
func Importing(ctx context.Context) bool { return importRun(ctx) > 0 }

type importTestKey struct{}

// ImportTesting reports whether ctx belongs to the test run of the full
// import, which checks everything and writes nothing.
func ImportTesting(ctx context.Context) bool {
	t, _ := ctx.Value(importTestKey{}).(bool)
	return t
}

// ErrImportChanged marks a body of an import file that storing would
// change: an error of the file, never changed quietly.
var ErrImportChanged = errors.New("storing would change the content")

// ImportedRevision is one version of an imported element.
type ImportedRevision struct {
	Lang, Title, Comment string
	Body                 json.RawMessage
	// Author of the version and its time. AuthorName is the name in the
	// source when no account matched (Author is then who stands in).
	Author     *int64
	AuthorName string
	At         time.Time
}

// ImportChoice is what the person decided for one element after the test
// run: import it although the cleaning changes it (the loss is in the
// report), or although a content policy refuses it (administrators, with
// a reason). Missing rights, types and languages are never passed over.
type ImportChoice struct {
	AcceptChange   bool
	OverrideReason string
}

// ImportedElement is an element of the full import with its history,
// oldest version first (the import file keeps the versions of an element
// together and numbered without gaps; see importfile.Verify).
type ImportedElement struct {
	Run        int64
	CategoryID int64
	Type       string
	Tags       []string
	Position   *int
	CreatedBy  *int64
	CreatedAt  time.Time
	// Trash: the element was in the trash of the source.
	Trash     bool
	Revisions []ImportedRevision
	Choice    ImportChoice
	// Test: check everything, write nothing (the test run).
	Test bool
	// InTx is called in the transaction that writes the element (the run
	// remembers it there, so nothing is created twice).
	InTx func(ctx context.Context, tx pgx.Tx, id int64) error
}

// ImportElement writes an imported element with its whole history in one
// transaction. The person in ctx needs the rights to create it (and to
// delete it, for one in the trash); every version is checked as saving it
// would check it, a content policy that warns is answered as accepted and
// logged, one that refuses refuses the element.
func (s *Service) ImportElement(ctx context.Context, in ImportedElement) (int64, error) {
	if in.Run <= 0 || len(in.Revisions) == 0 {
		return 0, apperr.BadRequest("an imported element needs its run and a version")
	}
	ctx = WithImporting(WithPolicyDecision(ctx, PolicyDecision{AcceptWarnings: true, OverrideReason: in.Choice.OverrideReason}), in.Run)
	if in.Test {
		ctx = context.WithValue(ctx, importTestKey{}, true)
	}
	first := in.Revisions[0]
	plan, err := s.prepareElement(ctx, ElementInput{CategoryID: in.CategoryID, Type: in.Type, Lang: first.Lang, Title: first.Title,
		Body: first.Body, Tags: in.Tags, Position: in.Position, Comment: first.Comment})
	if err != nil {
		return 0, err
	}
	if err := s.importUnchanged(plan.t, first.Body, plan.body, in.Choice); err != nil {
		return 0, err
	}
	// a version without a language has the language of the target, as the
	// first one got it in prepareElement (the format of the import file
	// says so); the later versions are counted per language with it
	first.Lang = plan.in.Lang
	if in.Trash {
		if err := s.require(ctx, in.CategoryID, acl.Delete); err != nil {
			return 0, err
		}
	}
	// every later version: checked as saving it would check it
	type checked struct {
		ImportedRevision
		title  string
		body   json.RawMessage
		policy PolicyNote
	}
	revs := []checked{{ImportedRevision: first, title: plan.title, body: plan.body, policy: plan.policy}}
	last := map[string]json.RawMessage{first.Lang: plan.body}
	for _, r := range in.Revisions[1:] {
		if r.Lang == "" {
			r.Lang = first.Lang
		}
		if !s.validLang(r.Lang) {
			return 0, apperr.BadRequest("language %q is not enabled", r.Lang)
		}
		title, err := cleanTitle(r.Title)
		if err != nil {
			return 0, err
		}
		body, err := plan.t.Normalize(r.Body)
		if err != nil {
			return 0, apperr.BadRequest("invalid body: %v", err)
		}
		if err := s.importUnchanged(plan.t, r.Body, body, in.Choice); err != nil {
			return 0, err
		}
		// blocks whose settings need a permission (guardedmacros.go)
		if err := s.guardMacros(ctx, in.Type, last[r.Lang], body); err != nil {
			return 0, err
		}
		policy, err := s.CheckPolicies(ctx, elementPolicyCheck(0, in.CategoryID, in.Type, r.Lang, title, body, nil))
		if err != nil {
			return 0, err
		}
		last[r.Lang] = body
		revs = append(revs, checked{ImportedRevision: r, title: title, body: body, policy: policy})
	}
	if in.Test {
		return 0, nil
	}
	uid := nullID(ctx)
	var id int64
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if id, _, err = s.writeElement(ctx, tx, plan, in.CategoryID); err != nil {
			return err
		}
		// version 1 is written; the others follow with their numbers per
		// language (a translation is based on the newest version of the
		// original language at its time)
		original := first.Lang
		rev := map[string]int{original: 1}
		titles := map[string]string{original: plan.title}
		latest := map[string]int{original: 0}
		for i, r := range revs[1:] {
			rev[r.Lang]++
			var src *int
			if r.Lang != original {
				v := rev[original]
				src = &v
			}
			var definer *int64
			if s.definerType(in.Type) {
				definer = uid // definitions run with the rights of who imports, never of the source
			}
			if _, err := tx.Exec(ctx, `INSERT INTO element_revisions(element_id, lang, rev, source_rev, title, body, comment, created_by, definer_id, created_at, imported_author)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NULLIF($11, ''))`, id, r.Lang, rev[r.Lang], src, r.title, r.body, r.Comment, r.Author, definer, r.At, r.AuthorName); err != nil {
				return err
			}
			titles[r.Lang] = r.title
			latest[r.Lang] = i + 1
			if err := bindSecrets(ctx, tx, plan.t, id, r.body); err != nil {
				return err
			}
			if err := r.policy.Log(ctx, tx, "element", id); err != nil {
				return err
			}
		}
		// what readers see: the newest version of each language
		for lang, i := range latest {
			if i == 0 {
				continue // version 1 was written with the element
			}
			r := revs[i]
			if err := s.writeMacroData(ctx, tx, id, in.Type, lang, rev[lang], r.body); err != nil {
				return err
			}
			if err := s.index(ctx, tx, id, in.Type, in.CategoryID, lang, r.title, plan.t.Text(r.body), plan.tags); err != nil {
				return err
			}
		}
		// author and time of the source; the versions marked as imported
		lastRev := revs[len(revs)-1]
		if _, err := tx.Exec(ctx, `UPDATE element_revisions SET created_by = CASE WHEN rev = 1 AND lang = $2 THEN $3 ELSE created_by END,
				created_at = CASE WHEN rev = 1 AND lang = $2 THEN $4 ELSE created_at END,
				imported_author = CASE WHEN rev = 1 AND lang = $2 THEN NULLIF($6, '') ELSE imported_author END, import_run = $5, imported_at = now()
			WHERE element_id = $1`, id, original, first.Author, first.At, in.Run, first.AuthorName); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE elements SET titles = $2, created_by = $3, created_at = $4, updated_by = $5, updated_at = $6 WHERE id = $1`,
			id, titles, in.CreatedBy, in.CreatedAt, lastRev.Author, lastRev.At); err != nil {
			return err
		}
		if in.Trash {
			if _, err := tx.Exec(ctx, `UPDATE elements SET deleted_at = now(), deleted_by = $2, trash_root = true WHERE id = $1`, id, uid); err != nil {
				return err
			}
		}
		if err := audit.Log(ctx, tx, "element.import", "element", id, nil, map[string]any{"run": in.Run, "versions": len(revs), "trash": in.Trash}); err != nil {
			return err
		}
		if in.InTx != nil {
			return in.InTx(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	plan.afterCommit(ctx, s, id, 0)
	if in.Trash {
		s.fire(ctx, "delete", "element", id)
	}
	return id, nil
}

// importUnchanged refuses a body that storing changed: an import file
// holds what the wiki stores (see importfile.PageBody). The person may
// accept the change after the test run (the cleaned body is stored).
func (s *Service) importUnchanged(t ElementType, raw, stored json.RawMessage, choice ImportChoice) error {
	if choice.AcceptChange {
		return nil
	}
	if k, ok := t.(KeepChecker); ok {
		if err := k.CheckKept(raw); err != nil {
			return fmt.Errorf("%w: %v", ErrImportChanged, err)
		}
		return nil
	}
	// Settings (format config) name what differs from the defaults and the
	// type fills in the rest: nothing the file says may be changed or
	// dropped, what the type adds is no change. A page body names all of
	// its few keys, so the same check is equality there.
	var a, b any
	if json.Unmarshal(raw, &a) != nil || json.Unmarshal(stored, &b) != nil || !importKept(a, b) {
		return fmt.Errorf("%w: the cleaning of the wiki changes the content", ErrImportChanged)
	}
	return nil
}

// importKept reports whether everything of file is in stored unchanged:
// every key of an object with its value, every entry of a list at its
// place (a list keeps its length; an added, dropped or moved entry is a
// change).
func importKept(file, stored any) bool {
	switch f := file.(type) {
	case map[string]any:
		s, ok := stored.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range f {
			sv, ok := s[k]
			if !ok || !importKept(v, sv) {
				return false
			}
		}
		return true
	case []any:
		s, ok := stored.([]any)
		if !ok || len(s) != len(f) {
			return false
		}
		for i := range f {
			if !importKept(f[i], s[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(file, stored)
}

// ImportDraftAllowed checks what writing a draft of type typ in category
// needs (the right to create there and the checks of the type, for an
// attachment the permission to add files), without writing it: the test run
// of a draft whose content does not exist yet (the file of an attachment is
// stored only when writing).
func (s *Service) ImportDraftAllowed(ctx context.Context, categoryID int64, typ string) error {
	if err := s.require(ctx, categoryID, acl.Create); err != nil {
		return err
	}
	if s.Type(typ) == nil {
		return apperr.BadRequest("unknown or disabled element type %q", typ)
	}
	return s.guardCreate(ctx, typ, categoryID)
}

// ImportedCategory is a category of the full import.
type ImportedCategory struct {
	Run      int64
	ParentID *int64
	Lang     string
	Title    string
	Position *int
	// Test: check everything, write nothing (the test run).
	Test bool
	// InTx is called in the transaction that writes the category.
	InTx func(ctx context.Context, tx pgx.Tx, id int64) error
}

// ImportCategory writes an imported category with the checks of creating
// one, without effects to the outside.
func (s *Service) ImportCategory(ctx context.Context, in ImportedCategory) (int64, error) {
	if in.Run <= 0 {
		return 0, apperr.BadRequest("an imported category needs its run")
	}
	ctx = WithImporting(ctx, in.Run)
	lang := in.Lang
	if lang == "" || !s.validLang(lang) {
		lang = s.cfg.Get().I18n.DefaultLanguage
	}
	plan, err := s.prepareCategory(ctx, CategoryInput{ParentID: in.ParentID, Titles: map[string]string{lang: in.Title}, Position: in.Position})
	if err != nil || in.Test {
		return 0, err
	}
	var id int64
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if id, _, err = s.writeCategory(ctx, tx, plan, plan.in.ParentID); err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, "category.import", "category", id, nil, map[string]any{"run": in.Run}); err != nil {
			return err
		}
		if in.InTx != nil {
			return in.InTx(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.aclChanged(ctx)
	s.fire(ctx, "create", "category", id)
	return id, nil
}

// ImportedDraft is an element the source had not published: it becomes a
// draft of a new element (the wiki keeps one unpublished state per
// language and no history of it).
type ImportedDraft struct {
	Run        int64
	CategoryID int64
	Type       string
	Tags       []string
	Revision   ImportedRevision
	// CreatedBy is who wrote it in the source: a draft is seen by its
	// author and by those who may edit in the category.
	CreatedBy *int64
	CreatedAt time.Time
	Choice    ImportChoice
	// Test: check everything, write nothing (the test run).
	Test bool
	InTx func(ctx context.Context, tx pgx.Tx, id int64) error
}

// ImportDraft writes an imported draft with the checks of saving one.
func (s *Service) ImportDraft(ctx context.Context, in ImportedDraft) (int64, error) {
	if in.Run <= 0 {
		return 0, apperr.BadRequest("an imported draft needs its run")
	}
	ctx = WithImporting(ctx, in.Run)
	if err := s.require(ctx, in.CategoryID, acl.Create); err != nil {
		return 0, err
	}
	if err := s.guardCreate(ctx, in.Type, in.CategoryID); err != nil {
		return 0, err
	}
	r := in.Revision
	if r.Lang == "" {
		// without a language the draft has the language of the target
		r.Lang = s.spaceLanguage(ctx, in.CategoryID)
	}
	if !s.validLang(r.Lang) {
		return 0, apperr.BadRequest("language %q is not enabled", r.Lang)
	}
	t := s.Type(in.Type)
	if t == nil {
		return 0, apperr.BadRequest("unknown or disabled element type %q", in.Type)
	}
	title, err := cleanTitle(r.Title)
	if err != nil {
		return 0, err
	}
	body, err := t.Normalize(r.Body)
	if err != nil {
		return 0, apperr.BadRequest("invalid body: %v", err)
	}
	if err := s.importUnchanged(t, r.Body, body, in.Choice); err != nil {
		return 0, err
	}
	// a draft is published by someone with these rights later; a block
	// that needs a permission is checked then, and here already
	if err := s.guardMacros(ctx, in.Type, nil, body); err != nil {
		return 0, err
	}
	tags, err := NormalizeTags(in.Tags)
	if err != nil || in.Test {
		return 0, err
	}
	var id int64
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := writeDraft(ctx, tx, &id, DraftInput{CategoryID: in.CategoryID, Type: in.Type, Lang: r.Lang, Title: title, Comment: r.Comment}, body, tags, nullID(ctx), nil); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE element_drafts SET created_by = $2, updated_by = $3, created_at = $4, updated_at = $5 WHERE id = $1`,
			id, in.CreatedBy, r.Author, in.CreatedAt, r.At); err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, "draft.import", "draft", id, nil, map[string]any{"run": in.Run, "category_id": in.CategoryID}); err != nil {
			return err
		}
		if in.InTx != nil {
			return in.InTx(ctx, tx, id)
		}
		return nil
	})
	return id, err
}
