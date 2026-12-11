package content

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// Convertible is implemented by element types that take the bodies of
// other types unchanged (decision of the project owner, 11.12.2026: an
// element changes its type only between types that declare themselves
// compatible). ConvertsFrom names those types; the change runs the body
// through Normalize of the new type, so a body it does not accept stops it.
type Convertible interface {
	ConvertsFrom() []string
}

// convertsFrom reports whether elements of type from may become type to.
// Types with rights of their own, definitions run with a person's rights,
// secrets, references, links and blocks never change their type: what
// they guarantee would not carry over.
func (s *Service) convertsFrom(from, to string) bool {
	if from == to {
		return false
	}
	tt, ft := s.Type(to), s.Type(from)
	if tt == nil || ft == nil {
		return false
	}
	for _, t := range []ElementType{tt, ft} {
		_, guard := t.(Guard)
		_, definer := t.(Definer)
		_, secrets := t.(SecretHolder)
		_, ref := t.(Reference)
		_, link := t.(Linker)
		if guard || definer || secrets || ref || link || s.unlisted(t.TypeID()) {
			return false
		}
	}
	c, ok := tt.(Convertible)
	return ok && slices.Contains(c.ConvertsFrom(), from)
}

// TypeChoice is a type an element can change to.
type TypeChoice struct {
	ID     string            `json:"id"`
	Labels map[string]string `json:"labels"`
}

// TypeChoices lists the types element id can change to (needs the right
// to edit it; empty for an element of an instance such as a blog post).
func (s *Service) TypeChoices(ctx context.Context, id int64) ([]TypeChoice, error) {
	e, err := s.loadElement(ctx, s.pool, id, false)
	if err != nil {
		return nil, err
	}
	if err := s.requireElement(ctx, e, acl.Edit); err != nil {
		return nil, err
	}
	out := []TypeChoice{}
	if e.OwnerInstance != nil {
		return out, nil
	}
	for _, info := range s.Types() {
		if s.convertsFrom(e.Type, info.ID) && s.spaceAllows(ctx, info.ID, e.CategoryID) == nil {
			out = append(out, TypeChoice{ID: info.ID, Labels: info.Labels})
		}
	}
	return out, nil
}

// ChangeType changes the type of element id (right to edit it, and the
// new type allowed in its category). Every language gets a new revision
// with its body checked by the new type, in one transaction with the
// type, the search index and the audit log; older revisions stay as they
// were.
func (s *Service) ChangeType(ctx context.Context, id int64, to string) (*ElementView, error) {
	e, err := s.loadElement(ctx, s.pool, id, false)
	if err != nil {
		return nil, err
	}
	if err := s.requireElement(ctx, e, acl.Edit); err != nil {
		return nil, err
	}
	if e.OwnerInstance != nil {
		return nil, apperr.BadRequest("an element of an instance (a blog post …) keeps its type")
	}
	if !s.convertsFrom(e.Type, to) {
		return nil, apperr.BadRequest("this element cannot change to the type %q", to)
	}
	if err := s.spaceAllows(ctx, to, e.CategoryID); err != nil {
		return nil, err
	}
	t := s.Type(to)
	var noted int64
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		// acl: internal – row lock after requireElement
		var cur string
		if err := tx.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1 FOR UPDATE`, id).Scan(&cur); err != nil {
			return err
		}
		if cur != e.Type {
			return apperr.Conflict("the element was changed meanwhile")
		}
		type latest struct {
			lang  string
			rev   int
			src   *int
			title string
			body  json.RawMessage
		}
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (lang) lang, rev, source_rev, title, body FROM element_revisions
			WHERE element_id=$1 ORDER BY lang, rev DESC`, id)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (latest, error) {
			var l latest
			err := r.Scan(&l.lang, &l.rev, &l.src, &l.title, &l.body)
			return l, err
		})
		if err != nil {
			return err
		}
		uid := nullID(ctx)
		for _, l := range list {
			body, err := t.Normalize(l.body)
			if err != nil {
				return apperr.BadRequest("the content in %s does not fit the type %q: %v", l.lang, to, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO element_revisions(element_id, lang, rev, source_rev, title, body, comment, created_by)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, id, l.lang, l.rev+1, l.src, l.title, body, "Type changed from "+e.Type+" to "+to, uid); err != nil {
				return err
			}
			if err := s.writeMacroData(ctx, tx, id, to, l.lang, l.rev+1, body); err != nil {
				return err
			}
			if err := s.index(ctx, tx, id, to, e.CategoryID, l.lang, l.title, t.Text(body), e.Tags); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE elements SET type=$2, updated_at=now(), updated_by=$3 WHERE id=$1`, id, to, uid); err != nil {
			return err
		}
		if noted, err = s.note(ctx, tx, "update", "element", id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "element.type", "element", id, map[string]any{"type": e.Type}, map[string]any{"type": to})
	})
	if err != nil {
		return nil, err
	}
	s.fireNoted(ctx, noted, "update", "element", id)
	return s.GetElement(ctx, id, "", true)
}
