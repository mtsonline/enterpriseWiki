package plugindb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Limits of a package's migrations.
const (
	maxMigrations    = 1000
	maxMigrationSize = 1 << 20
)

// migrationRe is the name of a migration: four digits, a name, .sql.
var migrationRe = regexp.MustCompile(`^([0-9]{4})_[a-z0-9_]{1,80}\.sql$`)

// Migration is one SQL file of a plugin's package.
type Migration struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	SQL     string `json:"-"`
	Sum     string `json:"sum"` // SHA-256 of the file, hex
}

// ReadMigrations reads the migrations of a package's directory (none if
// it does not exist). Every .sql file must have the form NNNN_name.sql;
// each number appears once.
func ReadMigrations(dir string) ([]Migration, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Migration
	seen := map[int]string{}
	for _, e := range entries {
		name := e.Name()
		if filepath.Ext(name) != ".sql" {
			continue
		}
		m := migrationRe.FindStringSubmatch(name)
		if m == nil || !e.Type().IsRegular() {
			return nil, fmt.Errorf("%w: migration %s: a regular file named NNNN_name.sql (lower case letters, digits, _)", ErrRefused, name)
		}
		v, _ := strconv.Atoi(m[1])
		if v == 0 {
			return nil, fmt.Errorf("%w: migration %s: numbers start at 0001", ErrRefused, name)
		}
		if other, ok := seen[v]; ok {
			return nil, fmt.Errorf("%w: migrations %s and %s have the same number", ErrRefused, other, name)
		}
		seen[v] = name
		if len(seen) > maxMigrations {
			return nil, fmt.Errorf("%w: more than %d migrations", ErrRefused, maxMigrations)
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		if info.Size() > maxMigrationSize {
			return nil, fmt.Errorf("%w: migration %s is larger than %d bytes", ErrRefused, name, maxMigrationSize)
		}
		b, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- a file of the plugin's package, named by the pattern above
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(b)
		out = append(out, Migration{Version: v, Name: name, SQL: string(b), Sum: hex.EncodeToString(sum[:])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// Migrate runs the migrations not yet applied, in order, each in a
// transaction of its own, with the plugin's role: they reach only its own
// schema. Forward only: a schema that knows a migration the package does
// not have (an older version of the plugin), or one whose file changed
// since, is refused. The only exception are the migrations of tolerate
// (same version and same sum): those a check proved the older version runs
// with (plan P5e, going back after migrations). It returns the names
// applied.
func Migrate(ctx context.Context, wikiURL string, acct Account, list, tolerate []Migration) ([]string, error) {
	cfg, err := pgx.ParseConfig(wikiURL)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	asPlugin(&cfg.Config, acct)
	cfg.RuntimeParams["application_name"] = "ewiki migrations of plugin " + acct.PluginID
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.Background())

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS ewiki_migrations (
		version    integer PRIMARY KEY,
		name       text NOT NULL,
		sum        text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return nil, fmt.Errorf("%w: table of migrations: %v", ErrRefused, err)
	}
	var applied []string
	for _, m := range list {
		done, err := migrateOne(ctx, conn, m)
		if err != nil {
			return applied, err
		}
		if done {
			applied = append(applied, m.Name)
		}
	}
	// a migration in the schema the package does not have
	known := map[int]bool{}
	for _, m := range list {
		known[m.Version] = true
	}
	tolerated := map[int]string{}
	for _, m := range tolerate {
		tolerated[m.Version] = m.Sum
	}
	rows, err := conn.Query(ctx, `SELECT version, name, sum FROM ewiki_migrations ORDER BY version`)
	if err != nil {
		return applied, err
	}
	type rec struct {
		v         int
		name, sum string
	}
	var all []rec
	for rows.Next() {
		var r rec
		if err := rows.Scan(&r.v, &r.name, &r.sum); err != nil {
			rows.Close()
			return applied, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return applied, err
	}
	for _, r := range all {
		if sum, ok := tolerated[r.v]; !known[r.v] && (!ok || sum != r.sum) {
			return applied, fmt.Errorf("%w: the plugin's schema has the migration %s, which this version of the plugin does not have (an older version cannot work with newer data)", ErrRefused, r.name)
		}
	}
	return applied, nil
}

// migrateOne applies m unless it is applied already; a lock keeps two
// nodes from running it at the same time.
func migrateOne(ctx context.Context, conn *pgx.Conn, m Migration) (bool, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('ewiki.plugindb.migrate:' || current_user, 0))`); err != nil {
		return false, err
	}
	var sum string
	err = tx.QueryRow(ctx, `SELECT sum FROM ewiki_migrations WHERE version = $1`, m.Version).Scan(&sum)
	switch {
	case err == nil:
		if sum != m.Sum {
			return false, fmt.Errorf("%w: the migration %s was changed after it was applied; a migration is never changed, a new one follows", ErrRefused, m.Name)
		}
		return false, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return false, err
	}
	// the file as one simple query: it may hold several statements
	if _, err := tx.Conn().PgConn().Exec(ctx, m.SQL).ReadAll(); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) {
			return false, fmt.Errorf("%w: migration %s: %s (%s)", ErrRefused, m.Name, pg.Message, pg.Code)
		}
		return false, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ewiki_migrations (version, name, sum) VALUES ($1, $2, $3)`, m.Version, m.Name, m.Sum); err != nil {
		return false, fmt.Errorf("%w: migration %s: %v", ErrRefused, m.Name, err)
	}
	return true, tx.Commit(ctx)
}
