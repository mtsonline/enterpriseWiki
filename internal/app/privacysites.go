package app

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/privacy"
)

// privacySite is one site whose data belong to a person of this site, as
// the overview, the copy and the erasure read it: skip names the tables
// left out there (the shared ones, counted once on the site asked, and
// on a disabled site the tables it does not have).
type privacySite struct {
	app      *App
	skip     map[string]bool
	disabled bool
}

// privacySiteList is privacySites with the disabled sites that share the
// accounts (decision of 14.12.2026): a disabled site is not opened, but
// its data are still the person's. It is read through a view of its own
// schema (privacyView) that close releases. This site comes first.
func (a *App) privacySiteList(ctx context.Context) (list []privacySite, closeAll func(), err error) {
	var views []*App
	closeAll = func() {
		for _, v := range views {
			v.DB.Close()
		}
	}
	open := a.privacySites()
	list = append(list, privacySite{app: a})
	if len(open) == 1 && (a.SeparateAccounts || a.Instance == nil) {
		return list, closeAll, nil
	}
	shared, err := a.sharedTables(ctx)
	if err != nil {
		return nil, closeAll, err
	}
	listed := map[string]bool{a.Site: true}
	for _, s := range open[1:] {
		list = append(list, privacySite{app: s, skip: shared})
		listed[s.Site] = true
	}
	names, err := a.disabledPrivacySites(ctx)
	if err != nil {
		return nil, closeAll, err
	}
	for _, name := range names {
		if listed[name] {
			continue // disabled meanwhile, still open here: read once, open
		}
		v, skip, err := a.privacyView(ctx, name, shared)
		if err != nil {
			closeAll()
			return nil, func() {}, err
		}
		views = append(views, v)
		list = append(list, privacySite{app: v, skip: skip, disabled: true})
	}
	return list, closeAll, nil
}

// disabledPrivacySites are the disabled sites with the accounts of the
// instance whose schema still exists (a site being deleted is disabled
// first, its schema dropped next).
func (a *App) disabledPrivacySites(ctx context.Context) ([]string, error) {
	if a.SeparateAccounts || a.Instance == nil {
		return nil, nil
	}
	rows, err := a.Instance.Shared.Query(ctx, `SELECT name FROM sites WHERE disabled AND accounts <> 'separate' AND name <> $1 ORDER BY name`, a.Site)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range names {
		if !db.ValidSiteName(n) {
			continue
		}
		var exists bool
		if err := a.DB.QueryRow(ctx, `SELECT to_regnamespace($1) IS NOT NULL`, db.SiteSchema(n)).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			out = append(out, n)
		}
	}
	return out, nil
}

// privacyView reads the disabled site name without opening it: a small
// pool on its schema, with the register, texts and settings of this site
// (the register holds every kind of the core and of every core plugin,
// switched on or not). Tables the site does not have (a plugin never used
// there) are skipped, as are the shared ones. Nothing on a disabled site
// is visible to anybody, so a copy names no titles there.
func (a *App) privacyView(ctx context.Context, name string, shared map[string]bool) (*App, map[string]bool, error) {
	c := a.Config.Get()
	pool, err := db.OpenSiteInZone(ctx, c.Database.URL, 2, name, func() string { return a.Config.Get().Mail.DigestTimezone })
	if err != nil {
		return nil, nil, err
	}
	v := &App{Config: a.Config, DB: pool, Log: a.Log.With("site", name), Root: a.Root, Site: name, Instance: a.Instance,
		I18n: a.I18n, Privacy: a.Privacy, Kernel: a.Kernel, privacyDisabled: true, privacyFields: a.dataPersonFields()}
	rows, err := pool.Query(ctx, `SELECT relname FROM pg_class WHERE relnamespace = to_regnamespace($1) AND relkind IN ('r', 'p')`, db.SiteSchema(name))
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	have, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	exists := map[string]bool{}
	for _, t := range have {
		exists[t] = true
	}
	skip := map[string]bool{}
	for t := range shared {
		skip[t] = true
	}
	for _, k := range a.Privacy.Kinds() {
		for _, col := range k.Columns {
			column, _ := privacy.SplitColumn(col)
			table, _, _ := strings.Cut(column, ".")
			if !exists[table] && !shared[table] {
				skip[table] = true
			}
		}
	}
	return v, skip, nil
}
