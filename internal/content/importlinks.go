package content

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// ImportRelink puts the numbers and addresses of the wiki in the place of
// the addresses of the import file in the versions one run of the full
// import wrote of one element (plan-import-schritt4-5-technik.md, B). The
// addresses are stand-ins of the import, not content of the source: the
// versions keep their author and time, and no version is added. Versions
// the run did not write stay as they are. rewrite gets the type and a body
// and returns the new body, or nil to keep it. What readers see is brought
// up to date as saving does (search, data of blocks, the use of media),
// with nothing sent outside. inTx runs in the same transaction (the run
// remembers there that the element is done). It returns how many versions
// changed.
func (s *Service) ImportRelink(ctx context.Context, run, id int64, rewrite func(typ string, body json.RawMessage) json.RawMessage,
	inTx func(ctx context.Context, tx pgx.Tx) error) (int, error) {
	if run == 0 {
		return 0, apperr.BadRequest("an imported element needs its run")
	}
	ctx = WithImporting(ctx, run)
	changed := 0
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		var typ string
		var cat int64
		var tags []string
		// acl: internal – an element this run wrote, locked while its versions change
		if err := tx.QueryRow(ctx, `SELECT type, category_id, tags FROM elements WHERE id = $1 FOR UPDATE`, id).Scan(&typ, &cat, &tags); err != nil {
			return err
		}
		t := s.Type(typ)
		rows, err := tx.Query(ctx, `SELECT r.id, r.lang, r.rev, r.title, r.body,
				r.rev = (SELECT max(x.rev) FROM element_revisions x WHERE x.element_id = r.element_id AND x.lang = r.lang)
			FROM element_revisions r WHERE r.element_id = $1 AND r.import_run = $2 ORDER BY r.lang, r.rev`, id, run)
		if err != nil {
			return err
		}
		type version struct {
			id      int64
			lang    string
			rev     int
			title   string
			body    json.RawMessage
			current bool
		}
		var versions []version
		for rows.Next() {
			var v version
			if err := rows.Scan(&v.id, &v.lang, &v.rev, &v.title, &v.body, &v.current); err != nil {
				rows.Close()
				return err
			}
			versions = append(versions, v)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, v := range versions {
			body := rewrite(typ, v.body)
			if body == nil || bytes.Equal(body, v.body) {
				continue
			}
			if !json.Valid(body) {
				return apperr.BadRequest("the addresses of version %d could not be put in place", v.rev)
			}
			if _, err := tx.Exec(ctx, `UPDATE element_revisions SET body = $2 WHERE id = $1`, v.id, body); err != nil {
				return err
			}
			changed++
			if !v.current || t == nil {
				continue
			}
			// what readers see: the newest version of each language
			if err := s.writeMacroData(ctx, tx, id, typ, v.lang, v.rev, body); err != nil {
				return err
			}
			if err := s.index(ctx, tx, id, typ, cat, v.lang, v.title, t.Text(body), tags); err != nil {
				return err
			}
		}
		if changed > 0 {
			if err := audit.Log(ctx, tx, "element.import_links", "element", id, nil, map[string]any{"run": run, "versions": changed}); err != nil {
				return err
			}
		}
		if inTx != nil {
			return inTx(ctx, tx)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if changed > 0 {
		s.fire(ctx, "update", "element", id)
	}
	return changed, nil
}

// ImportRelinkDraft is ImportRelink for a draft the run wrote: rewrite puts
// the addresses of the wiki in its body, in one transaction with inTx (the
// run remembers it there). The draft must be one of this run (import_refs).
func (s *Service) ImportRelinkDraft(ctx context.Context, run, id int64, rewrite func(typ string, body json.RawMessage) json.RawMessage,
	inTx func(ctx context.Context, tx pgx.Tx) error) (bool, error) {
	if run == 0 {
		return false, apperr.BadRequest("an imported draft needs its run")
	}
	changed := false
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		var typ string
		var raw json.RawMessage
		// acl: internal – a draft this run wrote (import_refs), locked while it changes
		if err := tx.QueryRow(ctx, `SELECT d.type, d.body FROM element_drafts d
			JOIN import_refs r ON r.target_id = d.id AND r.run_id = $2 AND r.kind = 'draft'
			WHERE d.id = $1 FOR UPDATE OF d`, id, run).Scan(&typ, &raw); err != nil {
			return err
		}
		body := rewrite(typ, raw)
		if body != nil && !bytes.Equal(body, raw) {
			if !json.Valid(body) {
				return apperr.BadRequest("the addresses of the draft could not be put in place")
			}
			if _, err := tx.Exec(ctx, `UPDATE element_drafts SET body = $2 WHERE id = $1`, id, body); err != nil {
				return err
			}
			changed = true
			if err := audit.Log(ctx, tx, "draft.import_links", "draft", id, nil, map[string]any{"run": run}); err != nil {
				return err
			}
		}
		if inTx != nil {
			return inTx(ctx, tx)
		}
		return nil
	})
	return changed, err
}
