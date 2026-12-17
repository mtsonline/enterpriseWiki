package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/notify"
	"github.com/mtsonline/enterprisewiki/internal/privacy"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// A copy of one's own data (Art. 15/20 GDPR; plan "Datenschutz-Übersicht",
// step 2, approved on 13.12.2026). A person asks for it; a background job
// builds a ZIP with one JSON file per kind of personal data and a page to
// read (index.html): for every column of the register that holds the
// person, the rows of its table that name them. Secrets (hashes of
// passwords and keys, tokens, factors) never go into it. The file is kept
// in the file store for PrivacyExportDays and only the person may fetch
// it; then it is removed. The person is told when it is ready.

const (
	// PrivacyExportDays is how long a copy can be fetched (decision of
	// the project owner of 13.12.2026).
	PrivacyExportDays = 7
	// privacyExportKind is the kind of the notification that a copy is ready.
	privacyExportKind = "privacy_export"
)

func init() { notify.RegisterKind(privacyExportKind, "") }

// PrivacyExport is a copy of one's data as the person sees it.
type PrivacyExport struct {
	ID          int64      `json:"id"`
	Status      string     `json:"status"`
	RequestedAt time.Time  `json:"requested_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Size        *int64     `json:"size,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// RequestPrivacyExport records that the person uid asks for a copy of
// their data; one is built at a time. The job is woken at once.
func (a *App) RequestPrivacyExport(ctx context.Context, uid int64) (PrivacyExport, error) {
	var e PrivacyExport
	perDay := limits.Value(a.Config.Get(), limits.PrivacyExportsDay)
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var n int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM privacy_exports WHERE user_id = $1 AND requested_at > now() - interval '1 day'`, uid).Scan(&n); err != nil {
			return err
		}
		if n >= perDay {
			return apperr.TooMany("at most %d copies of your data a day (expert setting %s)", perDay, limits.PrivacyExportsDay)
		}
		err := tx.QueryRow(ctx, `INSERT INTO privacy_exports (user_id) VALUES ($1) ON CONFLICT DO NOTHING
			RETURNING id, status, requested_at`, uid).Scan(&e.ID, &e.Status, &e.RequestedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Conflict("a copy of your data is being built already")
		}
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, "privacy.export.request", "privacy_export", e.ID, nil, nil)
	})
	if err == nil {
		a.Workers.Trigger("privacy.export")
	}
	return e, err
}

// PrivacyExports lists the copies of the person uid that can still be
// fetched or are being built, newest first.
func (a *App) PrivacyExports(ctx context.Context, uid int64) ([]PrivacyExport, error) {
	rows, err := a.DB.Query(ctx, `SELECT id, status, requested_at, finished_at, expires_at, size, error FROM privacy_exports
		WHERE user_id = $1 AND (expires_at IS NULL OR expires_at > now()) ORDER BY requested_at DESC, id DESC LIMIT 20`, uid)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (PrivacyExport, error) {
		var e PrivacyExport
		err := r.Scan(&e.ID, &e.Status, &e.RequestedAt, &e.FinishedAt, &e.ExpiresAt, &e.Size, &e.Error)
		return e, err
	})
}

// PrivacyExportFile returns the file of a finished copy of the person uid
// that has not expired; NotFound for anything else (also for the copies of
// others).
func (a *App) PrivacyExportFile(ctx context.Context, uid, id int64) (string, error) {
	var hash *string
	err := a.DB.QueryRow(ctx, `SELECT file FROM privacy_exports WHERE id = $1 AND user_id = $2 AND status = 'done' AND expires_at > now()`, id, uid).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && hash == nil) {
		return "", apperr.NotFound("copy of your data")
	}
	return *hash, err
}

// RunPrivacyExports is the job (the tests run it directly): it builds the
// copies asked for (one at a time, claimed with SKIP LOCKED so two nodes
// never build the same) and removes expired ones.
func (a *App) RunPrivacyExports(ctx context.Context) error {
	if _, err := a.DB.Exec(ctx, `DELETE FROM privacy_exports WHERE expires_at <= now() OR (status = 'failed' AND requested_at < now() - interval '7 days')`); err != nil {
		return err
	}
	// a build that never ended (a node stopped) is tried again
	if _, err := a.DB.Exec(ctx, `UPDATE privacy_exports SET status = 'pending' WHERE status = 'running' AND started_at < now() - interval '1 hour'`); err != nil {
		return err
	}
	for range 10 {
		var id, uid int64
		err := a.DB.QueryRow(ctx, `UPDATE privacy_exports SET status = 'running', started_at = now() WHERE id = (
				SELECT id FROM privacy_exports WHERE status = 'pending' ORDER BY requested_at LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING id, user_id`).Scan(&id, &uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := a.buildPrivacyExport(ctx, id, uid); err != nil {
			a.Log.Warn("privacy: a copy of personal data failed", "export", id, "err", err)
			msg := err.Error()
			if len(msg) > 2000 {
				msg = msg[:2000]
			}
			if _, err := a.DB.Exec(ctx, `UPDATE privacy_exports SET status = 'failed', finished_at = now(), error = $2 WHERE id = $1`, id, msg); err != nil {
				return err
			}
		}
	}
	return nil
}

// buildPrivacyExport writes the ZIP of the person uid, stores it and tells
// the person, the end recorded with the notification in one transaction.
func (a *App) buildPrivacyExport(ctx context.Context, id, uid int64) error {
	var lang, handle string
	if err := a.DB.QueryRow(ctx, `SELECT language, username || '@' || provider FROM users WHERE id = $1`, uid).Scan(&lang, &handle); err != nil {
		return err
	}
	if lang == "" {
		lang = "en"
	}
	maxRows := int(limits.Value(a.Config.Get(), limits.PrivacyExportRows))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	var emails []string
	if err := a.DB.QueryRow(ctx, `SELECT array_agg(DISTINCT lower(e)) FROM (SELECT email AS e FROM users WHERE id = $1 UNION SELECT email FROM user_emails WHERE user_id = $1) x`, uid).Scan(&emails); err != nil {
		return err
	}
	// every site the person acts on: this one (its files at the top, the
	// account's data with them), then the others with the same accounts,
	// each in a folder of its own and without the shared tables
	// (disabled ones too, read without opening them)
	sites, closeSites, err := a.privacySiteList(ctx)
	defer closeSites()
	if err != nil {
		return err
	}
	var index []privacyIndexEntry
	for _, ps := range sites {
		s, dir := ps.app, ""
		if s != a {
			dir = "sites/" + s.Site + "/"
		}
		files, entries, err := s.privacyFiles(ctx, uid, handle, emails, lang, maxRows, ps.skip)
		if err != nil && a.siteGone(ctx, s) {
			continue // deleted meanwhile: its data went with it
		}
		if err != nil {
			return fmt.Errorf("site %s: %w", s.Site, err)
		}
		for _, f := range files {
			b, err := json.MarshalIndent(f.data, "", "  ")
			if err != nil {
				return err
			}
			w, err := zw.Create(dir + f.key + ".json")
			if err != nil {
				return err
			}
			if _, err := w.Write(b); err != nil {
				return err
			}
		}
		for _, e := range entries {
			e.Site, e.File = s.Site, dir+e.File
			index = append(index, e)
		}
	}
	// the parts SDK plugins keep in their own databases
	plugins := a.exportPluginData(ctx, zw, uid, handle, emails, fmt.Sprintf("privacy-export-%d", id))
	// the overview for programs and a page to read, in the language of the person
	ib, err := json.MarshalIndent(map[string]any{"user": handle, "created": time.Now().UTC(), "kinds": index, "plugins": plugins}, "", "  ")
	if err != nil {
		return err
	}
	if w, err := zw.Create("index.json"); err != nil {
		return err
	} else if _, err := w.Write(ib); err != nil {
		return err
	}
	var page strings.Builder
	esc := html.EscapeString
	tr := func(key string) string { return esc(a.I18n.T(ctx, lang, key, nil)) }
	page.WriteString(`<!DOCTYPE html><html lang="` + esc(lang) + `"><meta charset="utf-8"><title>` + tr("privacy.export_title") + `</title>` +
		`<h1>` + tr("privacy.export_title") + `</h1><p>` + tr("privacy.export_readme") + `</p><ul>`)
	for _, e := range index {
		site := "" // another site with the same accounts: named
		if e.Site != a.Site {
			site = " – " + esc(a.I18n.T(ctx, lang, "sites.site", nil)) + " " + esc(e.Site)
		}
		page.WriteString(fmt.Sprintf(`<li><a href="%s">%s</a>%s (%s)</li>`, esc(e.File), esc(e.Name), site,
			esc(a.I18n.T(ctx, lang, "privacy.entries_n", map[string]string{"n": fmt.Sprint(e.Rows)}))))
	}
	page.WriteString(`</ul>`)
	if len(plugins) > 0 {
		page.WriteString(`<h2>` + tr("privacy.export_plugins") + `</h2><ul>`)
		for _, pp := range plugins {
			page.WriteString(`<li>` + esc(pp.Plugin) + `: `)
			if pp.Error != "" {
				page.WriteString(esc(a.I18n.T(ctx, lang, "privacy.export_plugin_failed", map[string]string{"error": pp.Error})))
			}
			for i, f := range pp.Files {
				if i > 0 {
					page.WriteString(", ")
				}
				page.WriteString(fmt.Sprintf(`<a href="%s">%s</a>`, esc(f), esc(path.Base(f))))
			}
			page.WriteString(`</li>`)
		}
		page.WriteString(`</ul>`)
	}
	page.WriteString(`</html>`)
	w, err := zw.Create("README.html")
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(page.String())); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	maxBytes := limits.Bytes(a.Config.Get(), limits.PrivacyExportMB)
	if int64(buf.Len()) > maxBytes {
		return fmt.Errorf("the copy is larger than %d MB (limit %s)", maxBytes>>20, limits.PrivacyExportMB)
	}
	f, err := a.Files.Put(ctx, bytes.NewReader(buf.Bytes()), fmt.Sprintf("personal-data-%d.zip", id))
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE privacy_exports SET status = 'done', finished_at = now(), expires_at = now() + make_interval(days => $3),
			file = $2, size = $4 WHERE id = $1`, id, f.Hash, PrivacyExportDays, f.Size); err != nil {
			return err
		}
		_, err := a.Notify.SendQ(ctx, tx, []int64{uid}, notify.Message{Kind: privacyExportKind, EntityType: "privacy_export", EntityID: id, Link: "/app/profile#ew-privacy",
			Text: func(l string) (string, string) {
				p := map[string]string{"days": fmt.Sprint(PrivacyExportDays)}
				return a.I18n.T(ctx, l, "privacy.export_ready_title", p), a.I18n.T(ctx, l, "privacy.export_ready_body", p)
			}})
		return err
	})
}

// personRows reads the rows of table whose column col holds the person
// (by account, handle or e-mail), without the columns that hold secrets,
// at most max rows; withheld names the columns left out (privacy.Withheld),
// more is true when there were more rows.
func (a *App) personRows(ctx context.Context, table, col, by string, uid int64, handle string, max int) (list []map[string]any, withheld []string, more bool, err error) {
	t, c := pgx.Identifier{table}.Sanitize(), pgx.Identifier{col}.Sanitize()
	var where string
	args := []any{max + 1}
	switch {
	case by == privacy.ByAccount && table+"."+col == dataPersonColumn:
		where, args = dataPersonMatch("$2", "$3"), append(args, uid, a.dataPersonFields())
	case by == privacy.ByAccount:
		where, args = c+" = $2", append(args, uid)
	case by == privacy.ByHandle:
		where, args = c+" = $2", append(args, handle)
	case by == privacy.ByEmail:
		where, args = "lower("+c+") IN (SELECT lower(email) FROM users WHERE id = $2 UNION SELECT lower(email) FROM user_emails WHERE user_id = $2)", append(args, uid)
	default:
		return nil, nil, false, nil
	}
	// identifiers come from the register (checked there), quoted all the same
	rows, err := a.DB.Query(ctx, "SELECT to_jsonb(x) FROM "+t+" x WHERE "+where+" LIMIT $1", args...)
	if err != nil {
		return nil, nil, false, err
	}
	list, err = pgx.CollectRows(rows, pgx.RowTo[map[string]any])
	if err != nil {
		return nil, nil, false, err
	}
	if len(list) > max {
		list, more = list[:max], true
	}
	left := map[string]bool{}
	for _, r := range list {
		for k := range r {
			if privacy.Withheld(table, k) {
				delete(r, k)
				left[k] = true
			}
		}
	}
	return list, slices.Sorted(maps.Keys(left)), more, nil
}

// privacyIndexEntry is one kind of data of one site in index.json.
type privacyIndexEntry struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Site string `json:"site"`
	File string `json:"file"`
	Rows int    `json:"entries"`
}

// privacyFile is the file of one kind, written once the titles are in.
type privacyFile struct {
	key  string
	data map[string]any
	all  map[string][]map[string]any
}

// privacySites are the sites whose data belong to a person of this site:
// with accounts of the instance, every site that shares them (this one
// first); with accounts of its own, this site only (a person of another
// site is another person).
func (a *App) privacySites() []*App {
	out := []*App{a}
	if a.SeparateAccounts || a.Instance == nil {
		return out
	}
	for _, s := range a.Instance.Sites() {
		if s != a && !s.SeparateAccounts {
			out = append(out, s)
		}
	}
	return out
}

// siteGone reports whether the schema of the site s was dropped after the
// list of sites was read (the site deleted, here or on another node): its
// data went with it. Any error means not gone, so a real failure is not
// hidden.
func (a *App) siteGone(ctx context.Context, s *App) bool {
	if s == a {
		return false
	}
	var gone bool
	err := a.DB.QueryRow(ctx, `SELECT to_regnamespace($1) IS NULL`, db.SiteSchema(s.Site)).Scan(&gone)
	return err == nil && gone
}

// sharedTables are the tables of the schema shared by the sites (the
// accounts and what belongs to them): read once, from the site asked.
func (a *App) sharedTables(ctx context.Context) (map[string]bool, error) {
	rows, err := a.DB.Query(ctx, `SELECT relname FROM pg_class WHERE relnamespace = $1::regnamespace AND relkind IN ('r', 'p')`, db.SharedSchema)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out, nil
}

// privacyFiles gathers the person's data of this site, kind by kind of its
// register, without the tables in skip, with the titles of what the rows
// name checked against the person's rights here.
func (a *App) privacyFiles(ctx context.Context, uid int64, handle string, emails []string, lang string, maxRows int, skip map[string]bool) ([]privacyFile, []privacyIndexEntry, error) {
	var files []privacyFile
	var index []privacyIndexEntry
	register := a.PrivacyRegister(ctx, lang)
	// the columns of each table that hold a person: in a row found for
	// this person, those holding someone else are emptied (Art. 15 (4)
	// GDPR: a copy must not reveal others)
	people := map[string][]string{}
	for _, k := range register {
		for _, c := range k.Columns {
			column, _ := privacy.SplitColumn(c)
			table, _, _ := strings.Cut(column, ".")
			people[table] = append(people[table], c)
		}
	}
	for _, k := range register {
		if k.SDK {
			continue // the plugin keeps it: fetched once for all sites (exportPluginData)
		}
		data := map[string]any{"kind": k.Key, "site": a.Site, "texts": k.Texts}
		tables := map[string][]map[string]any{}
		var cut []string
		withheld := map[string][]string{}
		n := 0
		for _, c := range k.Columns {
			column, by := privacy.SplitColumn(c)
			if by == privacy.ByName || by == privacy.ByText {
				continue // found through the account column of the same rows
			}
			table, col, _ := strings.Cut(column, ".")
			if skip[table] {
				continue // shared by the sites: in the copy once, with the site asked
			}
			rows, left, more, err := a.personRows(ctx, table, col, by, uid, handle, maxRows)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", column, err)
			}
			for _, r := range rows {
				if !privacy.OwnRows(c) {
					// shared with others (a page they edited, a request
					// they decided): a reference, not the content, which
					// the person may no longer be allowed to read
					referenceOnly(r, col)
				}
				hideOthers(r, people[table], uid, handle, emails)
			}
			if more {
				cut = append(cut, column)
			}
			if len(left) > 0 {
				withheld[column] = left
			}
			if len(rows) > 0 {
				tables[column] = rows
				n += len(rows)
			}
		}
		if n == 0 && skip != nil {
			continue // another site: only the kinds it holds something of
		}
		data["rows"] = tables
		if len(withheld) > 0 {
			// the copy names what it left out and why (privacy.Withheld)
			data["withheld"] = withheld
		}
		if len(cut) > 0 {
			// honest about the limit: these tables held more entries
			data["incomplete"] = map[string]any{"columns": cut, "limit": maxRows, "limit_key": limits.PrivacyExportRows}
		}
		files = append(files, privacyFile{key: k.Key, data: data, all: tables})
		index = append(index, privacyIndexEntry{Key: k.Key, Name: k.Texts.Name, File: k.Key + ".json", Rows: n})
	}
	// the titles of the pages and categories the rows name, only where
	// the person may still see them here (one lookup for all rows)
	all := map[string][]map[string]any{} // by table
	for _, f := range files {
		for column, rows := range f.all {
			table, _, _ := strings.Cut(column, ".")
			all[table] = append(all[table], rows...)
		}
	}
	if err := a.addTitles(ctx, uid, lang, all); err != nil {
		return nil, nil, err
	}
	return files, index, nil
}

// addTitles names the pages and categories of the rows of a copy (by
// table) for the person uid (decision of 14.12.2026: an id alone means
// little to the person): a page or category itself, a row with element_id
// or category_id, or an audit entry about an element or a category gets
// the title in the person's language, only if the person may see it now;
// otherwise it says that it is no longer visible. The title comes from the
// page or category itself, never from the row (an audit entry may hold an
// old, now confidential title).
func (a *App) addTitles(ctx context.Context, uid int64, lang string, byTable map[string][]map[string]any) error {
	type ref struct {
		row  map[string]any
		kind string // element | category
		id   int64
	}
	var refs []ref
	ids := map[string][]int64{}
	add := func(r map[string]any, kind string, v any) {
		if id, ok := asID(v); ok {
			refs = append(refs, ref{r, kind, id})
			ids[kind] = append(ids[kind], id)
		}
	}
	for table, rows := range byTable {
		for _, r := range rows {
			switch table {
			case "elements":
				add(r, "element", r["id"])
			case "categories":
				add(r, "category", r["id"])
			}
			add(r, "element", r["element_id"])
			add(r, "category", r["category_id"])
			if t, _ := r["entity_type"].(string); t == "element" || t == "category" {
				add(r, t, r["entity_id"])
			}
		}
	}
	if len(refs) == 0 {
		return nil
	}
	if a.privacyDisabled {
		// a disabled site shows nothing to anybody: every reference is
		// marked as not visible, with no title
		for _, r := range refs {
			r.row[r.kind+"_visible"] = false
		}
		return nil
	}
	p, err := a.Auth.LoadPrincipal(ctx, uid)
	if err != nil {
		return err
	}
	pctx := identity.With(ctx, p)
	titles := map[string]map[int64]string{"element": {}, "category": {}}
	if len(ids["element"]) > 0 {
		visible, err := a.Content.VisibleElements(pctx, ids["element"])
		if err != nil {
			return err
		}
		var seen []int64
		for id := range visible {
			seen = append(seen, id)
		}
		// acl: only the elements VisibleElements allowed for the person
		rows, err := a.DB.Query(ctx, `SELECT id, titles FROM elements WHERE id = ANY($1)`, seen)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var t map[string]string
			if err := rows.Scan(&id, &t); err != nil {
				return err
			}
			titles["element"][id] = pickLang(t, lang)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if len(ids["category"]) > 0 {
		cats, err := a.Content.VisibleCategoryTitles(pctx, ids["category"])
		if err != nil {
			return err
		}
		for id, t := range cats {
			titles["category"][id] = pickLang(t, lang)
		}
	}
	for _, r := range refs {
		if t, ok := titles[r.kind][r.id]; ok {
			r.row[r.kind+"_title"] = t
		} else {
			r.row[r.kind+"_visible"] = false
		}
	}
	return nil
}

// referenceColumnRe matches the columns a reference to a shared row keeps:
// ids, times, and what kind of entry it is.
var referenceColumnRe = regexp.MustCompile(`^(id|at|rev|revision|version|kind|type|state|status|action|via|ip|user_agent|entity_type|method|purpose|vote)$|_id$|_at$`)

// referenceOnly reduces a shared row to a reference: the columns of
// referenceColumnRe and the column that holds the person.
func referenceOnly(row map[string]any, col string) {
	for k := range row {
		if k != col && !referenceColumnRe.MatchString(k) {
			delete(row, k)
		}
	}
}

// hideOthers empties the columns of a row that hold another person than
// the one the copy is for (by account, handle, e-mail or a name as
// written, which is kept only in rows that are the person's own).
func hideOthers(row map[string]any, columns []string, uid int64, handle string, emails []string) {
	own := false
	for _, c := range columns {
		column, by := privacy.SplitColumn(c)
		_, col, _ := strings.Cut(column, ".")
		if by == privacy.ByAccount && isID(row[col], uid) {
			own = true
		}
	}
	for _, c := range columns {
		column, by := privacy.SplitColumn(c)
		_, col, _ := strings.Cut(column, ".")
		v, ok := row[col]
		if !ok || v == nil {
			continue
		}
		switch by {
		case privacy.ByAccount:
			if !isID(v, uid) {
				row[col] = nil
			}
		case privacy.ByHandle:
			if s, _ := v.(string); s != handle {
				row[col] = nil
			}
		case privacy.ByEmail:
			if s, _ := v.(string); !slices.Contains(emails, strings.ToLower(s)) {
				row[col] = nil
			}
		case privacy.ByName, privacy.ByText:
			if !own {
				row[col] = nil
			}
		}
	}
}

// asID reads a positive id from a value of to_jsonb.
func asID(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok || f < 1 || f != float64(int64(f)) {
		return 0, false
	}
	return int64(f), true
}

// isID reports whether a value from to_jsonb is the account id uid.
func isID(v any, uid int64) bool {
	f, ok := v.(float64)
	return ok && int64(f) == uid
}

// pluginExport is the part of an SDK plugin in a copy of a person's data:
// the files it gave, or why it gave none (the copy says so instead of
// leaving it out silently).
type pluginExport struct {
	Plugin string   `json:"plugin"`
	Files  []string `json:"files"`
	Error  string   `json:"error,omitempty"`
}

// pluginFileRe: the name of a file a plugin gives (no paths).
var pluginFileRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// exportPluginData asks every SDK plugin that keeps personal data for its
// part of the copy (Privacy.ExportPersonalData) and writes its files to
// plugins/<plugin-id>/ in zw: names checked, at most maxPluginFiles files
// and the size limit of the whole copy, within a time limit per plugin.
func (a *App) exportPluginData(ctx context.Context, zw *zip.Writer, uid int64, handle string, emails []string, requestID string) []pluginExport {
	if a.Instance == nil {
		return nil
	}
	maxBytes := limits.Bytes(a.Config.Get(), limits.PrivacyExportMB)
	wait := time.Duration(limits.Value(a.Config.Get(), limits.PrivacyExportPluginSeconds)) * time.Second
	username, _, _ := strings.Cut(handle, "@")
	email := ""
	if len(emails) > 0 {
		email = emails[0]
	}
	var out []pluginExport
	var total int64
	for _, pk := range a.Instance.SDK.PersonalData() {
		pe := pluginExport{Plugin: pk.Plugin, Files: []string{}}
		err := func() error {
			pctx, cancel := context.WithTimeout(ctx, wait)
			defer cancel()
			stream, err := a.Instance.SDK.ExportPersonalData(pctx, pk.Plugin, &pluginv1.PersonalDataRequest{
				Person: &pluginv1.PersonRef{Id: uid, Username: username, Email: email}, RequestId: requestID})
			if err != nil {
				return err
			}
			var cur io.Writer
			for {
				part, err := stream.Recv()
				if errors.Is(err, io.EOF) {
					return nil
				}
				if err != nil {
					return err
				}
				switch {
				case part.GetFile() != nil:
					name := part.GetFile().GetName()
					if !pluginFileRe.MatchString(name) || len(pe.Files) >= maxPluginFiles {
						return fmt.Errorf("a file name of letters, digits, ., _ and - (at most %d files): %q", maxPluginFiles, name)
					}
					full := "plugins/" + pk.Plugin + "/" + name
					if slices.Contains(pe.Files, full) {
						return fmt.Errorf("the file %s twice", name)
					}
					if cur, err = zw.Create(full); err != nil {
						return err
					}
					pe.Files = append(pe.Files, full)
				case part.GetChunk() != nil:
					if cur == nil {
						return errors.New("data before the name of a file")
					}
					total += int64(len(part.GetChunk().GetData()))
					if total > maxBytes {
						return fmt.Errorf("larger than the copy may be (limit %s)", limits.PrivacyExportMB)
					}
					if _, err := cur.Write(part.GetChunk().GetData()); err != nil {
						return err
					}
				}
			}
		}()
		if err != nil {
			a.Log.Warn("privacy: an SDK plugin gave no part of a copy", "plugin", pk.Plugin, "err", err)
			pe.Error = err.Error()
			if len(pe.Error) > 300 {
				pe.Error = pe.Error[:300]
			}
		}
		out = append(out, pe)
	}
	return out
}

// maxPluginFiles is the number of files one plugin may give for a copy.
const maxPluginFiles = 100
