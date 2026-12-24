package plugindb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/db/migrations"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// env is a wiki's shared schema in the test database: the tables of the
// core in a schema of the test's own.
type env struct {
	url    string
	pool   *pgxpool.Pool
	schema string
	box    *secrets.Box
}

func newEnv(t *testing.T) *env {
	t.Helper()
	url := os.Getenv("EWIKI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("EWIKI_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	schema := "plugindb_" + randomHex(t, 6)
	pool, err := db.OpenSchema(ctx, url, 4, schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP SCHEMA `+pgx.Identifier{schema}.Sanitize()+` CASCADE`)
		pool.Close()
	})
	if _, err := db.Migrate(ctx, pool, []db.MigrationSource{{Name: "identity", Files: migrations.Identity}, {Name: "core", Files: migrations.Shared}}); err != nil {
		t.Fatal(err)
	}
	return &env{url: url, pool: pool, schema: schema, box: secrets.Plain()}
}

func randomHex(t *testing.T, n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// account makes the role of a plugin with a fresh id and drops it (with
// its schema) at the end: roles belong to the whole server.
func (e *env) account(t *testing.T, lim Limits) Account {
	t.Helper()
	id := "test.plugindb-" + randomHex(t, 4)
	acct, err := Ensure(context.Background(), e.pool, e.url, e.box, id, lim, Outbound{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.drop(acct.Role) })
	return acct
}

func (e *env) drop(role string) {
	ctx := context.Background()
	r := pgx.Identifier{role}.Sanitize()
	_, _ = e.pool.Exec(ctx, `DROP DATABASE IF EXISTS `+r+` WITH (FORCE)`)
	_, _ = e.pool.Exec(ctx, `DROP OWNED BY `+r)
	_, _ = e.pool.Exec(ctx, `DROP ROLE IF EXISTS `+r)
	if len(role) > 4 && role[:4] == "ewp_" {
		o := pgx.Identifier{outboxRoleName(role)}.Sanitize()
		_, _ = e.pool.Exec(ctx, `DROP OWNED BY `+o)
		_, _ = e.pool.Exec(ctx, `DROP ROLE IF EXISTS `+o)
	}
}

// inDB connects to the plugin's database as the wiki's user.
func (e *env) inDB(t *testing.T, database string) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig(e.url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = database
	c, err := pgx.ConnectConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// serve starts the proxy on a socket of a fresh directory and returns
// the URL a plugin gets.
func (e *env) serve(t *testing.T, acct Account, lim Limits) (string, string) {
	t.Helper()
	dir := t.TempDir()
	lis, err := net.Listen("unix", filepath.Join(dir, ".s.PGSQL.5432"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lis.Close() })
	srv, err := NewServer(e.url, acct, lim, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	token := randomHex(t, 16)
	srv.Serve(lis, token)
	return sdkhost.DatabaseURL(dir, token), dir
}

func connect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func code(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code
	}
	return ""
}

func fastLimits() Limits {
	return Limits{Connections: 3, Query: 400 * time.Millisecond, IdleTx: 400 * time.Millisecond}
}

// TestProxy: the plugin works in its own schema through the proxy and
// reaches nothing else, whatever user or database it names.
func TestProxy(t *testing.T) {
	e := newEnv(t)
	lim := DefaultLimits()
	acct := e.account(t, lim)
	url, _ := e.serve(t, acct, lim)
	ctx := context.Background()

	// the names in the URL are ignored: user and database are the proxy's
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.User, cfg.Database = "postgres", "postgres"
	cfg.RuntimeParams["search_path"] = e.schema + ",public"
	cfg.RuntimeParams["application_name"] = "probe\x01; DROP"
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	var user, database, path, app string
	if err := c.QueryRow(ctx, `SELECT current_user, current_database(), current_setting('search_path'), current_setting('application_name')`).Scan(&user, &database, &path, &app); err != nil {
		t.Fatal(err)
	}
	var wikiDB string
	if err := e.pool.QueryRow(ctx, `SELECT current_database()`).Scan(&wikiDB); err != nil {
		t.Fatal(err)
	}
	// its own role in its own database, never the wiki's (nor the one in
	// the URL)
	if user != acct.Role || database != acct.Role || database == wikiDB || path != acct.Role || app != "plugin "+acct.PluginID+" probe DROP" {
		t.Fatalf("session %q %q %q %q; want role and database %s, not %s", user, database, path, app, acct.Role, wikiDB)
	}

	// temporary files: limited by the role (the test's user is superuser),
	// not to be raised by the plugin
	var temp string
	if err := c.QueryRow(ctx, `SHOW temp_file_limit`).Scan(&temp); err != nil || temp != "1GB" {
		t.Fatalf("temp_file_limit %q %v", temp, err)
	}
	if _, err := c.Exec(ctx, `SET temp_file_limit = -1`); code(err) != "42501" {
		t.Fatalf("raise temp_file_limit: %v", err)
	}
	if !TempLimited(ctx, e.pool, acct.Role) {
		t.Fatal("TempLimited")
	}

	// its own schema: tables, data
	if _, err := c.Exec(ctx, `CREATE TABLE notes (id int PRIMARY KEY, text text); INSERT INTO notes VALUES (1, 'kept')`); err != nil {
		t.Fatal(err)
	}
	var text string
	if err := c.QueryRow(ctx, `SELECT text FROM notes WHERE id = $1`, 1).Scan(&text); err != nil || text != "kept" {
		t.Fatalf("own table: %q %v", text, err)
	}

	// nothing beyond it
	denied := []string{
		`SELECT count(*) FROM ` + pgx.Identifier{e.schema, "sdk_plugin_db"}.Sanitize(), // the wiki's tables, its own password among them
		`SELECT count(*) FROM ` + pgx.Identifier{e.schema, "users"}.Sanitize(),
		`CREATE TABLE public.escape (i int)`,
		`CREATE SCHEMA other`,
		`SET ROLE ` + pgx.Identifier{wikiUser(t, e)}.Sanitize(),
		`SET SESSION AUTHORIZATION ` + pgx.Identifier{wikiUser(t, e)}.Sanitize(),
		`COPY (SELECT 1) TO PROGRAM 'true'`,
		`SELECT pg_read_file('/etc/passwd')`,
		`CREATE EXTENSION IF NOT EXISTS pgcrypto`,
		`ALTER ROLE ` + pgx.Identifier{acct.Role}.Sanitize() + ` CONNECTION LIMIT -1`,
		`ALTER ROLE ` + pgx.Identifier{acct.Role}.Sanitize() + ` CREATEDB`,
		`CREATE ROLE other_role`,
		`SELECT lo_import('/etc/passwd')`,
	}
	for _, q := range denied {
		_, err := c.Exec(ctx, q)
		if err == nil {
			t.Errorf("allowed: %s", q)
			continue
		}
		if code(err) == "" {
			t.Fatalf("%s: connection lost: %v", q, err)
		}
	}

	// another plugin's database is out of reach too
	other := e.account(t, lim)
	if _, err := e.inDB(t, other.Role).Exec(ctx, `CREATE TABLE `+pgx.Identifier{other.Role, "secret"}.Sanitize()+` (i int)`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, `SELECT * FROM `+pgx.Identifier{other.Role, "secret"}.Sanitize()); code(err) == "" {
		t.Fatalf("other plugin's table: %v", err)
	}
	// and no role but its own may connect to a plugin's database
	var may bool
	if err := e.pool.QueryRow(ctx, `SELECT has_database_privilege($1, $2, 'CONNECT')`, other.Role, acct.Role).Scan(&may); err != nil || may {
		t.Fatalf("another plugin's role may connect: %v %v", may, err)
	}

	// what PostgreSQL shares within one database without any rights does
	// not reach the wiki: notifications and advisory locks
	listen, err := e.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer listen.Release()
	if _, err := listen.Exec(ctx, `LISTEN ewiki_events`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, `NOTIFY ewiki_events, 'plugins.restart|'`); err != nil {
		t.Fatal(err)
	}
	wctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	n, err := listen.Conn().WaitForNotification(wctx)
	cancel()
	if err == nil {
		t.Fatalf("the wiki received a notification of the plugin: %+v", n)
	}
	_, _ = listen.Exec(ctx, `UNLISTEN *`)
	if _, err := c.Exec(ctx, `SELECT pg_advisory_lock(424242)`); err != nil {
		t.Fatal(err)
	}
	var got bool
	if err := e.pool.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(424242)`).Scan(&got); err != nil || !got {
		t.Fatalf("the plugin holds an advisory lock of the wiki: %v %v", got, err)
	}

}

func wikiUser(t *testing.T, e *env) string {
	var u string
	if err := e.pool.QueryRow(context.Background(), `SELECT current_user`).Scan(&u); err != nil {
		t.Fatal(err)
	}
	return u
}

// TestProxyRefuses: a wrong token, replication and another protocol
// version get no session.
func TestProxyRefuses(t *testing.T) {
	e := newEnv(t)
	lim := DefaultLimits()
	acct := e.account(t, lim)
	url, dir := e.serve(t, acct, lim)
	ctx := context.Background()

	cfg, _ := pgx.ParseConfig(url)
	cfg.Password = "wrong"
	if _, err := pgx.ConnectConfig(ctx, cfg); code(err) != "28P01" {
		t.Fatalf("wrong token: %v", err)
	}
	cfg, _ = pgx.ParseConfig(url)
	cfg.RuntimeParams["replication"] = "database"
	if _, err := pgx.ConnectConfig(ctx, cfg); code(err) != "42501" {
		t.Fatalf("replication: %v", err)
	}
	cfg, _ = pgx.ParseConfig(url)
	cfg.MinProtocolVersion, cfg.MaxProtocolVersion = "3.2", "3.2"
	if _, err := pgx.ConnectConfig(ctx, cfg); code(err) != "08P01" {
		t.Fatalf("protocol 3.2: %v", err)
	}
	// TLS asked for on the local socket: the proxy answers "N" (no TLS)
	raw, err := net.Dial("unix", filepath.Join(dir, ".s.PGSQL.5432"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Write([]byte{0, 0, 0, 8, 4, 210, 22, 47}); err != nil { // SSLRequest
		t.Fatal(err)
	}
	answer := make([]byte, 1)
	if _, err := raw.Read(answer); err != nil || answer[0] != 'N' {
		t.Fatalf("SSLRequest answered %q %v", answer, err)
	}
}

// TestProxyLimits: a long query is cancelled, a transaction left open
// ends the connection, and no more connections than allowed are open.
// The plugin cannot lift any of these with SET.
func TestProxyLimits(t *testing.T) {
	e := newEnv(t)
	lim := fastLimits()
	acct := e.account(t, lim)
	url, _ := e.serve(t, acct, lim)
	ctx := context.Background()

	c := connect(t, url)
	if _, err := c.Exec(ctx, `SET statement_timeout = 0`); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := c.Exec(ctx, `SELECT pg_sleep(30)`); code(err) != "57014" {
		t.Fatalf("long query: %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("cancelled only after %s", d)
	}
	var one int
	if err := c.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
		t.Fatalf("connection after cancel: %v", err)
	}

	// connections: c and two more are allowed, the fourth is refused
	extra := []*pgx.Conn{connect(t, url), connect(t, url)}
	// refused with the error, after the start was read (with or without
	// a request for encryption first), never just a broken connection
	for i := range 20 {
		u := url
		if i%2 == 1 {
			u = strings.Replace(url, "sslmode=disable", "sslmode=prefer", 1)
		}
		if _, err := pgx.Connect(ctx, u); code(err) != "53300" {
			t.Fatalf("connection over the limit (%d): %v", i, err)
		}
	}
	for _, x := range extra {
		_ = x.Close(ctx)
	}

	// a transaction left open
	if _, err := c.Exec(ctx, `SET idle_in_transaction_session_timeout = 0`); err != nil {
		t.Fatal(err)
	}
	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE half (i int)`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * lim.IdleTx)
	if err := tx.Commit(ctx); err == nil {
		t.Fatal("a transaction open longer than the limit was committed")
	}
	// rolled back by the server; the slots of the closed connections are
	// free again shortly after
	var c2 *pgx.Conn
	for deadline := time.Now().Add(5 * time.Second); ; {
		if c2, err = pgx.Connect(ctx, url); err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close(ctx)
	var exists bool
	if err := c2.QueryRow(ctx, `SELECT to_regclass('half') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("half transaction: exists %v, %v", exists, err)
	}
}

// TestMigrations: applied in order, each once; a broken one leaves
// nothing behind and switches off; changed or unknown applied ones are
// refused.
func TestMigrations(t *testing.T) {
	e := newEnv(t)
	acct := e.account(t, DefaultLimits())
	ctx := context.Background()
	dir := t.TempDir()
	write := func(name, sql string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(sql), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("0001_notes.sql", `CREATE TABLE notes (id int PRIMARY KEY, text text NOT NULL);`)
	write("0002_more.sql", `ALTER TABLE notes ADD COLUMN at timestamptz; INSERT INTO notes (id, text) VALUES (1, 'first');`)
	write("README.txt", "not a migration")
	list, err := ReadMigrations(dir)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := Migrate(ctx, e.url, acct, list, nil)
	if err != nil || len(applied) != 2 {
		t.Fatalf("applied %v, %v", applied, err)
	}
	if applied, err = Migrate(ctx, e.url, acct, list, nil); err != nil || len(applied) != 0 {
		t.Fatalf("second run applied %v, %v", applied, err)
	}
	var n int
	pdb := e.inDB(t, acct.Role)
	if err := pdb.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{acct.Role, "notes"}.Sanitize()).Scan(&n); err != nil || n != 1 {
		t.Fatalf("notes %d %v", n, err)
	}
	var owner string
	if err := pdb.QueryRow(ctx, `SELECT tableowner FROM pg_tables WHERE schemaname = $1 AND tablename = 'notes'`, acct.Role).Scan(&owner); err != nil || owner != acct.Role {
		t.Fatalf("owner %q %v", owner, err)
	}

	// a broken migration: nothing of it stays, the plugin is refused
	write("0003_broken.sql", `CREATE TABLE later (i int); SELECT * FROM missing;`)
	list, _ = ReadMigrations(dir)
	if _, err := Migrate(ctx, e.url, acct, list, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("broken: %v", err)
	}
	var later bool
	if err := pdb.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, acct.Role+".later").Scan(&later); err != nil || later {
		t.Fatalf("broken migration left a table: %v %v", later, err)
	}
	// a migration reaching beyond the schema fails like any other
	write("0003_broken.sql", `CREATE TABLE public.escape (i int);`)
	list, _ = ReadMigrations(dir)
	if _, err := Migrate(ctx, e.url, acct, list, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("beyond the schema: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "0003_broken.sql")); err != nil {
		t.Fatal(err)
	}

	// changed after it was applied
	write("0001_notes.sql", `CREATE TABLE notes (id int PRIMARY KEY);`)
	list, _ = ReadMigrations(dir)
	if _, err := Migrate(ctx, e.url, acct, list, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("changed: %v", err)
	}
	// an older package that lacks an applied migration
	write("0001_notes.sql", `CREATE TABLE notes (id int PRIMARY KEY, text text NOT NULL);`)
	list, _ = ReadMigrations(dir)
	if _, err := Migrate(ctx, e.url, acct, list[:1], nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("older package: %v", err)
	}
	// ... unless a check proved the older package runs with exactly that
	// migration (same version, same sum); any other sum is refused
	if _, err := Migrate(ctx, e.url, acct, list[:1], list[1:2]); err != nil {
		t.Fatalf("older package with the proven migration: %v", err)
	}
	other := list[1]
	other.Sum = strings.Repeat("0", 64)
	if _, err := Migrate(ctx, e.url, acct, list[:1], []Migration{other}); !errors.Is(err, ErrRefused) {
		t.Fatalf("older package with another sum tolerated: %v", err)
	}
	if _, err := Migrate(ctx, e.url, acct, list[:1], []Migration{list[0]}); !errors.Is(err, ErrRefused) {
		t.Fatalf("older package with another migration tolerated: %v", err)
	}

	// names
	for _, name := range []string{"1_x.sql", "0001_X.sql", "0000_zero.sql"} {
		d := t.TempDir()
		if err := os.WriteFile(filepath.Join(d, name), []byte("SELECT 1"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadMigrations(d); !errors.Is(err, ErrRefused) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	d := t.TempDir()
	for _, name := range []string{"0001_a.sql", "0001_b.sql"} {
		if err := os.WriteFile(filepath.Join(d, name), []byte("SELECT 1"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ReadMigrations(d); !errors.Is(err, ErrRefused) {
		t.Errorf("same number accepted: %v", err)
	}
	if list, err := ReadMigrations(filepath.Join(d, "missing")); err != nil || list != nil {
		t.Errorf("no directory: %v %v", list, err)
	}
}

// TestEnsure: the role is made once, kept, made again where it is
// missing, and refused where it is not the wiki's or has more rights.
func TestEnsure(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	lim := DefaultLimits()
	acct := e.account(t, lim)
	again, err := Ensure(ctx, e.pool, e.url, e.box, acct.PluginID, Limits{Connections: 4}, Outbound{})
	if err != nil || again != acct {
		t.Fatalf("second start: %+v %v", again, err)
	}
	var limit int
	if err := e.pool.QueryRow(ctx, `SELECT rolconnlimit FROM pg_roles WHERE rolname = $1`, acct.Role).Scan(&limit); err != nil || limit != 4 {
		t.Fatalf("connection limit %d %v", limit, err)
	}

	// the role lost (a database restored on another server): made again
	// with the stored password; a schema someone else owns is refused
	pdb := e.inDB(t, acct.Role)
	if _, err := pdb.Exec(ctx, `CREATE TABLE `+pgx.Identifier{acct.Role, "kept"}.Sanitize()+` (i int)`); err != nil {
		t.Fatal(err)
	}
	r := pgx.Identifier{acct.Role}.Sanitize()
	if _, err := pdb.Exec(ctx, `REASSIGN OWNED BY `+r+` TO CURRENT_USER; DROP OWNED BY `+r); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `DROP ROLE `+r); err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(ctx, e.pool, e.url, e.box, acct.PluginID, lim, Outbound{}); !errors.Is(err, ErrRefused) {
		t.Fatalf("schema of another owner: %v", err)
	}
	if _, err := pdb.Exec(ctx, `DROP SCHEMA `+r+` CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(ctx, e.pool, e.url, e.box, acct.PluginID, lim, Outbound{}); err != nil {
		t.Fatalf("role made again: %v", err)
	}
	url, _ := e.serve(t, acct, lim)
	_ = connect(t, url)

	// more rights than its schema: refused
	if _, err := e.pool.Exec(ctx, `ALTER ROLE `+r+` CREATEDB`); err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(ctx, e.pool, e.url, e.box, acct.PluginID, lim, Outbound{}); !errors.Is(err, ErrRefused) {
		t.Fatalf("role with CREATEDB: %v", err)
	}
	if _, err := e.pool.Exec(ctx, `ALTER ROLE `+r+` NOCREATEDB; GRANT pg_read_server_files TO `+r); err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(ctx, e.pool, e.url, e.box, acct.PluginID, lim, Outbound{}); !errors.Is(err, ErrRefused) {
		t.Fatalf("role member of another: %v", err)
	}

	// a database where every role may create tables in public (made
	// before PostgreSQL 15): refused, the plugin could reach beyond its
	// schema
	if _, err := e.pool.Exec(ctx, `ALTER ROLE `+r+` NOINHERIT; REVOKE pg_read_server_files FROM `+r); err != nil {
		t.Fatal(err)
	}
	if _, err := pdb.Exec(ctx, `GRANT CREATE ON SCHEMA public TO PUBLIC`); err != nil {
		t.Fatal(err)
	}
	_, err = Ensure(ctx, e.pool, e.url, e.box, acct.PluginID, lim, Outbound{})
	if _, rerr := pdb.Exec(ctx, `REVOKE CREATE ON SCHEMA public FROM PUBLIC`); rerr != nil {
		t.Fatal(rerr)
	}
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("CREATE in public for everyone: %v", err)
	}
	if _, err := Ensure(ctx, e.pool, e.url, e.box, acct.PluginID, lim, Outbound{}); err != nil {
		t.Fatalf("after the fix: %v", err)
	}

	// its database gone after it was made: refused, never made anew empty
	_ = pdb.Close(ctx)
	if _, err := e.pool.Exec(ctx, `DROP DATABASE `+r+` WITH (FORCE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(ctx, e.pool, e.url, e.box, acct.PluginID, lim, Outbound{}); !errors.Is(err, ErrRefused) {
		t.Fatalf("missing database: %v", err)
	}

	// a role of that name the wiki did not make is not taken over
	id := "test.plugindb-" + randomHex(t, 4)
	foreign, err := newRoleName()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.drop(foreign) })
	old := newRoleName
	newRoleName = func() (string, error) { return foreign, nil }
	defer func() { newRoleName = old }()
	// one that could log in, like the wiki's own: still not taken over
	if _, err := e.pool.Exec(ctx, `CREATE ROLE `+pgx.Identifier{foreign}.Sanitize()+` LOGIN`); err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(ctx, e.pool, e.url, e.box, id, lim, Outbound{}); !errors.Is(err, ErrRefused) {
		t.Fatalf("foreign role: %v", err)
	}
	var rows int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM sdk_plugin_db WHERE plugin_id = $1`, id).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("row of a refused plugin: %d %v", rows, err)
	}

	// nor a database of that name
	foreignDB, err := newRoleName()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.drop(foreignDB) })
	newRoleName = func() (string, error) { return foreignDB, nil }
	if _, err := e.pool.Exec(ctx, `CREATE DATABASE `+pgx.Identifier{foreignDB}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(ctx, e.pool, e.url, e.box, "test.plugindb-"+randomHex(t, 4), lim, Outbound{}); !errors.Is(err, ErrRefused) {
		t.Fatalf("foreign database: %v", err)
	}
}

// TestEnsureWithCreateRole: a wiki user that is not superuser but has
// CREATEROLE and CREATEDB sets up a plugin (PostgreSQL 16 and newer).
func TestEnsureWithCreateRole(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	creator := "ewtest_creator_" + randomHex(t, 4)
	password := randomHex(t, 16)
	var database string
	if err := e.pool.QueryRow(ctx, `SELECT current_database()`).Scan(&database); err != nil {
		t.Fatal(err)
	}
	c := pgx.Identifier{creator}.Sanitize()
	if _, err := e.pool.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s LOGIN CREATEROLE CREATEDB PASSWORD '%s'`, c, password)); err != nil {
		t.Fatal(err)
	}
	var made []string
	t.Cleanup(func() {
		for _, r := range made {
			e.drop(r)
		}
		e.drop(creator)
	})
	s := pgx.Identifier{e.schema}.Sanitize()
	_ = database
	if _, err := e.pool.Exec(ctx, `GRANT USAGE ON SCHEMA `+s+` TO `+c+`; GRANT SELECT, INSERT, UPDATE, DELETE ON `+s+`.sdk_plugin_db TO `+c); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(e.url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.User, cfg.ConnConfig.Password = creator, password
	cfg.ConnConfig.RuntimeParams["search_path"] = e.schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	acct, err := Ensure(ctx, pool, e.url, e.box, "test.plugindb-"+randomHex(t, 4), DefaultLimits(), Outbound{})
	if acct.Role != "" {
		made = append(made, acct.Role)
	}
	if err != nil {
		t.Fatal(err)
	}
	url, _ := e.serve(t, acct, DefaultLimits())
	conn := connect(t, url)
	if _, err := conn.Exec(ctx, `CREATE TABLE t (i int)`); err != nil {
		t.Fatal(err)
	}
	// the creator may set the role, but does not take on its rights
	var inherits bool
	if err := pool.QueryRow(ctx, `SELECT pg_has_role($1, 'USAGE')`, acct.Role).Scan(&inherits); err != nil || inherits {
		t.Fatalf("creator inherits the plugin's rights: %v %v", inherits, err)
	}
	// such a creator also backs up and deletes the database (plan P5d,
	// part 3b): it acts as the plugin's roles for the backup
	conn.Close(ctx)
	u, err := neturl.Parse(e.url)
	if err != nil {
		t.Fatal(err)
	}
	u.User = neturl.UserPassword(creator, password)
	files, err := Dump(ctx, pool, u.String(), acct.PluginID, filepath.Join(t.TempDir(), "backup"))
	switch {
	case errors.Is(err, ErrNoPgDump):
	case err != nil || len(files) != 2:
		t.Fatalf("backup by the creator: %v %v", files, err)
	}
	// a session of the plugin still open when the creator deletes (as a
	// backup by pg_dump a moment before): the creator may not end it, so
	// the drop waits until it is gone
	late := connect(t, url)
	waiting := make(chan struct{})
	onDropWait = func() { close(waiting) }
	t.Cleanup(func() { onDropWait = func() {} })
	dropped := make(chan error, 1)
	go func() { dropped <- Drop(ctx, pool, acct.PluginID) }()
	select {
	case <-waiting:
		late.Close(ctx)
	case err := <-dropped:
		t.Fatalf("the drop did not wait for the open session: %v", err)
	}
	if err := <-dropped; err != nil {
		t.Fatalf("deleting by the creator: %v", err)
	}
	var left int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname IN ($1, $2)`, acct.Role, outboxRoleName(acct.Role)).Scan(&left); err != nil || left != 0 {
		t.Fatalf("roles left: %d %v", left, err)
	}
}

func TestScramVerifier(t *testing.T) {
	v, err := scramVerifier("secret")
	if err != nil || !verifierRe.MatchString(v) || strings.Contains(v, "secret") {
		t.Fatalf("verifier %q %v", v, err)
	}
	a, _ := newRoleName()
	b, _ := newRoleName()
	if a == b || !roleRe.MatchString(a) {
		t.Fatalf("role names %q %q", a, b)
	}
}
