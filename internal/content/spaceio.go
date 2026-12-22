package content

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Export and import of a category tree (e.g. a space) as JSON Lines: one
// header line, then categories (parents first, each with its own settings),
// elements with the latest revision of every language, and the page
// templates of the exported category.
// Permissions and files are not part of the package (they depend on the
// installation); bodies keep their links.

// ExportFormat identifies the package format.
const ExportFormat = "ewiki-space"

// MaxImportBytes limits an import package.
const MaxImportBytes = 50 << 20

// MaxImportLine limits one line (an element with all languages).
const MaxImportLine = 8 << 20

type ioHeader struct {
	Format     string    `json:"format"`
	Version    int       `json:"version"`
	ExportedAt time.Time `json:"exported_at"`
}

type ioRevision struct {
	Lang  string          `json:"lang"`
	Title string          `json:"title"`
	Body  json.RawMessage `json:"body"`
}

type ioLine struct {
	Kind string `json:"kind"` // category | element | template
	// category
	Ref          int64             `json:"ref,omitempty"`
	Parent       int64             `json:"parent,omitempty"`
	Titles       map[string]string `json:"titles,omitempty"`
	Descriptions map[string]string `json:"descriptions,omitempty"`
	Tags         []string          `json:"tags,omitempty"`
	Template     string            `json:"template,omitempty"`
	Space        *Space            `json:"space,omitempty"` // own settings (packages of older versions: of the top only)
	OriginalLang string            `json:"original_lang,omitempty"`
	// element
	Category  int64        `json:"category,omitempty"`
	Type      string       `json:"type,omitempty"`
	Revisions []ioRevision `json:"revisions,omitempty"`
	// PluginData: values of SDK plugins of portable kinds, by kind
	PluginData map[string]json.RawMessage `json:"plugin_data,omitempty"`
	// template
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Lang        string          `json:"lang,omitempty"`
	Title       string          `json:"title,omitempty"`
	Body        json.RawMessage `json:"body,omitempty"`
	// TemplateKind: page or block (packages of older versions: page);
	// Variables: those of a page template
	TemplateKind string             `json:"template_kind,omitempty"`
	Variables    []TemplateVariable `json:"variables,omitempty"`
}

// ExportTree writes a category with everything below it (Manage on it; only
// what the caller may view).
func (s *Service) ExportTree(ctx context.Context, id int64, w io.Writer) error {
	if err := s.requirePart(ctx, id, "core.export.category"); err != nil {
		return err
	}
	if s.acl.Classification(ctx, id) >= acl.StrictConfidential {
		return apperr.Forbidden("strictly confidential content is not exported")
	}
	src, err := s.loadCategory(ctx, s.pool, id, false)
	if err != nil {
		return err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+catCols+` FROM categories c WHERE c.path <@ $1::ltree AND c.deleted_at IS NULL ORDER BY nlevel(c.path), c.position, c.id`, pathString(src.Path))
	if err != nil {
		return err
	}
	tree, err := pgx.CollectRows(rows, scanCategory)
	if err != nil {
		return err
	}
	if tree, err = s.decorate(ctx, tree); err != nil { // only visible ones
		return err
	}
	// the own settings of every category, in one query
	settings := map[int64]Space{}
	srows, err := s.pool.Query(ctx, `SELECT id, space FROM categories WHERE path <@ $1::ltree AND deleted_at IS NULL AND space <> '{}'`, pathString(src.Path))
	if err != nil {
		return err
	}
	type own struct {
		id  int64
		raw []byte
	}
	owns, err := pgx.CollectRows(srows, func(r pgx.CollectableRow) (own, error) {
		var o own
		return o, r.Scan(&o.id, &o.raw)
	})
	if err != nil {
		return err
	}
	for _, o := range owns {
		var sp Space
		if json.Unmarshal(o.raw, &sp) == nil {
			settings[o.id] = general(sp)
		}
	}
	enc := json.NewEncoder(w)
	if err := enc.Encode(ioHeader{Format: ExportFormat, Version: 1, ExportedAt: time.Now().UTC()}); err != nil {
		return err
	}
	seen := map[int64]bool{}
	for _, c := range tree {
		if c.ID != src.ID && (c.ParentID == nil || !seen[*c.ParentID]) {
			continue // parent not visible
		}
		seen[c.ID] = true
		l := ioLine{Kind: "category", Ref: c.ID, Titles: c.Titles, Descriptions: c.Descriptions, Tags: c.Tags, Template: c.Template, OriginalLang: c.OriginalLang}
		if c.ID != src.ID {
			l.Parent = *c.ParentID
		}
		if sp, ok := settings[c.ID]; ok {
			l.Space = &sp
		}
		if err := enc.Encode(l); err != nil {
			return err
		}
		if err := s.exportElements(ctx, c.ID, enc); err != nil {
			return err
		}
	}
	// the page templates of the exported category
	trows, err := s.pool.Query(ctx, `SELECT name, description, type, lang, title, body, kind, variables FROM element_templates WHERE space_id=$1 ORDER BY id`, src.ID)
	if err != nil {
		return err
	}
	defer trows.Close()
	for trows.Next() {
		l := ioLine{Kind: "template"}
		var vars []byte
		if err := trows.Scan(&l.Name, &l.Description, &l.Type, &l.Lang, &l.Title, &l.Body, &l.TemplateKind, &vars); err != nil {
			return err
		}
		if err := json.Unmarshal(vars, &l.Variables); err != nil {
			return err
		}
		if err := enc.Encode(l); err != nil {
			return err
		}
	}
	if err := trows.Err(); err != nil {
		return err
	}
	_ = audit.Log(ctx, s.pool, "category.export", "category", id, nil, map[string]any{"categories": len(seen)})
	return nil
}

func (s *Service) exportElements(ctx context.Context, cat int64, enc *json.Encoder) error {
	// pages the caller may view (their own rights apply); strictly
	// confidential pages are not exported
	f, err := s.acl.ElementFilter(ctx, identity.From(ctx), acl.View)
	if err != nil {
		return err
	}
	args := []any{cat}
	// acl: filtered (ElementFilter)
	rows, err := s.pool.Query(ctx, `SELECT e.id, e.type, e.original_lang, e.tags FROM elements e WHERE e.category_id=$1 AND e.deleted_at IS NULL
		AND e.classification < 3 AND `+f.SQL("e", &args)+` ORDER BY e.position, e.id`, args...)
	if err != nil {
		return err
	}
	type el struct {
		id         int64
		typ, olang string
		tags       []string
	}
	var list []el
	for rows.Next() {
		var x el
		if err := rows.Scan(&x.id, &x.typ, &x.olang, &x.tags); err != nil {
			rows.Close()
			return err
		}
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	ids := make([]int64, len(list))
	for i, x := range list {
		ids[i] = x.id
	}
	values, err := s.exportPluginValues(ctx, ids)
	if err != nil {
		return err
	}
	for _, x := range list {
		rrows, err := s.pool.Query(ctx, `SELECT r.lang, r.title, r.body FROM element_revisions r
			WHERE r.element_id=$1 AND r.rev = (SELECT max(rev) FROM element_revisions y WHERE y.element_id=$1 AND y.lang=r.lang)
			ORDER BY (r.lang = $2) DESC, r.lang`, x.id, x.olang)
		if err != nil {
			return err
		}
		revs, err := pgx.CollectRows(rrows, func(r pgx.CollectableRow) (ioRevision, error) {
			var v ioRevision
			return v, r.Scan(&v.Lang, &v.Title, &v.Body)
		})
		if err != nil {
			return err
		}
		if err := enc.Encode(ioLine{Kind: "element", Category: cat, Type: x.typ, OriginalLang: x.olang, Tags: x.tags, Revisions: revs, PluginData: values[x.id]}); err != nil {
			return err
		}
	}
	return nil
}

// ImportResult reports an import.
type ImportResult struct {
	CategoryID int64    `json:"category_id"`
	Categories int      `json:"categories"`
	Elements   int      `json:"elements"`
	Templates  int      `json:"templates"`
	Skipped    []string `json:"skipped"`
}

// ImportTree reads a package below parent (0 = a new top-level category; needs the rights
// to create there). Everything goes through the normal checks: element
// types and bodies are validated and cleaned like when saved in the editor.
func (s *Service) ImportTree(ctx context.Context, parent int64, r io.Reader) (*ImportResult, error) {
	sc := bufio.NewScanner(io.LimitReader(r, MaxImportBytes))
	sc.Buffer(make([]byte, 64<<10), MaxImportLine)
	if !sc.Scan() {
		return nil, apperr.BadRequest("empty package")
	}
	var head ioHeader
	if err := json.Unmarshal(sc.Bytes(), &head); err != nil || head.Format != ExportFormat || head.Version != 1 {
		return nil, apperr.BadRequest("not an export package of this wiki (format %s, version 1)", ExportFormat)
	}
	res := &ImportResult{Skipped: []string{}}
	skip := func(format string, a ...any) {
		if len(res.Skipped) < 200 {
			res.Skipped = append(res.Skipped, fmt.Sprintf(format, a...))
		}
	}
	mapping := map[int64]int64{}
	line := 1
	for sc.Scan() {
		line++
		var l ioLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			skip("line %d: invalid JSON", line)
			continue
		}
		switch l.Kind {
		case "category":
			var p *int64
			if len(mapping) == 0 {
				if parent != 0 {
					p = &parent
				}
			} else if np, ok := mapping[l.Parent]; ok {
				p = &np
			} else {
				skip("line %d: category without parent", line)
				continue
			}
			in := CategoryInput{ParentID: p, Titles: l.Titles, Descriptions: l.Descriptions, Tags: l.Tags}
			if l.Template != "" && s.TemplateOK(ctx, l.Template) {
				in.Template = &l.Template
			}
			if l.OriginalLang != "" && s.validLang(l.OriginalLang) {
				in.OriginalLang = &l.OriginalLang
			}
			c, err := s.CreateCategory(ctx, in)
			if err != nil {
				if len(mapping) == 0 {
					return nil, err // no place to import to
				}
				skip("line %d: category %q: %v", line, anyText(l.Titles), err)
				continue
			}
			if len(mapping) == 0 {
				res.CategoryID = c.ID
			}
			// its own settings (not offered as template: that stays a choice here)
			if l.Space != nil {
				if _, err := s.SetCategorySettings(ctx, c.ID, general(*l.Space)); err != nil {
					skip("line %d: settings of %q: %v", line, anyText(l.Titles), err)
				}
			}
			mapping[l.Ref] = c.ID
			res.Categories++
		case "element":
			cat, ok := mapping[l.Category]
			if !ok || len(l.Revisions) == 0 {
				skip("line %d: element without category or content", line)
				continue
			}
			first := l.Revisions[0]
			v, err := s.CreateElement(ctx, ElementInput{CategoryID: cat, Type: l.Type, Lang: first.Lang, Title: first.Title, Body: first.Body, Tags: l.Tags, Comment: "Imported"})
			if err != nil {
				skip("line %d: %q: %v", line, first.Title, err)
				continue
			}
			for _, rv := range l.Revisions[1:] {
				zero := 0
				if _, err := s.SaveElement(ctx, v.ID, SaveInput{Lang: rv.Lang, Title: rv.Title, Body: rv.Body, Comment: "Imported", BaseRev: &zero}); err != nil {
					skip("line %d: %q (%s): %v", line, rv.Title, rv.Lang, err)
				}
			}
			left, err := s.importPluginValues(ctx, v.ID, l.PluginData)
			if err != nil {
				return nil, err
			}
			for _, kind := range left {
				skip("line %d: %q: the data %s (no plugin here takes it, or it no longer matches)", line, first.Title, kind)
			}
			res.Elements++
		case "template":
			if res.CategoryID == 0 {
				continue // page templates belong to the imported category
			}
			if _, err := s.SaveTemplate(ctx, 0, TemplateInput{Name: l.Name, Description: l.Description, Kind: l.TemplateKind, Type: l.Type, Lang: l.Lang, Title: l.Title, Body: l.Body, Variables: l.Variables, SpaceID: res.CategoryID}); err != nil {
				skip("line %d: template %q: %v", line, l.Name, err)
				continue
			}
			res.Templates++
		default:
			skip("line %d: unknown kind %q", line, l.Kind)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, apperr.BadRequest("package too large or broken: %v", err)
	}
	if res.CategoryID == 0 {
		return nil, apperr.BadRequest("the package contains no category")
	}
	_ = audit.Log(ctx, s.pool, "category.import", "category", res.CategoryID, nil, map[string]any{"categories": res.Categories, "elements": res.Elements, "skipped": len(res.Skipped)})
	return res, nil
}

func anyText(m map[string]string) string {
	for _, v := range m {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
