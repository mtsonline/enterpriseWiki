package app

// Names of the source without an account (decision of the project owner
// of 29.12.2026, proposal A5). The full import keeps the name of an author
// who matched no account: on versions (element_revisions.imported_author;
// the version stands with the person who owned the category above) and,
// through the plugin of comments, on comments. An administrator who may
// import assigns such a name to an account later:
//
//   - The versions get the account as author and lose the name; a page
//     whose newest version is one of them shows the account as "changed
//     by". Plugins do the same with their entries (content.ImportNameKeeper).
//   - Everything happens in one transaction, with an entry in the audit
//     log (import.author_assign). Nobody is notified.
//   - The wiki never assigns on its own, not even for the same name or
//     e-mail address. Accounts of the same name are only suggested.
//   - The assignment keeps which entries it changed, so that it can be
//     taken back (import.author_unassign) while they exist.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

const (
	// importNamesPage is the number of names or assignments on a page.
	importNamesPage = 50
	// importNameSuggestions bounds the accounts suggested for a name.
	importNameSuggestions = 5
	// importNameSearchMax is the longest search for names.
	importNameSearchMax = 1000
)

// ImportName is a name of the source without an account, with how many
// entries carry it.
type ImportName struct {
	Name string `json:"name"`
	// Counts: "revisions" and the kinds of the plugins (e.g. "comments")
	Counts map[string]int `json:"counts"`
	// Runs: the imports its versions came from (still kept)
	Runs []ImportNameRun `json:"runs"`
	// Suggestions: active accounts with the same name; never assigned on
	// their own
	Suggestions []ImportNameAccount `json:"suggestions"`
}

// ImportNameRun names an import a name came from.
type ImportNameRun struct {
	ID       int64  `json:"id"`
	FileName string `json:"file_name"`
}

// ImportNameAccount is an account in the lists of names.
type ImportNameAccount struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Handle string `json:"handle"`
}

// ImportNameAssignment is a name assigned to an account.
type ImportNameAssignment struct {
	ID   int64             `json:"id"`
	Name string            `json:"name"`
	User ImportNameAccount `json:"user"`
	// Counts: what got the account when it was assigned ("revisions" and
	// the kinds of the plugins)
	Counts        map[string]int `json:"counts"`
	CreatedByName string         `json:"created_by_name"`
	CreatedAt     time.Time      `json:"created_at"`
}

// ImportNames lists the names without an account in the order of their
// indexes (content.CompareImportNames), after the name after, containing
// q (any case); more says whether further names follow.
func (a *App) ImportNames(ctx context.Context, q, after string) (list []ImportName, more bool, err error) {
	if err := requireImport(ctx); err != nil {
		return nil, false, err
	}
	q = strings.TrimSpace(q)
	if len(q) > importNameSearchMax {
		return nil, false, apperr.BadRequest("the search is too long")
	}
	keepers := a.Content.ImportNameKeepers()
	// each source in byte order; merged, the first page+1 names
	names, err := a.revisionNames(ctx, q, after, importNamesPage+1)
	if err != nil {
		return nil, false, err
	}
	for _, id := range slices.Sorted(maps.Keys(keepers)) {
		got, err := keepers[id].Names(ctx, q, after, importNamesPage+1)
		if err != nil {
			return nil, false, err
		}
		names = append(names, got...)
	}
	slices.SortFunc(names, content.CompareImportNames)
	names = slices.Compact(names)
	if len(names) > importNamesPage {
		names, more = names[:importNamesPage], true
	}
	list = make([]ImportName, len(names))
	index := make(map[string]int, len(names))
	for i, n := range names {
		list[i] = ImportName{Name: n, Counts: map[string]int{"revisions": 0}, Runs: []ImportNameRun{}, Suggestions: []ImportNameAccount{}}
		index[n] = i
	}
	if len(names) == 0 {
		return list, more, nil
	}
	if err := a.countRevisionNames(ctx, names, list, index); err != nil {
		return nil, false, err
	}
	for _, k := range keepers {
		counts, err := k.Count(ctx, names)
		if err != nil {
			return nil, false, err
		}
		for n, c := range counts {
			if i, ok := index[n]; ok {
				list[i].Counts[k.Kind] = c
			}
		}
	}
	if err := a.suggestAccounts(ctx, names, list, index); err != nil {
		return nil, false, err
	}
	return list, more, nil
}

// revisionNames lists the distinct names of versions after after that
// contain q, at most limit (content.ImportNamesSQL).
func (a *App) revisionNames(ctx context.Context, q, after string, limit int) ([]string, error) {
	// acl: internal – names of the source only, for who may import
	rows, err := a.DB.Query(ctx, content.ImportNamesSQL("element_revisions"), after, q, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// countRevisionNames fills the number of versions and the imports of the
// names.
func (a *App) countRevisionNames(ctx context.Context, names []string, list []ImportName, index map[string]int) error {
	// acl: internal – counts and the imports of names, for who may import
	rows, err := a.DB.Query(ctx, `SELECT s.name, count(*),
			coalesce(array_agg(DISTINCT r.import_run) FILTER (WHERE r.import_run IS NOT NULL), '{}')
		FROM unnest($1::text[]) AS s(name)
		JOIN element_revisions r ON `+content.ImportNameEqualSQL("r.imported_author", "s.name")+`
		GROUP BY s.name`, names)
	if err != nil {
		return err
	}
	runs := map[int64]bool{}
	byName := map[string][]int64{}
	for rows.Next() {
		var n string
		var c int
		var ids []int64
		if err := rows.Scan(&n, &c, &ids); err != nil {
			rows.Close()
			return err
		}
		if i, ok := index[n]; ok {
			list[i].Counts["revisions"] = c
			byName[n] = ids
			for _, id := range ids {
				runs[id] = true
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(runs) == 0 {
		return nil
	}
	rows, err = a.DB.Query(ctx, `SELECT id, file_name FROM import_runs WHERE id = ANY($1)`, slices.Collect(maps.Keys(runs)))
	if err != nil {
		return err
	}
	files, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ImportNameRun])
	if err != nil {
		return err
	}
	file := make(map[int64]string, len(files))
	for _, f := range files {
		file[f.ID] = f.FileName
	}
	for n, ids := range byName {
		slices.Sort(ids)
		for _, id := range ids {
			if name, ok := file[id]; ok {
				list[index[n]].Runs = append(list[index[n]].Runs, ImportNameRun{ID: id, FileName: name})
			}
		}
	}
	return nil
}

// suggestAccounts names active accounts whose display name is the name
// (any case), at most importNameSuggestions each.
func (a *App) suggestAccounts(ctx context.Context, names []string, list []ImportName, index map[string]int) error {
	// acl: internal – who may import assigns names to any account and
	// sees them in the choice of accounts as well
	rows, err := a.DB.Query(ctx, `SELECT s.name, u.id, u.display_name, u.username || '@' || u.provider
		FROM unnest($1::text[]) AS s(name)
		CROSS JOIN LATERAL (SELECT id, display_name, username, provider FROM users
			WHERE NOT disabled AND lower(display_name) = lower(s.name) ORDER BY id LIMIT $2) u`, names, importNameSuggestions)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		var u ImportNameAccount
		if err := rows.Scan(&n, &u.ID, &u.Name, &u.Handle); err != nil {
			return err
		}
		if i, ok := index[n]; ok {
			list[i].Suggestions = append(list[i].Suggestions, u)
		}
	}
	return rows.Err()
}

// AssignImportName gives the entries of a name without an account the
// account user: the versions, the "changed by" of pages whose newest
// version is one of them, and what plugins keep.
func (a *App) AssignImportName(ctx context.Context, name string, user int64) (*ImportNameAssignment, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	if name == "" {
		return nil, apperr.BadRequest("name the name of the source")
	}
	if user <= 0 {
		return nil, apperr.BadRequest("choose an account")
	}
	keepers := a.Content.ImportNameKeepers()
	var out *ImportNameAssignment
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		var acc ImportNameAccount
		err := tx.QueryRow(ctx, `SELECT id, display_name, username || '@' || provider FROM users WHERE id = $1 AND NOT disabled`, user).
			Scan(&acc.ID, &acc.Name, &acc.Handle)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.BadRequest("the account does not exist or is disabled")
		}
		if err != nil {
			return err
		}
		// two assignments of the same name at once: one after the other,
		// the second finds nothing left
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('import-name:' || $1, 0))`, name); err != nil {
			return err
		}
		var by *int64
		if uid := identity.From(ctx).ID(); uid > 0 {
			by = &uid
		}
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO import_name_assignments(name, user_id, revisions, created_by) VALUES ($1, $2, 0, $3) RETURNING id`,
			name, user, by).Scan(&id); err != nil {
			return err
		}
		// the versions, with who they stood with before
		tag, err := tx.Exec(ctx, `INSERT INTO import_name_assigned_revisions(assignment_id, revision_id, created_by_before)
			SELECT $1, id, created_by FROM element_revisions WHERE `+content.ImportNameEqualSQL("imported_author", "$2")+` FOR UPDATE`, id, name)
		if err != nil {
			return err
		}
		revisions := int(tag.RowsAffected())
		if _, err := tx.Exec(ctx, `UPDATE element_revisions r SET created_by = $2, imported_author = NULL
			FROM import_name_assigned_revisions x WHERE x.assignment_id = $1 AND r.id = x.revision_id`, id, user); err != nil {
			return err
		}
		// pages whose newest version (as "changed by" shows it) is one of
		// them; acl: internal – who may import assigns names on all pages
		if _, err := tx.Exec(ctx, `INSERT INTO import_name_assigned_elements(assignment_id, element_id, updated_by_before)
			SELECT $1, e.id, e.updated_by FROM elements e
			WHERE e.id IN (SELECT r.element_id FROM element_revisions r JOIN import_name_assigned_revisions x ON x.revision_id = r.id WHERE x.assignment_id = $1)
			AND EXISTS (SELECT 1 FROM import_name_assigned_revisions x WHERE x.assignment_id = $1 AND x.revision_id =
				(SELECT r2.id FROM element_revisions r2 WHERE r2.element_id = e.id ORDER BY r2.created_at DESC, r2.id DESC LIMIT 1))`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE elements e SET updated_by = $2
			FROM import_name_assigned_elements x WHERE x.assignment_id = $1 AND e.id = x.element_id`, id, user); err != nil {
			return err
		}
		counts := map[string]int{"revisions": revisions}
		parts := map[string]int{}
		total := revisions
		for _, plugin := range slices.Sorted(maps.Keys(keepers)) {
			k := keepers[plugin]
			n, err := k.Assign(ctx, tx, id, name, user, acc.Name)
			if err != nil {
				return err
			}
			if n > 0 {
				parts[plugin] = n
				counts[k.Kind] += n
				total += n
			}
		}
		if total == 0 {
			return apperr.NotFound("imported name")
		}
		partsJSON, err := json.Marshal(parts)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE import_name_assignments SET revisions = $2, parts = $3 WHERE id = $1`, id, revisions, partsJSON); err != nil {
			return err
		}
		out = &ImportNameAssignment{ID: id, Name: name, User: acc, Counts: counts, CreatedByName: identity.From(ctx).DisplayName, CreatedAt: time.Now()}
		return audit.Log(ctx, tx, "import.author_assign", "import_name", id, nil, map[string]any{"name": name, "user_id": user, "counts": counts})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ImportNameAssignments lists the assignments, the newest first, before
// the assignment before (0: from the newest), whose name contains q.
func (a *App) ImportNameAssignments(ctx context.Context, q string, before int64) (list []ImportNameAssignment, more bool, err error) {
	if err := requireImport(ctx); err != nil {
		return nil, false, err
	}
	q = strings.TrimSpace(q)
	if len(q) > importNameSearchMax {
		return nil, false, apperr.BadRequest("the search is too long")
	}
	kinds := map[string]string{}
	for plugin, k := range a.Content.ImportNameKeepers() {
		kinds[plugin] = k.Kind
	}
	rows, err := a.DB.Query(ctx, `SELECT s.id, s.name, s.user_id, u.display_name, u.username || '@' || u.provider, s.revisions, s.parts,
			coalesce(c.display_name, ''), s.created_at
		FROM import_name_assignments s JOIN users u ON u.id = s.user_id LEFT JOIN users c ON c.id = s.created_by
		WHERE ($1 = 0 OR s.id < $1) AND ($2 = '' OR strpos(lower(s.name), lower($2)) > 0)
		ORDER BY s.id DESC LIMIT $3`, before, q, importNamesPage+1)
	if err != nil {
		return nil, false, err
	}
	list, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ImportNameAssignment, error) {
		var s ImportNameAssignment
		var revisions int
		var parts map[string]int
		err := r.Scan(&s.ID, &s.Name, &s.User.ID, &s.User.Name, &s.User.Handle, &revisions, &parts, &s.CreatedByName, &s.CreatedAt)
		s.Counts = map[string]int{"revisions": revisions}
		for plugin, n := range parts {
			kind := kinds[plugin]
			if kind == "" {
				kind = plugin // the plugin is off: named by its id
			}
			s.Counts[kind] += n
		}
		return s, err
	})
	if err != nil {
		return nil, false, err
	}
	if len(list) > importNamesPage {
		list, more = list[:importNamesPage], true
	}
	return list, more, nil
}

// UnassignImportName takes an assignment back: the entries it changed
// that still exist show the name again and stand with whom they stood
// with before. Every plugin that took part must be on.
func (a *App) UnassignImportName(ctx context.Context, id int64) (map[string]int, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	keepers := a.Content.ImportNameKeepers()
	var counts map[string]int
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		var name string
		var user int64
		var parts map[string]int
		err := tx.QueryRow(ctx, `SELECT name, user_id, parts FROM import_name_assignments WHERE id = $1 FOR UPDATE`, id).Scan(&name, &user, &parts)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("assignment")
		}
		if err != nil {
			return err
		}
		for _, plugin := range slices.Sorted(maps.Keys(parts)) {
			if _, on := keepers[plugin]; !on {
				return apperr.Conflict("switch the plugin %s on to take this assignment back (it changed entries of that plugin)", plugin)
			}
		}
		// the same lock as assigning: a name is never assigned and given
		// back at once
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('import-name:' || $1, 0))`, name); err != nil {
			return err
		}
		// "changed by" first, while the versions still have the account:
		// only where the newest version is still one of the assignment
		if _, err := tx.Exec(ctx, `UPDATE elements e SET updated_by = x.updated_by_before
			FROM import_name_assigned_elements x
			WHERE x.assignment_id = $1 AND e.id = x.element_id AND e.updated_by = $2
			AND EXISTS (SELECT 1 FROM import_name_assigned_revisions y WHERE y.assignment_id = $1 AND y.revision_id =
				(SELECT r2.id FROM element_revisions r2 WHERE r2.element_id = e.id ORDER BY r2.created_at DESC, r2.id DESC LIMIT 1))`, id, user); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE element_revisions r SET created_by = x.created_by_before, imported_author = $2
			FROM import_name_assigned_revisions x WHERE x.assignment_id = $1 AND r.id = x.revision_id AND r.created_by = $3`, id, name, user)
		if err != nil {
			return err
		}
		counts = map[string]int{"revisions": int(tag.RowsAffected())}
		for _, plugin := range slices.Sorted(maps.Keys(parts)) {
			k := keepers[plugin]
			n, err := k.Unassign(ctx, tx, id, name, user)
			if err != nil {
				return err
			}
			counts[k.Kind] += n
		}
		if _, err := tx.Exec(ctx, `DELETE FROM import_name_assignments WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "import.author_unassign", "import_name", id, map[string]any{"name": name, "user_id": user}, map[string]any{"counts": counts})
	})
	if err != nil {
		return nil, err
	}
	return counts, nil
}
