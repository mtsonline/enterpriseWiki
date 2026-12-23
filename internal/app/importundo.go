package app

// Undoing a run of the full import (decision of the project owner of
// 22.12.2026): a written run is undone as a whole while nothing it wrote
// was edited after its writing. Its top categories go to the trash with
// everything in them (they can be restored until the retention removes
// them); its templates, redirects, old identifiers and the groups it
// created are deleted, each with what it was in the audit log. Edited
// means: a new version or draft of a page of the run, a page, file or
// category added in its categories, a changed page, category, file,
// template or rule, a comment or property changed (asked of their
// plugins), a group of the run used outside it. Reactions, watches and
// favorites do not count. The run is then undone no more; the wiki names
// what changed.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// maxUndoChanges bounds the changes named when a run is not undone.
const maxUndoChanges = 50

// UndoTarget is one thing undoing a run removes.
type UndoTarget struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// ImportUndoPlan says what undoing a run would remove, or what changed
// after its writing (then it is not undone).
type ImportUndoPlan struct {
	// Categories are the top categories of the run: they go to the trash
	// with everything in them
	Categories []UndoTarget `json:"categories"`
	Elements   int          `json:"elements"`
	Drafts     int          `json:"drafts"`
	Files      int          `json:"files"`
	Comments   int          `json:"comments"`
	Templates  []UndoTarget `json:"templates"`
	Redirects  int          `json:"redirects"`
	Groups     []UndoTarget `json:"groups"`
	OldIDs     int          `json:"old_ids"`
	// Changed is what changed after the writing (at most 50); with any,
	// the run is not undone
	Changed []content.ImportChange `json:"changed"`
	// WrittenAt is the end of the last writing of the run
	WrittenAt *time.Time `json:"written_at,omitempty"`
}

// undoRun is what a run holds for undoing it.
type undoRun struct {
	id        int64
	state     string
	fileName  string
	writtenAt time.Time
	refs      map[string][]int64 // kind -> targets
}

// loadUndoRun reads a run that may be undone: written (also a writing that
// failed part of the way) or being undone.
func (a *App) loadUndoRun(ctx context.Context, q db.Querier, id int64, lock bool) (*undoRun, error) {
	r := &undoRun{id: id, refs: map[string][]int64{}}
	var at *time.Time
	sql := `SELECT state, file_name, written_at FROM import_runs WHERE id = $1`
	if lock {
		sql += ` FOR UPDATE`
	}
	if err := q.QueryRow(ctx, sql, id).Scan(&r.state, &r.fileName, &at); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.NotFound("import run")
		}
		return nil, err
	}
	if r.state != "written" && r.state != "write_failed" && r.state != "undoing" {
		return nil, apperr.Conflict("only a written import can be undone")
	}
	if at == nil {
		return nil, apperr.Conflict("only a written import can be undone")
	}
	r.writtenAt = *at
	rows, err := q.Query(ctx, `SELECT kind, target_id FROM import_refs WHERE run_id = $1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var target int64
		if err := rows.Scan(&kind, &target); err != nil {
			return nil, err
		}
		r.refs[kind] = append(r.refs[kind], target)
	}
	return r, rows.Err()
}

// groupMarker is the description a group created by the run carries
// (importWriter.group).
func (r *undoRun) groupMarker() string {
	return fmt.Sprintf("Imported from %s (import %d)", previewText(r.fileName, 200), r.id)
}

// ImportUndoPreview says what undoing a run would remove and what changed
// after its writing.
func (a *App) ImportUndoPreview(ctx context.Context, id int64) (*ImportUndoPlan, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	r, err := a.loadUndoRun(ctx, a.DB, id, false)
	if err != nil {
		return nil, err
	}
	plan, err := a.undoPlan(ctx, r)
	if err != nil {
		return nil, err
	}
	if r.state != "undoing" {
		if plan.Changed, err = a.importChanges(ctx, r); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

// undoPlan lists what undoing the run removes.
func (a *App) undoPlan(ctx context.Context, r *undoRun) (*ImportUndoPlan, error) {
	at := r.writtenAt
	plan := &ImportUndoPlan{Categories: []UndoTarget{}, Templates: []UndoTarget{}, Groups: []UndoTarget{}, Changed: []content.ImportChange{},
		Elements: len(r.refs["element"]), Drafts: len(r.refs["draft"]), Files: len(r.refs["file"]), Comments: len(r.refs["comment"]),
		Redirects: len(r.refs["redirect"]), WrittenAt: &at}
	// acl: internal – the caller may import (core.import.run); every removal
	// checks the rights of the caller again
	rows, err := a.DB.Query(ctx, `SELECT c.id, coalesce(c.titles->>$3, c.titles->>'en', '') FROM categories c
		WHERE c.id = ANY($1) AND c.deleted_at IS NULL AND (c.parent_id IS NULL OR NOT c.parent_id = ANY($1))
		ORDER BY c.id LIMIT $2`, r.refs["category"], maxUndoChanges, a.Content.DefaultLanguage())
	if err != nil {
		return nil, err
	}
	if plan.Categories, err = pgx.CollectRows(rows, pgx.RowToStructByPos[UndoTarget]); err != nil {
		return nil, err
	}
	rows, err = a.DB.Query(ctx, `SELECT id, name FROM element_templates WHERE id = ANY($1) ORDER BY id`, r.refs["template"])
	if err != nil {
		return nil, err
	}
	if plan.Templates, err = pgx.CollectRows(rows, pgx.RowToStructByPos[UndoTarget]); err != nil {
		return nil, err
	}
	groups, err := a.runGroups(ctx, r)
	if err != nil {
		return nil, err
	}
	plan.Groups = groups
	// acl: internal – as above
	if err := a.DB.QueryRow(ctx, `SELECT count(*) FROM import_old_ids WHERE run_id = $1`, r.id).Scan(&plan.OldIDs); err != nil {
		return nil, err
	}
	return plan, nil
}

// runGroups are the groups the run created: noted in its refs, or (a run
// stopped between creating and noting one) carrying its description.
func (a *App) runGroups(ctx context.Context, r *undoRun) ([]UndoTarget, error) {
	// acl: internal – the caller may import; deleting checks the rights again
	rows, err := a.DB.Query(ctx, `SELECT id, name FROM groups WHERE id = ANY($1) OR description = $2 ORDER BY id`, r.refs["group"], r.groupMarker())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[UndoTarget])
}

// importChanges lists what changed after the writing of the run (at most
// maxUndoChanges).
func (a *App) importChanges(ctx context.Context, r *undoRun) ([]content.ImportChange, error) {
	since := r.writtenAt
	cats, elems, drafts, files := r.refs["category"], r.refs["element"], r.refs["draft"], r.refs["file"]
	groups, err := a.runGroups(ctx, r)
	if err != nil {
		return nil, err
	}
	groupIDs := make([]int64, len(groups))
	for i, g := range groups {
		groupIDs[i] = g.ID
	}
	lang := a.Content.DefaultLanguage()
	// every part names kind, id, title, what and when; the categories of
	// the run with everything below them
	// acl: internal – the caller may import (core.import.run); only titles
	// of what the run wrote and of what was added to its categories
	rows, err := a.DB.Query(ctx, `
	WITH cats AS (SELECT c.id, c.path FROM categories c WHERE c.id = ANY($1)),
	     sub AS (SELECT c.id FROM categories c WHERE EXISTS (SELECT 1 FROM cats WHERE c.path <@ cats.path))
	SELECT * FROM (
		SELECT 'element' AS kind, e.id, coalesce(e.titles->>$7, e.titles->>'en', '') AS title, 'version' AS what, max(v.created_at) AS at
			FROM element_revisions v JOIN elements e ON e.id = v.element_id
			WHERE v.element_id = ANY($2) AND v.import_run IS DISTINCT FROM $8 GROUP BY e.id
		UNION ALL
		SELECT 'element', e.id, coalesce(e.titles->>$7, e.titles->>'en', ''), CASE WHEN e.deleted_at > $5 THEN 'deleted' ELSE 'edited' END,
				greatest(e.updated_at, e.deleted_at)
			FROM elements e WHERE e.id = ANY($2) AND (e.updated_at > $5 OR e.deleted_at > $5) -- acl: internal (see above)
		UNION ALL
		SELECT 'element', e.id, coalesce(e.titles->>$7, e.titles->>'en', ''), 'added', e.created_at
			FROM elements e WHERE e.category_id IN (SELECT id FROM sub) AND NOT e.id = ANY($2) -- acl: internal (see above)
		UNION ALL
		SELECT 'element', coalesce(d.element_id, 0), d.title, 'draft', d.updated_at
			FROM element_drafts d WHERE (d.category_id IN (SELECT id FROM sub) OR d.element_id = ANY($2))
				AND (NOT d.id = ANY($3) OR d.updated_at > $5)
		UNION ALL
		SELECT 'category', c.id, coalesce(c.titles->>$7, c.titles->>'en', ''),
				CASE WHEN NOT c.id = ANY($1) THEN 'added' WHEN c.deleted_at > $5 THEN 'deleted' ELSE 'settings' END,
				greatest(c.created_at, c.updated_at, c.deleted_at)
			FROM categories c WHERE c.id IN (SELECT id FROM sub) AND (NOT c.id = ANY($1) OR c.updated_at > $5 OR c.deleted_at > $5)
		UNION ALL
		SELECT 'file', m.id, m.name, CASE WHEN NOT m.id = ANY($4) THEN 'added' WHEN m.deleted_at > $5 THEN 'deleted' ELSE 'edited' END,
				greatest(m.created_at, m.updated_at, m.deleted_at, (SELECT max(created_at) FROM media_versions WHERE media_id = m.id))
			FROM media m WHERE (m.category_id IN (SELECT id FROM sub) OR m.id = ANY($4))
				AND (NOT m.id = ANY($4) OR m.updated_at > $5 OR m.deleted_at > $5
					OR EXISTS (SELECT 1 FROM media_versions v WHERE v.media_id = m.id AND v.created_at > $5))
		UNION ALL
		SELECT 'rules', r.category_id, '', 'rules', r.created_at FROM acl_rules r WHERE r.category_id IN (SELECT id FROM sub) AND r.created_at > $5
		UNION ALL
		SELECT 'rules', r.element_id, '', 'rules', r.created_at FROM element_rules r WHERE r.element_id = ANY($2) AND r.created_at > $5
		UNION ALL
		SELECT 'template', t.id, t.name, 'edited', t.updated_at FROM element_templates t WHERE t.id = ANY($6) AND t.updated_at > $5
		UNION ALL
		SELECT 'group', g.id, g.name, CASE WHEN g.description <> $9 THEN 'edited' ELSE 'used' END, NULL::timestamptz
			FROM groups g WHERE g.id = ANY($10) AND (g.description <> $9
				OR EXISTS (SELECT 1 FROM acl_rules r WHERE r.subject_type = 'group' AND r.subject_id = g.id AND r.category_id NOT IN (SELECT id FROM sub))
				OR EXISTS (SELECT 1 FROM element_rules r JOIN elements e ON e.id = r.element_id -- acl: internal (see above)
					WHERE r.subject_type = 'group' AND r.subject_id = g.id AND e.category_id NOT IN (SELECT id FROM sub))
				OR EXISTS (SELECT 1 FROM instance_rules r JOIN elements e ON e.id = r.element_id -- acl: internal (see above)
					WHERE r.subject_type = 'group' AND r.subject_id = g.id AND e.category_id NOT IN (SELECT id FROM sub)))
	) x ORDER BY at DESC NULLS LAST, kind, id LIMIT $11`,
		cats, elems, drafts, files, since, r.refs["template"], lang, r.id, r.groupMarker(), groupIDs, maxUndoChanges)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (content.ImportChange, error) {
		var c content.ImportChange
		err := row.Scan(&c.Kind, &c.ID, &c.Title, &c.What, &c.At)
		return c, err
	})
	if err != nil {
		return nil, err
	}
	if len(out) < maxUndoChanges && len(elems) > 0 {
		more, err := a.Content.ImportPluginChanges(ctx, elems, since, maxUndoChanges-len(out))
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
	}
	return out, nil
}

// UndoImport undoes a written run when nothing it wrote was edited (else
// 409; ImportUndoPreview names the changes). Started again after an
// interruption, it goes on: every step finds what is left.
func (a *App) UndoImport(ctx context.Context, id int64) (*ImportUndoPlan, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	var plan *ImportUndoPlan
	var run *undoRun
	// what changed is named by ImportUndoPreview; here only refused
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		r, err := a.loadUndoRun(ctx, tx, id, true)
		if err != nil {
			return err
		}
		run = r
		if plan, err = a.undoPlan(ctx, r); err != nil {
			return err
		}
		if r.state == "undoing" {
			return nil // interrupted: the trash of the first try counts as no edit
		}
		if plan.Changed, err = a.importChanges(ctx, r); err != nil {
			return err
		}
		if len(plan.Changed) > 0 {
			return nil
		}
		if len(r.refs["redirect"]) > 0 {
			if !a.Content.ImportRedirectsRemovable() {
				return apperr.Conflict("the redirects of this import need the plugin search engines (site.seo); switch it on to undo the import")
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE import_runs SET state = 'undoing', updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "import.undo", "import", id, map[string]any{"state": r.state},
			map[string]any{"state": "undoing", "categories": plan.Categories, "elements": plan.Elements, "templates": plan.Templates,
				"redirects": plan.Redirects, "groups": plan.Groups, "old_ids": plan.OldIDs})
	})
	if err != nil {
		return nil, err
	}
	if len(plan.Changed) > 0 {
		return nil, apperr.Conflict("the import was edited after it was written; it is not undone")
	}
	if err := a.undoSteps(ctx, run); err != nil {
		return nil, err
	}
	err = db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		// the run forgets what it wrote: written again, it writes it anew
		if _, err := tx.Exec(ctx, `DELETE FROM import_refs WHERE run_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE import_runs SET state = 'undone', updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "import.undone", "import", id, map[string]any{"state": "undoing"}, map[string]any{"state": "undone"})
	})
	if err != nil {
		return nil, err
	}
	return plan, nil
}

// undoSteps removes what the run wrote, each step with the rights of the
// caller: old identifiers, redirects, templates, the top categories (to
// the trash), the groups.
func (a *App) undoSteps(ctx context.Context, r *undoRun) error {
	// old identifiers of the run
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM import_old_ids WHERE run_id = $1`, r.id)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return audit.Log(ctx, tx, "import.undo.old_ids", "import", r.id, map[string]any{"old_ids": tag.RowsAffected()}, nil)
	})
	if err != nil {
		return err
	}
	if ids := r.refs["redirect"]; len(ids) > 0 {
		if _, err := a.Content.RemoveImportRedirects(ctx, r.id, ids); err != nil {
			return err
		}
	}
	for _, t := range r.refs["template"] {
		if err := a.undoTemplate(ctx, r.id, t); err != nil {
			return err
		}
	}
	// the pages of the run outside its categories (none in an import file
	// the helper wrote; written one by one if a file had them)
	// acl: internal – DeleteElement checks the rights of the caller
	rows, err := a.DB.Query(ctx, `SELECT e.id FROM elements e WHERE e.id = ANY($1) AND e.deleted_at IS NULL
		AND NOT e.category_id = ANY($2) ORDER BY e.id`, r.refs["element"], r.refs["category"])
	if err != nil {
		return err
	}
	loose, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, e := range loose {
		if err := a.Content.DeleteElement(ctx, e); err != nil {
			return err
		}
	}
	// the top categories, below first is not needed: the trash takes the
	// whole subtree
	// acl: internal – DeleteCategory checks the rights of the caller
	rows, err = a.DB.Query(ctx, `SELECT c.id FROM categories c WHERE c.id = ANY($1) AND c.deleted_at IS NULL
		AND (c.parent_id IS NULL OR NOT c.parent_id = ANY($1)) ORDER BY c.id`, r.refs["category"])
	if err != nil {
		return err
	}
	tops, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, c := range tops {
		if err := a.Content.DeleteCategory(ctx, c); err != nil {
			return err
		}
	}
	groups, err := a.runGroups(ctx, r)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if err := a.undoGroup(ctx, r.id, g.ID); err != nil {
			return err
		}
	}
	return nil
}

// undoTemplate deletes a template of the run (with the rights of the
// caller) and keeps what it was in the audit log.
func (a *App) undoTemplate(ctx context.Context, run, id int64) error {
	var before map[string]any
	// acl: internal – DeleteTemplate below checks the rights of the caller
	err := a.DB.QueryRow(ctx, `SELECT jsonb_build_object('run', $2::bigint, 'name', name, 'description', description, 'kind', kind, 'type', type,
		'lang', lang, 'title', title, 'body', body, 'tags', tags, 'space_id', space_id, 'variables', variables)
		FROM element_templates WHERE id = $1`, id, run).Scan(&before)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // removed by an earlier try
	}
	if err != nil {
		return err
	}
	if err := audit.Log(ctx, a.DB, "import.undo.template", "template", id, before, nil); err != nil {
		return err
	}
	return a.Content.DeleteTemplate(ctx, id)
}

// undoGroup deletes a group the run created (with the rights of the
// caller); its members and rules are kept in the audit log first.
func (a *App) undoGroup(ctx context.Context, run, id int64) error {
	var name string
	var category *int64
	// acl: internal – deleting below checks the rights of the caller
	err := a.DB.QueryRow(ctx, `SELECT name, category_id FROM groups WHERE id = $1`, id).Scan(&name, &category)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, err := a.DB.Query(ctx, `SELECT user_id FROM user_groups WHERE group_id = $1 ORDER BY user_id`, id)
	if err != nil {
		return err
	}
	members, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	var elementRules []map[string]any
	rows, err = a.DB.Query(ctx, `SELECT jsonb_build_object('element', element_id, 'permissions', permissions, 'actions', actions)
		FROM element_rules WHERE subject_type = 'group' AND subject_id = $1 ORDER BY element_id`, id)
	if err != nil {
		return err
	}
	if elementRules, err = pgx.CollectRows(rows, pgx.RowTo[map[string]any]); err != nil {
		return err
	}
	var catRules []map[string]any
	rows, err = a.DB.Query(ctx, `SELECT jsonb_build_object('category', category_id, 'permissions', permissions, 'actions', actions)
		FROM acl_rules WHERE subject_type = 'group' AND subject_id = $1 ORDER BY category_id`, id)
	if err != nil {
		return err
	}
	if catRules, err = pgx.CollectRows(rows, pgx.RowTo[map[string]any]); err != nil {
		return err
	}
	before := map[string]any{"run": run, "name": name, "category": category, "members": members, "category_rules": catRules, "element_rules": elementRules}
	if err := audit.Log(ctx, a.DB, "import.undo.group", "group", id, before, nil); err != nil {
		return err
	}
	if category != nil {
		return a.Content.DeleteCategoryGroup(ctx, id)
	}
	return a.Auth.DeleteGroup(ctx, id)
}
