package app

// Old identifiers of an import (decision of 22.12.2026): a redirect line
// without a path names a page or space of the source by its number, space
// key and title. The import keeps them in import_old_ids, the forms of the
// old addresses from the manifest in import_old_addresses; an address of
// such a form that is no page of the wiki leads to what the line became
// (OldAddress). An administrator deletes them by source system when the
// old addresses are no longer needed (DeleteOldIDs).

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// maxOldAddressForms bounds the forms read for one address that is no
// page (each manifest names at most importfile.MaxAddresses).
const maxOldAddressForms = 200

// sourceSystem is the source system the manifest names ("" if none).
func (w *importWriter) sourceSystem() string {
	if w.pkg == nil || w.pkg.Manifest == nil {
		return ""
	}
	return strings.TrimSpace(w.pkg.Manifest.Source["system"])
}

// oldID keeps the old identifier, space key and title of a redirect line
// without a path for the element or category it names.
func (w *importWriter) oldID(n int, l *importfile.Line) error {
	src := l.Source
	system := w.sourceSystem()
	if system == "" || len(system) > 100 || src.Kind == "" || len(src.Kind) > 100 ||
		(src.ID == "" && src.Title == "") || len(src.ID) > 200 || len(src.Space) > 200 || len(src.Title) > 1000 {
		w.res.Later["redirect"]++
		return nil
	}
	key := fmt.Sprintf("old_id:%d", n)
	label := src.ID
	if label == "" {
		label = src.Title
	}
	if _, done := w.written[key]; done {
		w.res.Counts["old_id"]++
		return nil
	}
	target, ok := w.written[l.To]
	kind := w.kinds[l.To]
	if w.test && kind == "element" {
		ok = true // the test run writes no element
	}
	if !ok || (kind != "" && kind != "element") {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: key, Kind: l.Kind, Title: label, Code: "no_target"})
		return nil
	}
	if w.test {
		w.res.Counts["old_id"]++
		return nil
	}
	var el, cat *int64
	if kind == "element" {
		el = &target
	} else {
		cat = &target
	}
	err := db.Tx(w.ctx, w.a.DB, func(tx pgx.Tx) error {
		var id int64
		if err := tx.QueryRow(w.ctx, `INSERT INTO import_old_ids (system, kind, old_id, space, title, element_id, category_id, run_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`, system, src.Kind, src.ID, src.Space, src.Title, el, cat, w.run).Scan(&id); err != nil {
			return err
		}
		return w.keepRef(key, "old_id")(w.ctx, tx, id)
	})
	if err != nil {
		return err
	}
	w.written[key] = 0
	w.res.Counts["old_id"]++
	return nil
}

// keepAddresses keeps the forms of old addresses of the manifest for its
// source system (again in a later writing of the run: nothing twice).
func (w *importWriter) keepAddresses() error {
	system := w.sourceSystem()
	if w.test || system == "" || len(system) > 100 || w.pkg == nil {
		return nil
	}
	for _, a := range w.pkg.Manifest.Addresses {
		if importfile.CheckAddress(a) != nil {
			continue // importfile.Verify refused the file already
		}
		if _, err := w.a.DB.Exec(w.ctx, `INSERT INTO import_old_addresses (system, pattern, kind) VALUES ($1, $2, $3)
			ON CONFLICT (system, pattern) DO NOTHING`, system, a.Pattern, a.Kind); err != nil {
			return err
		}
	}
	return nil
}

// OldAddress answers an address that is no page of the wiki when it has
// one of the forms of old addresses of an import and names a kept old
// identifier (or space and title) unambiguously. The target is the
// readable path of the page if the caller may view it, else its lasting
// link (/e/12): the redirect never tells the title of a page the caller
// may not see.
func (a *App) OldAddress(ctx context.Context, p string, query url.Values) (string, bool) {
	// acl: internal – the forms are no secret; the target is checked below
	rows, err := a.DB.Query(ctx, `SELECT system, pattern, kind FROM import_old_addresses ORDER BY system, pattern LIMIT $1`, maxOldAddressForms)
	if err != nil {
		a.Log.Warn("import: reading the forms of old addresses failed", "err", err)
		return "", false
	}
	type form struct{ system, pattern, kind string }
	var forms []form
	for rows.Next() {
		var f form
		if err := rows.Scan(&f.system, &f.pattern, &f.kind); err != nil {
			rows.Close()
			a.Log.Warn("import: reading the forms of old addresses failed", "err", err)
			return "", false
		}
		forms = append(forms, f)
	}
	rows.Close()
	if rows.Err() != nil {
		a.Log.Warn("import: reading the forms of old addresses failed", "err", rows.Err())
		return "", false
	}
	for _, f := range forms {
		vars, ok := MatchOldAddress(f.pattern, p, query)
		if !ok {
			continue
		}
		id, ok := a.oldTarget(ctx, f.system, f.kind, vars)
		if !ok {
			continue
		}
		return a.oldTargetPath(ctx, f.kind, id), true
	}
	return "", false
}

// MatchOldAddress matches a path and query against a form of old
// addresses (importfile.Address) and returns the values of its
// placeholders. Literal segments and parameters must be equal; further
// parameters of the request do not matter.
func MatchOldAddress(pattern, p string, query url.Values) (map[string]string, bool) {
	pp, pq, _ := strings.Cut(pattern, "?")
	want := strings.Split(strings.TrimPrefix(pp, "/"), "/")
	got := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(want) != len(got) {
		return nil, false
	}
	vars := map[string]string{}
	take := func(w, g string) bool {
		if strings.HasPrefix(w, "{") {
			if g == "" {
				return false
			}
			vars[strings.Trim(w, "{}")] = g
			return true
		}
		return w == g
	}
	for i := range want {
		if !take(want[i], got[i]) {
			return nil, false
		}
	}
	if pq != "" {
		for _, kv := range strings.Split(pq, "&") {
			k, v, _ := strings.Cut(kv, "=")
			vals := query[k]
			if len(vals) != 1 || !take(v, vals[0]) {
				return nil, false // a parameter given twice names nothing unambiguously
			}
		}
	}
	return vars, true
}

// oldTarget finds the one element or category an old identifier (or space
// and title) of the source system names.
func (a *App) oldTarget(ctx context.Context, system, kind string, vars map[string]string) (int64, bool) {
	col := "element_id"
	if kind == "category" {
		col = "category_id"
	}
	type ask struct {
		q    string
		args []any
	}
	var asks []ask
	if id, ok := vars["id"]; ok {
		asks = append(asks, ask{`SELECT ` + col + ` FROM import_old_ids WHERE system = $1 AND old_id = $2 AND ` + col + ` IS NOT NULL LIMIT 2`, []any{system, id}})
	} else {
		// the old wiki wrote a space of a title as +; a + of the title
		// itself stood there encoded and cannot be told apart: both are tried
		t := vars["title"]
		titles := []string{strings.ReplaceAll(t, "+", " ")}
		if strings.Contains(t, "+") {
			titles = append(titles, t)
		}
		for _, title := range titles {
			q := `SELECT ` + col + ` FROM import_old_ids WHERE system = $1 AND title <> '' AND lower(title) = lower($2) AND ` + col + ` IS NOT NULL`
			args := []any{system, title}
			if sp, ok := vars["space"]; ok {
				q += ` AND space = $3`
				args = append(args, sp)
			}
			asks = append(asks, ask{q + ` LIMIT 2`, args})
		}
	}
	for _, k := range asks {
		// acl: internal – the target is named only as oldTargetPath allows
		rows, err := a.DB.Query(ctx, k.q, k.args...)
		if err != nil {
			a.Log.Warn("import: reading old identifiers failed", "err", err)
			return 0, false
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			a.Log.Warn("import: reading old identifiers failed", "err", err)
			return 0, false
		}
		switch len(ids) {
		case 1:
			return ids[0], true
		case 2:
			return 0, false // two pages had this title: no guess
		}
	}
	return 0, false
}

// oldTargetPath is the readable path of the element or category if the
// caller may view it, else its lasting link.
func (a *App) oldTargetPath(ctx context.Context, kind string, id int64) string {
	lasting := "/" + kind[:1] + "/" + strconv.FormatInt(id, 10)
	visible := false
	if kind == "element" {
		_, err := a.Content.ElementAccess(ctx, id, acl.View)
		visible = err == nil
	} else {
		visible = a.ACL.Can(ctx, identity.From(ctx), id, acl.View)
	}
	if !visible {
		return lasting
	}
	if p := a.Content.Path(ctx, kind, id, a.Content.DefaultLanguage()); p != "" {
		return p
	}
	return lasting
}

// OldIDSystem is what the wiki keeps of the old identifiers of one source
// system.
type OldIDSystem struct {
	System     string               `json:"system"`
	Elements   int64                `json:"elements"`
	Categories int64                `json:"categories"`
	Addresses  []importfile.Address `json:"addresses"`
	First      *time.Time           `json:"first,omitempty"`
	Last       *time.Time           `json:"last,omitempty"`
}

// OldIDs lists the kept old identifiers by source system.
func (a *App) OldIDs(ctx context.Context) ([]OldIDSystem, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	rows, err := a.DB.Query(ctx, `SELECT s.system,
			(SELECT count(*) FROM import_old_ids i WHERE i.system = s.system AND i.element_id IS NOT NULL),
			(SELECT count(*) FROM import_old_ids i WHERE i.system = s.system AND i.category_id IS NOT NULL),
			(SELECT min(created_at) FROM import_old_ids i WHERE i.system = s.system),
			(SELECT max(created_at) FROM import_old_ids i WHERE i.system = s.system)
		FROM (SELECT system FROM import_old_ids UNION SELECT system FROM import_old_addresses) s
		ORDER BY s.system LIMIT 100`)
	if err != nil {
		return nil, err
	}
	out := []OldIDSystem{}
	index := map[string]int{}
	for rows.Next() {
		var s OldIDSystem
		if err := rows.Scan(&s.System, &s.Elements, &s.Categories, &s.First, &s.Last); err != nil {
			rows.Close()
			return nil, err
		}
		s.Addresses = []importfile.Address{}
		index[s.System] = len(out)
		out = append(out, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = a.DB.Query(ctx, `SELECT system, pattern, kind FROM import_old_addresses ORDER BY system, pattern LIMIT $1`, maxOldAddressForms)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var system string
		var ad importfile.Address
		if err := rows.Scan(&system, &ad.Pattern, &ad.Kind); err != nil {
			return nil, err
		}
		if i, ok := index[system]; ok {
			out[i].Addresses = append(out[i].Addresses, ad)
		}
	}
	return out, rows.Err()
}

// DeleteOldIDs deletes the old identifiers and the forms of old addresses
// of a source system: its old addresses then lead nowhere. It reports how
// many identifiers it deleted.
func (a *App) DeleteOldIDs(ctx context.Context, system string) (int64, error) {
	if err := requireImport(ctx); err != nil {
		return 0, err
	}
	if system == "" || len(system) > 100 {
		return 0, apperr.BadRequest("name the source system")
	}
	var n, forms int64
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM import_old_ids WHERE system = $1 RETURNING id`, system)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		n = int64(len(ids))
		tag, err := tx.Exec(ctx, `DELETE FROM import_old_addresses WHERE system = $1`, system)
		if err != nil {
			return err
		}
		forms = tag.RowsAffected()
		if n == 0 && forms == 0 {
			return apperr.NotFound("old identifiers of this source system")
		}
		// the run forgets them too: a later writing of the run keeps them again
		if _, err := tx.Exec(ctx, `DELETE FROM import_refs WHERE kind = 'old_id' AND target_id = ANY($1)`, ids); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "import.old_ids.delete", "import", 0, nil, map[string]any{"system": system, "identifiers": n, "forms": forms})
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}
