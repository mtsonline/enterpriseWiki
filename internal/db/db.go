// Package db provides the PostgreSQL connection pool and the migration runner
// used by the core and by plugins.
package db

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SharedSchema holds the tables used by all sites (users, groups, roles,
// sessions, sites).
const SharedSchema = "public"

var siteNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)

// ValidSiteName reports whether name can be used as a site name.
func ValidSiteName(name string) bool { return siteNameRe.MatchString(name) }

// SiteSchema returns the schema of a site.
func SiteSchema(site string) string { return "site_" + site }

// Open creates a connection pool for the shared schema and verifies
// connectivity.
func Open(ctx context.Context, url string, maxConns int) (*pgxpool.Pool, error) {
	return OpenSchema(ctx, url, maxConns, "")
}

// OpenSite creates a connection pool for a site: its schema comes first in
// the search path, the shared schema second. The schema is created if needed.
func OpenSite(ctx context.Context, url string, maxConns int, site string) (*pgxpool.Pool, error) {
	if !ValidSiteName(site) {
		return nil, fmt.Errorf("invalid site name %q", site)
	}
	return OpenSchema(ctx, url, maxConns, SiteSchema(site))
}

// OpenSiteInZone is OpenSite with the time zone of the wiki: zone gives its
// IANA name for each new connection (empty: the time zone of the server).
func OpenSiteInZone(ctx context.Context, url string, maxConns int, site string, zone func() string) (*pgxpool.Pool, error) {
	if !ValidSiteName(site) {
		return nil, fmt.Errorf("invalid site name %q", site)
	}
	return openSchema(ctx, url, maxConns, SiteSchema(site), zone)
}

// OpenSchema creates a connection pool whose search path starts with schema
// (empty: shared schema only).
func OpenSchema(ctx context.Context, url string, maxConns int, schema string) (*pgxpool.Pool, error) {
	return openSchema(ctx, url, maxConns, schema, nil)
}

func openSchema(ctx context.Context, url string, maxConns int, schema string, zone func() string) (*pgxpool.Pool, error) {
	if url == "" {
		return nil, errors.New("database url is empty (set database.url or EWIKI_DATABASE_URL)")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	if maxConns > 0 {
		cfg.MaxConns = int32(min(maxConns, 10000)) // #nosec G115 -- bounded
	}
	cfg.MaxConnIdleTime = 5 * time.Minute
	// safety net: a transaction that waits on the application for a minute
	// is ended by the server, so a pool can never stay blocked (S-01)
	if _, ok := cfg.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"]; !ok {
		cfg.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] = "60000"
	}
	// the database counts days in the time zone of the wiki (current_date,
	// casts to date): a deputy from today, a due date or a period ends on the
	// same day as everything the wiki shows, also when the database runs in
	// another time zone (often UTC); a time zone in the URL wins. A change of
	// the time zone reaches new connections (the pool renews them).
	if !hasParam(cfg.ConnConfig.RuntimeParams, "timezone") {
		cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
			name := ""
			if zone != nil {
				name = zone()
			}
			if name == "" {
				name = LocalZone()
			}
			if name != "" {
				// a name the database does not know keeps its own time zone (a
				// failed statement outside a transaction leaves the connection usable)
				_, _ = c.Exec(ctx, `SELECT set_config('TimeZone', $1, false)`, name)
			}
			return nil
		}
	}
	if schema != "" {
		cfg.ConnConfig.RuntimeParams["search_path"] = schema + ", " + SharedSchema
	} else {
		cfg.ConnConfig.RuntimeParams["search_path"] = SharedSchema
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(cctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect database: %w", err)
	}
	if schema != "" {
		if _, err := pool.Exec(cctx, `CREATE SCHEMA IF NOT EXISTS `+pgx.Identifier{schema}.Sanitize()); err != nil {
			pool.Close()
			return nil, fmt.Errorf("create schema %s: %w", schema, err)
		}
	}
	return pool, nil
}

// DropSite removes the schema of a site with all its data.
func DropSite(ctx context.Context, pool *pgxpool.Pool, site string) error {
	if !ValidSiteName(site) {
		return fmt.Errorf("invalid site name %q", site)
	}
	stmt := `DROP SCHEMA IF EXISTS ` + pgx.Identifier{SiteSchema(site)}.Sanitize() + ` CASCADE`
	// With shared accounts the tables of the site have foreign keys to the
	// shared tables (users, groups …). Dropping them needs a lock on those
	// tables. Waiting for it in the lock queue would hold up every further
	// write to them (sign-ins and sessions of all sites) for as long as any
	// transaction keeps them busy. So each attempt waits only briefly, then
	// gives way and tries again.
	deadline := time.Now().Add(dropSiteTimeout)
	wait := 100 * time.Millisecond
	for {
		err := Tx(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '`+dropLockTimeout+`'`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, stmt)
			return err
		})
		var pe *pgconn.PgError
		if err == nil || !errors.As(err, &pe) || pe.Code != "55P03" { // lock_not_available
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the site %s is still in use; try again later: %w", site, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, 2*time.Second)
	}
}

// dropLockTimeout is how long one attempt of DropSite waits for its locks;
// dropSiteTimeout is how long DropSite tries in all.
const (
	dropLockTimeout = "200ms"
	dropSiteTimeout = 2 * time.Minute
)

// Schema returns the first schema of the connection's search path.
func Schema(ctx context.Context, q Querier) (string, error) {
	var s string
	err := q.QueryRow(ctx, `SELECT current_schema()`).Scan(&s)
	return s, err
}

// ResetForTests drops the shared schema and all site schemas (tests only).
func ResetForTests(ctx context.Context, q Querier) error {
	rows, err := q.Query(ctx, `SELECT nspname FROM pg_namespace WHERE nspname LIKE 'site\_%'`)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		names = append(names, n)
	}
	rows.Close()
	for _, n := range names {
		if err := execTryAgain(ctx, q, `DROP SCHEMA `+pgx.Identifier{n}.Sanitize()+` CASCADE`); err != nil {
			return err
		}
	}
	// the databases and roles of SDK plugins belong to the whole server:
	// dropped with the wiki's record of them, so test runs leave none behind
	var plugins bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('public.sdk_plugin_db') IS NOT NULL`).Scan(&plugins); err != nil {
		return err
	}
	if plugins {
		if err := dropPluginRoles(ctx, q); err != nil {
			return err
		}
	}
	return execTryAgain(ctx, q, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`)
}

// execTryAgain runs sql and runs it again when PostgreSQL chose it as the
// victim of a deadlock (tests only): the wiki of a test may still finish
// background work on these tables while they are dropped.
func execTryAgain(ctx context.Context, q Querier, sql string) error {
	var err error
	for range 5 {
		if _, err = q.Exec(ctx, sql); !IsConflict(err) {
			return err
		}
	}
	return err
}

// dropPluginRoles drops the database and role of every SDK plugin the
// wiki's database knows (tests only).
func dropPluginRoles(ctx context.Context, q Querier) error {
	rows, err := q.Query(ctx, `SELECT role_name FROM public.sdk_plugin_db`)
	if err != nil {
		return err
	}
	roles, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, r := range roles {
		id := pgx.Identifier{r}.Sanitize()
		if _, err := q.Exec(ctx, `DROP DATABASE IF EXISTS `+id+` WITH (FORCE)`); err != nil {
			return err
		}
		var exists bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, r).Scan(&exists); err != nil {
			return err
		}
		if exists {
			if _, err := q.Exec(ctx, `DROP OWNED BY `+id+`; DROP ROLE `+id); err != nil {
				return err
			}
		}
		// the role that owns the plugin's outbox
		o := "ewo_" + strings.TrimPrefix(r, "ewp_")
		if _, err := q.Exec(ctx, `DROP ROLE IF EXISTS `+pgx.Identifier{o}.Sanitize()); err != nil {
			return err
		}
	}
	return nil
}

// Querier is implemented by *pgxpool.Pool, *pgx.Conn and pgx.Tx.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Tx runs fn inside a transaction; it commits on nil error and rolls back otherwise.
func Tx(ctx context.Context, pool *pgxpool.Pool, fn func(tx pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after commit
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// txTries is how often TxRetry runs a transaction PostgreSQL broke off.
const txTries = 5

// TxRetry is Tx for work that may run into another transaction the other
// way round (such as a TRUNCATE of many tables while jobs write): when
// PostgreSQL breaks the transaction off to resolve a deadlock or a
// serialization conflict, nothing of it was kept and the other side went
// on, so it runs again, a few times, after short waits. fn must be safe to
// run again.
func TxRetry(ctx context.Context, pool *pgxpool.Pool, fn func(tx pgx.Tx) error) error {
	wait := 50 * time.Millisecond
	for try := 1; ; try++ {
		err := Tx(ctx, pool, fn)
		if err == nil || !IsConflict(err) || try == txTries {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait *= 2
	}
}

// IsConflict reports whether PostgreSQL broke a transaction off because of
// a deadlock (40P01) or a serialization conflict (40001).
func IsConflict(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "40P01" || pe.Code == "40001")
}

// IsUniqueViolation reports whether err is a unique constraint violation.
func IsUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// IsForeignKeyViolation reports whether err is a foreign key violation.
func IsForeignKeyViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23503"
}

// MigrationSource is a named set of migrations (core or a plugin).
// Files must be named NNNN_description.sql and are applied in order, each in
// its own transaction. Applied migrations are never re-run or modified.
type MigrationSource struct {
	Name  string
	Files fs.FS
}

var migName = regexp.MustCompile(`^(\d{4,})_[a-z0-9_]+\.sql$`)

const migrationLock = 7300417 // arbitrary advisory lock id

// Migrate applies all pending migrations of the given sources.
func Migrate(ctx context.Context, pool *pgxpool.Pool, sources []MigrationSource) ([]string, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLock); err != nil {
		return nil, err
	}
	defer func() { _, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migrationLock) }() // also released with the connection
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		source text NOT NULL,
		version int NOT NULL,
		name text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (source, version))`); err != nil {
		return nil, err
	}
	// the content of every applied file (see SchemaDriftError)
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_files (
		source text NOT NULL,
		version int NOT NULL,
		sha256 text NOT NULL,
		PRIMARY KEY (source, version))`); err != nil {
		return nil, err
	}
	var applied []string
	changed := false // an applied file differs from the one applied (or is unknown)
	type fileSum struct {
		src string
		v   int
		sum string
	}
	var sums []fileSum
	for _, src := range sources {
		if src.Files == nil {
			continue
		}
		entries, err := fs.ReadDir(src.Files, ".")
		if err != nil {
			return applied, fmt.Errorf("migrations %s: %w", src.Name, err)
		}
		type mig struct {
			v    int
			name string
		}
		var migs []mig
		for _, e := range entries {
			m := migName.FindStringSubmatch(e.Name())
			if e.IsDir() || m == nil {
				continue
			}
			v, _ := strconv.Atoi(m[1])
			migs = append(migs, mig{v, e.Name()})
		}
		sort.Slice(migs, func(i, j int) bool { return migs[i].v < migs[j].v })
		for _, m := range migs {
			var exists bool
			if err := conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE source=$1 AND version=$2)`, src.Name, m.v).Scan(&exists); err != nil {
				return applied, err
			}
			sqlb, err := fs.ReadFile(src.Files, path.Clean(m.name))
			if err != nil {
				return applied, err
			}
			h := sha256.Sum256(sqlb)
			sum := hex.EncodeToString(h[:])
			sums = append(sums, fileSum{src.Name, m.v, sum})
			if exists {
				var was string
				err := conn.QueryRow(ctx, `SELECT sha256 FROM schema_files WHERE source=$1 AND version=$2`, src.Name, m.v).Scan(&was)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return applied, err
				}
				if was != sum {
					changed = true
				}
				continue
			}
			tx, err := conn.Begin(ctx)
			if err != nil {
				return applied, err
			}
			if _, err := tx.Exec(ctx, string(sqlb)); err != nil {
				_ = tx.Rollback(ctx)
				return applied, fmt.Errorf("migration %s/%s: %w", src.Name, m.name, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations(source, version, name) VALUES ($1,$2,$3)`, src.Name, m.v, m.name); err != nil {
				_ = tx.Rollback(ctx)
				return applied, err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO schema_files(source, version, sha256) VALUES ($1,$2,$3)
				ON CONFLICT (source, version) DO UPDATE SET sha256=EXCLUDED.sha256`, src.Name, m.v, sum); err != nil {
				_ = tx.Rollback(ctx)
				return applied, err
			}
			if err := tx.Commit(ctx); err != nil {
				return applied, err
			}
			applied = append(applied, src.Name+"/"+m.name)
		}
	}
	if changed {
		// Before the first release new tables and columns go into the 0001
		// files, without migrations for older states. A database of an older
		// development state then lacks them and the wiki fails at random
		// places (a 500 on reset, the demo cannot be created). Compare the
		// schema with what the files create, and refuse to start on a
		// difference instead of running on a broken schema.
		diff, err := schemaDiff(ctx, conn, sources)
		if err != nil {
			return applied, fmt.Errorf("check the database schema: %w", err)
		}
		if len(diff) > 0 {
			return applied, &SchemaDriftError{Missing: diff}
		}
	}
	for _, f := range sums {
		if _, err := conn.Exec(ctx, `INSERT INTO schema_files(source, version, sha256) VALUES ($1,$2,$3)
			ON CONFLICT (source, version) DO UPDATE SET sha256=EXCLUDED.sha256`, f.src, f.v, f.sum); err != nil {
			return applied, err
		}
	}
	return applied, nil
}

// SchemaDriftError: the database lacks tables or columns that the
// migration files of this version create (a database of an older
// development state; before the first release there are no migrations).
type SchemaDriftError struct {
	Missing []string
}

func (e *SchemaDriftError) Error() string {
	shown := e.Missing
	if len(shown) > 20 {
		shown = append(append([]string{}, shown[:20]...), fmt.Sprintf("… %d more", len(e.Missing)-20))
	}
	return "the database was created by an older development version of the wiki and lacks: " + strings.Join(shown, ", ") +
		". Before the first release there are no migrations for older states: create a new database " +
		"(see docs/en/admin/operations.md, \"Database of an older development version\"). Refusing to start."
}

// schemaDiff builds the schema of the migration files in a temporary
// schema (inside a transaction that is rolled back) and lists the tables
// and columns the live schema lacks.
func schemaDiff(ctx context.Context, conn *pgxpool.Conn, sources []MigrationSource) ([]string, error) {
	var live string
	if err := conn.QueryRow(ctx, `SELECT current_schema()`).Scan(&live); err != nil {
		return nil, err
	}
	var searchPath string
	if err := conn.QueryRow(ctx, `SHOW search_path`).Scan(&searchPath); err != nil {
		return nil, err
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	tmp := "ewiki_check_" + hex.EncodeToString(b)
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }() // nothing of the check stays
	if _, err := tx.Exec(ctx, `CREATE SCHEMA `+pgx.Identifier{tmp}.Sanitize()); err != nil {
		return nil, err
	}
	// the temporary schema first; the rest of the path for extensions and,
	// on sites, the shared tables
	if _, err := tx.Exec(ctx, `SELECT set_config('search_path', $1, true)`, pgx.Identifier{tmp}.Sanitize()+", "+searchPath); err != nil {
		return nil, err
	}
	for _, src := range sources {
		if src.Files == nil {
			continue
		}
		entries, err := fs.ReadDir(src.Files, ".")
		if err != nil {
			return nil, err
		}
		var names []string
		for _, e := range entries {
			if !e.IsDir() && migName.MatchString(e.Name()) {
				names = append(names, e.Name())
			}
		}
		sort.Slice(names, func(i, j int) bool {
			a, _ := strconv.Atoi(migName.FindStringSubmatch(names[i])[1])
			b, _ := strconv.Atoi(migName.FindStringSubmatch(names[j])[1])
			return a < b
		})
		for _, n := range names {
			sqlb, err := fs.ReadFile(src.Files, path.Clean(n))
			if err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, string(sqlb)); err != nil {
				return nil, fmt.Errorf("%s/%s in a temporary schema: %w", src.Name, n, err)
			}
		}
	}
	rows, err := tx.Query(ctx, `SELECT t.table_name, t.column_name
		FROM information_schema.columns t
		WHERE t.table_schema = $1
		  AND NOT EXISTS (SELECT 1 FROM information_schema.columns l
		                  WHERE l.table_schema = $2 AND l.table_name = t.table_name AND l.column_name = t.column_name)
		ORDER BY 1, 2`, tmp, live)
	if err != nil {
		return nil, err
	}
	type col struct{ table, column string }
	cols, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (col, error) {
		var c col
		return c, r.Scan(&c.table, &c.column)
	})
	if err != nil {
		return nil, err
	}
	trows, err := tx.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema=$1`, live)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(trows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	liveTables := map[string]bool{}
	for _, n := range names {
		liveTables[n] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, c := range cols {
		if !liveTables[c.table] {
			if !seen[c.table] {
				seen[c.table] = true
				out = append(out, "table "+c.table)
			}
			continue
		}
		out = append(out, "column "+c.table+"."+c.column)
	}
	return out, nil
}

// CountActiveAccounts counts the enabled accounts of the whole instance: the
// shared accounts plus the own accounts of sites with separate accounts.
func CountActiveAccounts(ctx context.Context, q Querier) (int, error) {
	rows, err := q.Query(ctx, `SELECT n.nspname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relname = 'users' AND c.relkind = 'r' AND (n.nspname = 'public' OR n.nspname LIKE 'site\_%')`)
	if err != nil {
		return 0, err
	}
	var schemas []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return 0, err
		}
		schemas = append(schemas, s)
	}
	rows.Close()
	total := 0
	for _, s := range schemas {
		var n int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{s, "users"}.Sanitize()+` WHERE NOT disabled AND NOT demo_visitor AND provider NOT IN ('demo', 'invite')`).Scan(&n); err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

// LocalZone is the IANA name of the time zone the server runs in, as Go
// determines it: TZ (empty means UTC), otherwise the link /etc/localtime.
// Empty when it has no such name; the database then keeps its own.
func LocalZone() string {
	if tz, ok := os.LookupEnv("TZ"); ok {
		tz = strings.TrimPrefix(tz, ":")
		if tz == "" {
			return "UTC"
		}
		if filepath.IsAbs(tz) {
			return zoneOfPath(tz)
		}
		if _, err := time.LoadLocation(tz); err != nil {
			return ""
		}
		return tz
	}
	if p, err := os.Readlink("/etc/localtime"); err == nil {
		return zoneOfPath(p)
	}
	return ""
}

// zoneOfPath gives the zone name of a file of the zone database
// (…/zoneinfo/Europe/Vienna → Europe/Vienna).
func zoneOfPath(p string) string {
	_, name, ok := strings.Cut(filepath.ToSlash(p), "zoneinfo/")
	if !ok {
		return ""
	}
	if _, err := time.LoadLocation(name); err != nil {
		return ""
	}
	return name
}

// hasParam reports whether the run-time parameters set name (any case).
func hasParam(params map[string]string, name string) bool {
	for k := range params {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}
