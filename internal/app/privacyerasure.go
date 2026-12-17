package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/privacy"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The guided erasure of a person (privacy step 3 B, decisions of the
// project owner of 14.12.2026): on every site the person acts on
// (privacySites), each column of the register of personal data is
// deleted, anonymized or kept for a stated reason, then the account is
// deleted, all in one transaction. SDK plugins erase their part
// afterwards (privacy_erase_plugins), asked until each confirms.

// Actions of a step of the erasure.
const (
	EraseDelete    = "delete"    // the rows go
	EraseAnonymize = "anonymize" // the reference to the person is emptied, a name becomes "Deleted person"
	EraseKeep      = "keep"      // stays, with the reason
	ErasePlugin    = "plugin"    // an SDK plugin erases its own data
)

// eraseKept are the columns that stay, with the key of the reason
// (decisions of 14.12.2026): what proves who did what may not change.
var eraseKept = map[string]string{
	"audit_log.actor":           "privacy.erase.keep_audit",     // the name stays, so it shows that and by whom data were erased
	"key_log.actor":             "privacy.erase.keep_key_log",   // a hash chain: a change would break the proof of every later entry
	"key_votes.user_id":         "privacy.erase.keep_key_log",   // the votes of a key decision, part of the same proof
	"signatures.user_id":        "privacy.erase.keep_signature", // part of the sealed proof
	"signature_pending.user_id": "",                             // not a proof yet: erased like any own row
}

// EraseStep is what happens to one column of one site.
type EraseStep struct {
	Site     string `json:"site"`
	Kind     string `json:"kind"`
	KindName string `json:"kind_name"`
	Column   string `json:"column"`
	Entries  int64  `json:"entries"`
	Action   string `json:"action"`
	// Reason: why it stays (a text in the language of the request).
	Reason string `json:"reason,omitempty"`
	// Choice: the administrator may choose delete instead of the default
	// anonymize (rows others' rows depend on: only those without them go).
	Choice bool `json:"choice,omitempty"`
	// Uncounted: a name the wiki cannot tie to the account (no account
	// column in its rows); it stays, and its entries cannot be counted.
	Uncounted bool `json:"uncounted,omitempty"`
}

// ErasePlan is the preview of the erasure of a person.
type ErasePlan struct {
	User    int64       `json:"user"`
	Handle  string      `json:"handle"`
	Steps   []EraseStep `json:"steps"`
	Plugins []string    `json:"plugins"` // SDK plugins asked to erase their part
}

// eraseColumn is a column of the register with what the database says
// about it, for planning and running.
type eraseColumn struct {
	kind, kindName, table, col, by string
	own                            bool
	notNull, unique                bool
	fkDelete                       byte   // ON DELETE of a reference to users: c cascade, n set null, a/r refuse, 0 none
	accountCol                     string // the account column of the same table (for names as written)
	// parentCol references refCol of the same table with ON DELETE
	// CASCADE (replies): deleting a row takes the rows of others with it
	parentCol, refCol string
	// tableParent: some column of the table has parentCol (set for every
	// column of the table, for the texts of such rows)
	tableParent bool
}

// eraseColumns reads the register of site a with the facts of each column
// from the catalog of the database (one query), without the tables in
// skip and without the table of accounts.
func (a *App) eraseColumns(ctx context.Context, lang string, skip map[string]bool) ([]eraseColumn, []string, error) {
	var out []eraseColumn
	var plugins []string
	accountOf := map[string]string{}
	for _, k := range a.PrivacyRegister(ctx, lang) {
		if k.SDK {
			if !slices.Contains(plugins, k.Plugin) { // a plugin with several kinds is asked once
				plugins = append(plugins, k.Plugin)
			}
			continue
		}
		for _, c := range k.Columns {
			column, by := privacy.SplitColumn(c)
			table, col, _ := strings.Cut(column, ".")
			// the account itself goes last, with the rules of deleting an
			// account (Auth.DeleteUserTx), never as a row of a kind
			if skip[table] || table == "users" {
				continue
			}
			if by == privacy.ByAccount && accountOf[table] == "" {
				accountOf[table] = col
			}
			out = append(out, eraseColumn{kind: k.Key, kindName: k.Texts.Name, table: table, col: col, by: by, own: privacy.OwnRows(c)})
		}
	}
	if len(out) == 0 {
		return nil, plugins, nil
	}
	tables, cols := make([]string, len(out)), make([]string, len(out))
	for i, c := range out {
		tables[i], cols[i] = c.table, c.col
	}
	// the facts of every column at once: NOT NULL, a unique index of the
	// column alone, the ON DELETE of a reference to users, and whether the
	// table references itself with ON DELETE CASCADE
	rows, err := a.DB.Query(ctx, `
		SELECT x.i,
			coalesce(att.attnotnull, false),
			EXISTS (SELECT 1 FROM pg_index ix WHERE ix.indrelid = att.attrelid AND ix.indisunique AND ix.indnatts = 1 AND ix.indkey[0] = att.attnum),
			coalesce((SELECT con.confdeltype::text FROM pg_constraint con WHERE con.conrelid = att.attrelid AND con.contype = 'f'
				AND con.conkey = ARRAY[att.attnum] AND con.confrelid = to_regclass('users') LIMIT 1), ''),
			coalesce((SELECT pa.attname || ' ' || ra.attname FROM pg_constraint con
				JOIN pg_attribute pa ON pa.attrelid = con.conrelid AND pa.attnum = con.conkey[1]
				JOIN pg_attribute ra ON ra.attrelid = con.confrelid AND ra.attnum = con.confkey[1]
				WHERE con.conrelid = att.attrelid AND con.contype = 'f' AND con.confrelid = con.conrelid AND con.confdeltype = 'c'
					AND cardinality(con.conkey) = 1 LIMIT 1), '')
		FROM unnest($1::text[], $2::text[]) WITH ORDINALITY AS x(t, c, i)
		LEFT JOIN pg_attribute att ON att.attrelid = to_regclass(x.t) AND att.attname = x.c AND NOT att.attisdropped`, tables, cols)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var notNull, unique bool
		var del, parent string
		if err := rows.Scan(&i, &notNull, &unique, &del, &parent); err != nil {
			return nil, nil, err
		}
		c := &out[i-1]
		c.notNull, c.unique = notNull, unique
		c.parentCol, c.refCol, _ = strings.Cut(parent, " ")
		if del != "" {
			c.fkDelete = del[0]
		}
		c.accountCol = accountOf[c.table]
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	parentTables := map[string]bool{}
	for _, c := range out {
		if c.parentCol != "" {
			parentTables[c.table] = true
		}
	}
	for i := range out {
		out[i].tableParent = parentTables[out[i].table]
	}
	return out, plugins, nil
}

// action decides what happens to a column (choices: kinds the
// administrator switched to delete).
func (c eraseColumn) action(choices map[string]string) (action, reason string, choice bool) {
	if r, ok := eraseKept[c.table+"."+c.col]; ok && r != "" {
		return EraseKeep, r, false
	}
	switch c.by {
	case privacy.ByAccount:
		switch {
		case c.own && c.parentCol != "" && !c.notNull:
			// deleting would take the rows of others that depend on these
			// (replies): anonymized, unless the administrator chose delete
			// (then only rows nothing depends on go)
			if choices[c.kind] == EraseDelete {
				return EraseDelete, "", true
			}
			return EraseAnonymize, "", true
		case c.own:
			return EraseDelete, "", false
		case !c.notNull:
			return EraseAnonymize, "", false
		case c.fkDelete == 'c':
			return EraseDelete, "", false // the database deletes them with the account
		}
		return EraseKeep, "privacy.erase.keep_reference", false
	case privacy.ByName:
		if c.accountCol == "" {
			return EraseKeep, "privacy.erase.keep_unknown_name", false
		}
		return EraseAnonymize, "", false
	case privacy.ByText:
		// the text stays with anonymized rows; it is replaced only where
		// the administrator chose delete and rows stay because others'
		// rows depend on them (decision of 14.12.2026)
		if c.accountCol != "" && c.tableParent && choices[c.kind] == EraseDelete {
			return EraseAnonymize, "", false
		}
		return "", "", false
	}
	// a handle or an e-mail address: a column that must be unique cannot
	// hold the same text many times; such rows go
	if c.unique {
		return EraseDelete, "", false
	}
	return EraseAnonymize, "", false
}

// match is the condition that finds the person's rows of a column, with
// its value as parameter $n (the account, the handle or the e-mail
// addresses); identifiers from the register (checked there) are quoted
// all the same.
func (c eraseColumn) match(n int, uid int64, t eraseTargetInfo) (string, any) {
	tb, col := pgx.Identifier{c.table}.Sanitize(), pgx.Identifier{c.col}.Sanitize()
	switch c.by {
	case privacy.ByAccount:
		return fmt.Sprintf("%s.%s = $%d", tb, col, n), uid
	case privacy.ByHandle:
		return fmt.Sprintf("%s.%s = $%d", tb, col, n), t.handle
	case privacy.ByEmail:
		return fmt.Sprintf("lower(%s.%s) = ANY($%d)", tb, col, n), t.emails
	}
	// a name or a text: by the account of the same rows
	return fmt.Sprintf("%s.%s = $%d", tb, pgx.Identifier{c.accountCol}.Sanitize(), n), uid
}

// ErasePreview shows what the erasure of the person uid would do, on
// every site the person acts on, in lang (the caller checked the
// permission). Counting needs one query per site.
func (a *App) ErasePreview(ctx context.Context, uid int64, lang string, choices map[string]string) (*ErasePlan, error) {
	p, err := a.eraseTarget(ctx, uid)
	if err != nil {
		return nil, err
	}
	plan := &ErasePlan{User: uid, Handle: p.handle, Steps: []EraseStep{}, Plugins: []string{}}
	sites, closeSites, err := a.privacySiteList(ctx)
	defer closeSites()
	if err != nil {
		return nil, err
	}
	for i, ps := range sites {
		s := ps.app
		cols, plugins, err := s.eraseColumns(ctx, lang, ps.skip)
		if err != nil && a.siteGone(ctx, s) {
			continue // deleted meanwhile: its data went with it
		}
		if err != nil {
			return nil, fmt.Errorf("site %s: %w", s.Site, err)
		}
		if i == 0 {
			plan.Plugins = append(plan.Plugins, plugins...)
		}
		// what happens to each column; only columns found by the person
		// are counted (a name without an account column is not)
		var counted []eraseColumn
		var steps []EraseStep
		for _, c := range cols {
			action, reason, choice := c.action(choices)
			if action == "" {
				continue // goes with its row, or stays with it
			}
			st := EraseStep{Site: s.Site, Kind: c.kind, KindName: c.kindName, Column: c.table + "." + c.col, Action: action, Choice: choice}
			if reason != "" {
				st.Reason = a.I18n.T(ctx, lang, reason, nil)
			}
			if c.by != privacy.ByAccount && c.accountCol == "" && (c.by == privacy.ByName || c.by == privacy.ByText) {
				st.Uncounted = true
				plan.Steps = append(plan.Steps, st)
				continue
			}
			counted, steps = append(counted, c), append(steps, st)
		}
		if len(counted) == 0 {
			continue
		}
		parts, args := make([]string, len(counted)), make([]any, len(counted))
		for j, c := range counted {
			cond, arg := c.match(j+1, uid, p)
			parts[j], args[j] = fmt.Sprintf("(SELECT count(*) FROM %s WHERE %s)", pgx.Identifier{c.table}.Sanitize(), cond), arg
		}
		counts := make([]int64, len(counted))
		dest := make([]any, len(counted))
		for j := range counts {
			dest[j] = &counts[j]
		}
		if err := s.DB.QueryRow(ctx, "SELECT "+strings.Join(parts, ", "), args...).Scan(dest...); err != nil {
			if a.siteGone(ctx, s) {
				continue
			}
			return nil, fmt.Errorf("site %s: %w", s.Site, err)
		}
		for j, st := range steps {
			if counts[j] > 0 {
				st.Entries = counts[j]
				plan.Steps = append(plan.Steps, st)
			}
		}
	}
	return plan, nil
}

// eraseTarget is what identifies the person uid, read before anything
// changes.
type eraseTargetInfo struct {
	handle, email, lang string
	emails              []string
	// dataKinds and dataKeys: the fields of the type person in data of
	// blocks, as pairs (kind, field), of every registered kind
	dataKinds, dataKeys []string
}

func (a *App) eraseTarget(ctx context.Context, uid int64) (eraseTargetInfo, error) {
	var t eraseTargetInfo
	err := a.DB.QueryRow(ctx, `SELECT username || '@' || provider, email, language,
			coalesce((SELECT array_agg(DISTINCT lower(e)) FROM (SELECT u.email AS e UNION SELECT email FROM user_emails WHERE user_id = u.id) x WHERE e <> ''), '{}')
		FROM users u WHERE id = $1`, uid).Scan(&t.handle, &t.email, &t.lang, &t.emails)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, apperr.NotFound("user")
	}
	if a.Content != nil {
		t.dataKinds, t.dataKeys = a.Content.PersonFields()
	}
	return t, err
}

// EraseInput says why a person is erased: a confirmed request of the
// person, or the reason of the administrator (required without a
// request, e.g. when someone leaves).
type EraseInput struct {
	Request int64             `json:"request"`
	Reason  string            `json:"reason"`
	Choices map[string]string `json:"choices"` // kind -> delete, where the preview offers a choice
}

// EraseResult is what the erasure did.
type EraseResult struct {
	Steps   []EraseStep `json:"steps"`
	Plugins []string    `json:"plugins"`
}

// ErasePerson erases the person uid on every site they act on, in one
// transaction with the deletion of the account (Auth.DeleteUserTx): names
// and addresses first, then the person's own rows, then the references
// to the account; what stays has a reason. The person gets an e-mail (to
// the address of the account, in the same transaction); the audit log
// records kinds and numbers, never the values. The caller checked the
// permission and a fresh sign-in.
func (a *App) ErasePerson(ctx context.Context, uid int64, in EraseInput) (*EraseResult, error) {
	me := identity.From(ctx).ID()
	switch {
	case uid == me:
		return nil, apperr.BadRequest("you cannot erase your own account; another administrator does it")
	case in.Request == 0 && strings.TrimSpace(in.Reason) == "":
		return nil, apperr.BadRequest("without a request of the person, a reason is required")
	case len(in.Reason) > 2000:
		return nil, apperr.BadRequest("reason: at most 2000 characters")
	}
	for k, v := range in.Choices {
		if v != EraseDelete && v != EraseAnonymize {
			return nil, apperr.BadRequest("choice of %s: delete or anonymize", k)
		}
	}
	t, err := a.eraseTarget(ctx, uid)
	if err != nil {
		return nil, err
	}
	if in.Request != 0 {
		var status string
		err := a.DB.QueryRow(ctx, `SELECT status FROM privacy_erase_requests WHERE id = $1 AND user_id = $2`, in.Request, uid).Scan(&status)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil, apperr.NotFound("request")
		case err != nil:
			return nil, err
		case status != "confirmed":
			return nil, apperr.Conflict("the request is %s; only a confirmed request is carried out", status)
		}
	}
	// every site the person acts on, disabled ones too (read without
	// opening them)
	sites, closeSites, err := a.privacySiteList(ctx)
	defer closeSites()
	if err != nil {
		return nil, err
	}
	res := &EraseResult{Steps: []EraseStep{}, Plugins: []string{}}
	err = pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		for i, ps := range sites {
			s := ps.app
			if i == 0 {
				cols, plugins, err := s.eraseColumns(ctx, t.lang, nil)
				if err != nil {
					return fmt.Errorf("site %s: %w", s.Site, err)
				}
				res.Plugins = plugins
				steps, err := s.eraseSite(ctx, tx, uid, t, cols, in.Choices)
				if err != nil {
					return fmt.Errorf("site %s: %w", s.Site, err)
				}
				res.Steps = append(res.Steps, steps...)
				continue
			}
			// another site, in a savepoint of its own: a site deleted
			// meanwhile (its data went with it) is left out, any other
			// failure undoes everything
			steps, err := a.eraseOtherSite(ctx, tx, s, uid, t, ps.skip, in.Choices)
			if err != nil && a.siteGone(ctx, s) {
				continue
			}
			if err != nil {
				return fmt.Errorf("site %s: %w", s.Site, err)
			}
			res.Steps = append(res.Steps, steps...)
		}
		// back to this site for the account, the record and the e-mail
		if _, err := tx.Exec(ctx, `SELECT set_config('search_path', $1, true)`, pgx.Identifier{db.SiteSchema(a.Site)}.Sanitize()+", "+db.SharedSchema); err != nil {
			return err
		}
		for _, p := range res.Plugins {
			if _, err := tx.Exec(ctx, `INSERT INTO privacy_erase_plugins (plugin_id, user_id, handle, email) VALUES ($1, $2, $3, $4)
				ON CONFLICT (plugin_id, user_id) DO NOTHING`, p, uid, t.handle, t.email); err != nil {
				return err
			}
		}
		if t.email != "" {
			label := func(key string) string { return a.I18n.T(ctx, t.lang, key, nil) }
			if _, err := a.Mail.Enqueue(ctx, tx, mail.Message{To: []string{t.email}, Subject: label("privacy.erase.mail_subject"),
				Text: label("privacy.erase.mail_body"), Source: "core.privacy", Ref: fmt.Sprintf("user:%d", uid)}); err != nil {
				return err
			}
		}
		counts := map[string]int64{}
		for _, st := range res.Steps {
			counts[st.Site+":"+st.Kind+":"+st.Action] += st.Entries
		}
		detail := map[string]any{"entries": counts, "plugins": res.Plugins}
		if in.Request != 0 {
			detail["request"] = in.Request
		} else {
			detail["reason"] = in.Reason
		}
		// the record of the erasure, before the account goes (its rules
		// check the account); the request goes with the account
		if err := audit.Log(ctx, tx, "privacy.erase", "user", uid, nil, detail); err != nil {
			return err
		}
		return a.Auth.DeleteUserTx(ctx, tx, uid)
	})
	if err != nil {
		return nil, err
	}
	a.Auth.Deleted(ctx)
	if len(res.Plugins) > 0 {
		a.Workers.Trigger("privacy.erase_plugins")
	}
	return res, nil
}

// eraseOtherSite erases the person's data on the site s (not this one)
// in a savepoint of tx, with s's tables first on the search path and
// without the tables in skip (the shared ones, erased with this site).
func (a *App) eraseOtherSite(ctx context.Context, tx pgx.Tx, s *App, uid int64, t eraseTargetInfo, skip map[string]bool, choices map[string]string) ([]EraseStep, error) {
	cols, _, err := s.eraseColumns(ctx, t.lang, skip)
	if err != nil {
		return nil, err
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sp.Rollback(ctx) }() // after Commit: nothing to undo
	if _, err := sp.Exec(ctx, `SELECT set_config('search_path', $1, true)`, pgx.Identifier{db.SiteSchema(s.Site)}.Sanitize()+", "+db.SharedSchema); err != nil {
		return nil, err
	}
	steps, err := s.eraseSite(ctx, sp, uid, t, cols, choices)
	if err != nil {
		return nil, err
	}
	return steps, sp.Commit(ctx)
}

// eraseSite erases the person's data of one site in tx: names and
// addresses first (their rows are found by the account of the same row),
// then the person's own rows, then the references to the account.
func (a *App) eraseSite(ctx context.Context, tx pgx.Tx, uid int64, t eraseTargetInfo, cols []eraseColumn, choices map[string]string) ([]EraseStep, error) {
	label := a.I18n.T(ctx, a.Config.Get().I18n.DefaultLanguage, "privacy.erase.deleted_person", nil)
	var steps []EraseStep
	run := func(c eraseColumn, action, sql string, args ...any) error {
		tag, err := tx.Exec(ctx, sql, args...)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", c.table, c.col, err)
		}
		if n := tag.RowsAffected(); n > 0 {
			steps = append(steps, EraseStep{Site: a.Site, Kind: c.kind, KindName: c.kindName, Column: c.table + "." + c.col, Entries: n, Action: action})
		}
		return nil
	}
	deleted := a.I18n.T(ctx, a.Config.Get().I18n.DefaultLanguage, "privacy.erase.deleted_text", nil)
	// first the person's own rows that go; then names, addresses and texts
	// (found by the account of the same rows, still there); then the
	// references to the account
	for _, c := range cols {
		action, _, _ := c.action(choices)
		if c.by != privacy.ByAccount || action != EraseDelete {
			continue // (a reference the database deletes with the account goes here too, counted)
		}
		t2 := pgx.Identifier{c.table}.Sanitize()
		cond, arg := c.match(1, uid, t)
		var err error
		if c.own && c.parentCol != "" {
			// only rows nothing else depends on go; the others stay, anonymized below
			parent, ref := pgx.Identifier{c.parentCol}.Sanitize(), pgx.Identifier{c.refCol}.Sanitize()
			err = run(c, EraseDelete, fmt.Sprintf(`DELETE FROM %s WHERE %s AND NOT EXISTS (SELECT 1 FROM %s child WHERE child.%s = %s.%s)`,
				t2, cond, t2, parent, t2, ref), arg)
		} else {
			err = run(c, EraseDelete, fmt.Sprintf(`DELETE FROM %s WHERE %s`, t2, cond), arg)
		}
		if err != nil {
			return nil, err
		}
	}
	for _, c := range cols {
		action, _, _ := c.action(choices)
		if c.by == privacy.ByAccount || action == "" || action == EraseKeep {
			continue
		}
		t2, col := pgx.Identifier{c.table}.Sanitize(), pgx.Identifier{c.col}.Sanitize()
		cond, arg := c.match(1, uid, t)
		var err error
		switch {
		case action == EraseDelete: // a unique address: its rows go
			err = run(c, EraseDelete, fmt.Sprintf(`DELETE FROM %s WHERE %s`, t2, cond), arg)
		case c.by == privacy.ByText:
			err = run(c, EraseAnonymize, fmt.Sprintf(`UPDATE %s SET %s = $2 WHERE %s`, t2, col, cond), arg, deleted)
		default:
			err = run(c, EraseAnonymize, fmt.Sprintf(`UPDATE %s SET %s = $2 WHERE %s`, t2, col, cond), arg, label)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := eraseDataPersons(ctx, tx, uid, t, cols, run); err != nil {
		return nil, err
	}
	for _, c := range cols {
		action, _, _ := c.action(choices)
		stays := c.own && c.parentCol != "" // rows others depend on: the reference goes, the row stays
		if c.by != privacy.ByAccount || !(action == EraseAnonymize || (stays && action == EraseDelete)) {
			continue
		}
		t2, col := pgx.Identifier{c.table}.Sanitize(), pgx.Identifier{c.col}.Sanitize()
		cond, arg := c.match(1, uid, t)
		if err := run(c, EraseAnonymize, fmt.Sprintf(`UPDATE %s SET %s = NULL WHERE %s`, t2, col, cond), arg); err != nil {
			return nil, err
		}
	}
	return steps, nil
}

// eraseDataPersons removes the person from the fields of the type person
// in the JSON of data of blocks (decision of 14.12.2026); the column
// element_data.person is emptied with the other references. Only where
// the site has the table (cols holds its column).
func eraseDataPersons(ctx context.Context, tx pgx.Tx, uid int64, t eraseTargetInfo, cols []eraseColumn,
	run func(c eraseColumn, action, sql string, args ...any) error) error {
	if len(t.dataKinds) == 0 {
		return nil
	}
	for _, c := range cols {
		if c.table != "element_data" || c.col != "person" {
			continue
		}
		c.col = "data"
		return run(c, EraseAnonymize, `UPDATE element_data d
			SET data = d.data - ARRAY(SELECT f.key FROM unnest($2::text[], $3::text[]) f(kind, key)
				WHERE f.kind = d.kind AND d.data -> f.key = to_jsonb($1::bigint)), updated_at = now()
			WHERE EXISTS (SELECT 1 FROM unnest($2::text[], $3::text[]) f(kind, key)
				WHERE f.kind = d.kind AND d.data -> f.key = to_jsonb($1::bigint))`, uid, t.dataKinds, t.dataKeys)
	}
	return nil
}

// erasePluginsBatch is how many plugins one run of the job asks at most.
const erasePluginsBatch = 20

// RunPrivacyErasePlugins asks the SDK plugins that keep personal data to
// erase their part of the persons erased (privacy_erase_plugins), until
// each confirms: a failure is asked again later, with a growing wait (up
// to a day), never given up. A confirmation empties handle and e-mail of
// the record and goes into the audit log. Rows are claimed with SKIP
// LOCKED, so every site and every node of a cluster may run the job.
func (a *App) RunPrivacyErasePlugins(ctx context.Context) error {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	wait := time.Duration(limits.Value(a.Config.Get(), limits.PrivacyExportPluginSeconds)) * time.Second
	for range erasePluginsBatch {
		var plugin, handle, email string
		var uid int64
		var attempts int
		err := a.DB.QueryRow(ctx, `UPDATE privacy_erase_plugins SET attempts = attempts + 1,
				next_at = now() + least(interval '1 minute' * power(2, attempts), interval '1 day')
			WHERE (plugin_id, user_id) = (SELECT plugin_id, user_id FROM privacy_erase_plugins
				WHERE state = 'open' AND next_at <= now() ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING plugin_id, user_id, handle, email, attempts`).Scan(&plugin, &uid, &handle, &email, &attempts)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		username, _, _ := strings.Cut(handle, "@")
		pctx, cancel := context.WithTimeout(ctx, wait)
		res, err := a.Instance.SDK.ErasePersonalData(pctx, plugin, &pluginv1.ErasePersonalDataRequest{
			Person: &pluginv1.PersonRef{Id: uid, Username: username, Email: email}, Mode: pluginv1.ErasePersonalDataRequest_MODE_DELETE})
		cancel()
		if err != nil {
			msg := err.Error()
			if len(msg) > 500 {
				msg = msg[:500]
			}
			if _, err := a.DB.Exec(ctx, `UPDATE privacy_erase_plugins SET last_error = $3 WHERE plugin_id = $1 AND user_id = $2`, plugin, uid, msg); err != nil {
				return err
			}
			a.Log.Warn("SDK plugin did not erase personal data yet", "plugin", plugin, "attempt", attempts, "err", msg)
			continue
		}
		if err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE privacy_erase_plugins SET state = 'done', handle = '', email = '', last_error = '', erased = $3, done_at = now()
				WHERE plugin_id = $1 AND user_id = $2`, plugin, uid, res.GetErased()); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "privacy.erase.plugin", "user", uid, nil, map[string]any{"plugin": plugin, "erased": res.GetErased()})
		}); err != nil {
			return err
		}
	}
	return nil
}

// ErasePluginState is what a plugin still has to erase, or erased.
type ErasePluginState struct {
	Plugin    string     `json:"plugin"`
	User      int64      `json:"user"`
	State     string     `json:"state"`
	Attempts  int        `json:"attempts"`
	LastError string     `json:"last_error,omitempty"`
	Erased    *int64     `json:"erased,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	DoneAt    *time.Time `json:"done_at,omitempty"`
}

// ErasePlugins lists the erasures of SDK plugins, the open ones first (at
// most 200), for the administration: no handle, no address.
func (a *App) ErasePlugins(ctx context.Context) ([]ErasePluginState, error) {
	rows, err := a.DB.Query(ctx, `SELECT plugin_id, user_id, state, attempts, last_error, erased, created_at, done_at
		FROM privacy_erase_plugins ORDER BY state = 'open' DESC, created_at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ErasePluginState, error) {
		var s ErasePluginState
		err := r.Scan(&s.Plugin, &s.User, &s.State, &s.Attempts, &s.LastError, &s.Erased, &s.CreatedAt, &s.DoneAt)
		return s, err
	})
}
