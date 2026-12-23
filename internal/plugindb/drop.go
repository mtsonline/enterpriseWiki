package plugindb

// Deleting the database of a removed plugin (plan P5d, part 3b). Before
// the database goes, the wiki writes a backup of it (decision of the
// project owner, 09.12.2026) with pg_dump, each schema read as the role
// that owns it.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNoPgDump: pg_dump is not installed where the wiki runs, so it cannot
// write the backup itself.
var ErrNoPgDump = errors.New("pg_dump is not installed on this server")

// Dump writes a backup of the plugin's database: base+".dump" with the
// plugin's own schema, taken as the plugin's role, and base+".outbox.dump"
// with its outbox (entries not taken over yet), taken as the role that
// owns it (pg_dump, custom format, readable only by the wiki's user). Each
// role reads only its part; the wiki may act as both (provision.go). The
// wiki's password goes to pg_dump through the environment, never on the
// command line, which other users of the server can see. It returns the
// files written.
func Dump(ctx context.Context, pool *pgxpool.Pool, wikiURL, pluginID, base string) ([]string, error) {
	pgDump, err := exec.LookPath("pg_dump")
	if err != nil {
		return nil, ErrNoPgDump
	}
	var role string
	err = pool.QueryRow(ctx, `SELECT role_name FROM sdk_plugin_db WHERE plugin_id = $1`, pluginID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoDatabase
	}
	if err != nil {
		return nil, err
	}
	if !roleRe.MatchString(role) {
		return nil, fmt.Errorf("%w: unexpected role name %q", ErrRefused, role)
	}
	u, err := url.Parse(wikiURL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return nil, errors.New("the backup needs database.url as a postgres:// URL")
	}
	env := withoutPG(os.Environ())
	if u.User != nil {
		if pw, ok := u.User.Password(); ok {
			env = append(env, "PGPASSWORD="+pw)
		}
		u.User = url.User(u.User.Username())
	}
	u.Path = "/" + role
	var files []string
	for _, part := range []struct{ file, role, schema string }{
		{base + ".dump", role, role},
		{base + ".outbox.dump", outboxRoleName(role), "ewiki_outbox"},
	} {
		if err := pgDumpTo(ctx, pgDump, env, u.String(), part.role, part.schema, part.file); err != nil {
			for _, f := range files {
				_ = os.Remove(f)
			}
			return nil, err
		}
		files = append(files, part.file)
	}
	return files, nil
}

// pgDumpTo dumps one schema as role into file (first into file.part, so
// a cut-off dump never looks complete).
func pgDumpTo(ctx context.Context, pgDump string, env []string, dbURL, role, schema, file string) error {
	tmp := filepath.Clean(file) + ".part"
	// #nosec G204 -- pg_dump found on the PATH; the arguments are fixed
	// but the URL without password (the wiki's server, the plugin's
	// database), names checked by roleRe and a file below the storage
	cmd := exec.CommandContext(ctx, pgDump, "--format=custom", "--no-password", "--role", role, "--schema", schema,
		"--file", tmp, "--dbname", dbURL)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("pg_dump of %s: %v: %s", schema, err, strings.TrimSpace(string(out)))
	}
	if st, err := os.Stat(tmp); err != nil || st.Size() == 0 {
		_ = os.Remove(tmp)
		return fmt.Errorf("pg_dump wrote no backup of %s", schema)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, filepath.Clean(file))
}

// withoutPG leaves out the PG* variables of the wiki's environment, so
// none of them changes where pg_dump connects or as whom.
func withoutPG(env []string) []string {
	out := env[:0:0]
	for _, e := range env {
		if !strings.HasPrefix(e, "PG") {
			out = append(out, e)
		}
	}
	return out
}

// Drop deletes the plugin's database, its roles (the plugin's and the one
// owning its outbox) and its record. Without a record there is nothing to
// delete. The caller has made sure the plugin runs nowhere.
func Drop(ctx context.Context, pool *pgxpool.Pool, pluginID string) error {
	var role string
	err := pool.QueryRow(ctx, `SELECT role_name FROM sdk_plugin_db WHERE plugin_id = $1`, pluginID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !roleRe.MatchString(role) {
		return fmt.Errorf("%w: unexpected role name %q", ErrRefused, role)
	}
	name := pgx.Identifier{role}.Sanitize()
	outbox := pgx.Identifier{outboxRoleName(role)}.Sanitize()
	// DROP DATABASE runs outside a transaction; the record goes last, so a
	// cut-off attempt is simply repeated
	if err := dropDatabase(ctx, pool, role); err != nil {
		return err
	}
	for _, stmt := range []string{
		`DROP ROLE IF EXISTS ` + outbox,
		`DROP ROLE IF EXISTS ` + name,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	_, err = pool.Exec(ctx, `DELETE FROM sdk_plugin_db WHERE plugin_id = $1`, pluginID)
	return err
}

// dropWait bounds how long dropDatabase waits for sessions that are ending.
const dropWait = 10 * time.Second

// onDropWait is called when dropDatabase begins to wait (tests).
var onDropWait = func() {}

// dropDatabase deletes the plugin's database (named as its role). FORCE
// ends the sessions still connected; a creator role without superuser
// rights may only end sessions of roles it belongs to, and it does not
// belong to the plugin's role. A session that is just ending (a backup by
// pg_dump a moment before) then refuses the drop: the drop waits until
// the database has no session left, at most dropWait, and tries again.
func dropDatabase(ctx context.Context, pool *pgxpool.Pool, db string) error {
	stmt := `DROP DATABASE IF EXISTS ` + pgx.Identifier{db}.Sanitize() + ` WITH (FORCE)`
	_, err := pool.Exec(ctx, stmt)
	var pgErr *pgconn.PgError
	if err == nil || !errors.As(err, &pgErr) || pgErr.Code != "42501" { // insufficient_privilege
		return err
	}
	onDropWait()
	wait, cancel := context.WithTimeout(ctx, dropWait)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		var n int
		if err := pool.QueryRow(wait, `SELECT count(*) FROM pg_stat_activity WHERE datname = $1`, db).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			break
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("the plugin's database still has %d sessions: %w", n, wait.Err())
		case <-tick.C:
		}
	}
	_, err = pool.Exec(ctx, stmt)
	return err
}
