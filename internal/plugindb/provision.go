package plugindb

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// ErrRefused marks a state the wiki will not work with until an
// administrator acts (missing rights, a role or schema it did not make,
// a migration that fails): the plugin is switched off instead of being
// started again and again.
var ErrRefused = errors.New("refused")

func init() {
	secrets.Register(secrets.Column{Table: "sdk_plugin_db", Key: "plugin_id", Value: "password", Text: true, Purpose: "keys.purpose.plugin_db"})
}

// aad binds a sealed password to its row.
func aad(pluginID string) string { return secrets.AAD("sdk_plugin_db", pluginID) }

// Ensure makes the plugin's database, role and schema (all of the same
// name) if they do not exist yet and checks them on every start: the role
// may log in, connect to its own database and owns its schema there,
// nothing more. A database of its own keeps the plugin away from what
// PostgreSQL shares within a database without any rights: notifications
// (LISTEN/NOTIFY) and advisory locks of the wiki. The wiki's database user
// needs CREATEROLE and CREATEDB for this (or is the superuser of its
// database server). pool is a pool of the wiki's shared schema; wikiURL
// its connection string (to reach the plugin's database).
func Ensure(ctx context.Context, pool *pgxpool.Pool, wikiURL string, box *secrets.Box, pluginID string, lim Limits, grants []string) (Account, error) {
	acct, err := ensure(ctx, pool, wikiURL, box, pluginID, lim, grants)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "42501" { // insufficient_privilege
		return Account{}, fmt.Errorf("%w: the wiki's database user may not set up the plugin's database (%s); it needs CREATEROLE and CREATEDB (see the administration manual, SDK plugins)", ErrRefused, pg.Message)
	}
	return acct, err
}

func ensure(ctx context.Context, pool *pgxpool.Pool, wikiURL string, box *secrets.Box, pluginID string, lim Limits, grants []string) (Account, error) {
	// two nodes starting the same plugin make its database once; a lock of
	// the session, since CREATE DATABASE runs outside a transaction
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return Account{}, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended('ewiki.plugindb:' || $1, 0))`, pluginID); err != nil {
		return Account{}, err
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtextextended('ewiki.plugindb:' || $1, 0))`, pluginID)
	}()

	var acct Account
	var ready, fresh bool
	if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		var err error
		acct, ready, fresh, err = record(ctx, tx, box, pluginID)
		if err != nil {
			return err
		}
		return ensureRole(ctx, tx, acct, lim)
	}); err != nil {
		return Account{}, err
	}
	if err := ensureDatabase(ctx, conn.Conn(), acct, ready, fresh); err != nil {
		return Account{}, err
	}
	if err := ensureInside(ctx, wikiURL, acct, grants, lim.Outbox); err != nil {
		return Account{}, err
	}
	if !ready {
		if _, err := conn.Exec(ctx, `UPDATE sdk_plugin_db SET ready = true WHERE plugin_id = $1`, pluginID); err != nil {
			return Account{}, err
		}
	}
	return acct, nil
}

// record reads the plugin's row, or makes it with a new name and password
// (fresh). ready: its database and schema were made before.
func record(ctx context.Context, tx pgx.Tx, box *secrets.Box, pluginID string) (acct Account, ready, fresh bool, err error) {
	acct = Account{PluginID: pluginID}
	var sealed string
	err = tx.QueryRow(ctx, `SELECT role_name, password, ready FROM sdk_plugin_db WHERE plugin_id = $1`, pluginID).Scan(&acct.Role, &sealed, &ready)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fresh = true
		if acct.Role, err = newRoleName(); err != nil {
			return
		}
		if acct.Password, err = newPassword(); err != nil {
			return
		}
		if sealed, err = box.SealString(acct.Password, aad(pluginID)); err != nil {
			return
		}
		// a role or database of that name the wiki did not record is not
		// taken over
		var taken bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname IN ($1, $2)) OR EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`,
			acct.Role, outboxRoleName(acct.Role)).Scan(&taken); err != nil {
			return
		}
		if taken {
			err = fmt.Errorf("%w: a role or database %s exists, but the wiki did not make it for the plugin %s", ErrRefused, acct.Role, pluginID)
			return
		}
		_, err = tx.Exec(ctx, `INSERT INTO sdk_plugin_db (plugin_id, role_name, password) VALUES ($1, $2, $3)`, pluginID, acct.Role, sealed)
	case err != nil:
	default:
		acct.Password, err = box.OpenString(sealed, aad(pluginID))
	}
	if err == nil && !roleRe.MatchString(acct.Role) {
		err = fmt.Errorf("%w: unexpected role name %q", ErrRefused, acct.Role)
	}
	return
}

// ensureRole makes the role where it is missing (also from the stored
// password, for a database restored on another server: roles are not part
// of a database's backup) and checks that it has no more rights.
func ensureRole(ctx context.Context, tx pgx.Tx, acct Account, lim Limits) error {
	role := pgx.Identifier{acct.Role}.Sanitize()
	exists, err := roleExists(ctx, tx, acct.Role)
	if err != nil {
		return err
	}
	if !exists {
		verifier, err := scramVerifier(acct.Password)
		if err != nil {
			return err
		}
		if !verifierRe.MatchString(verifier) {
			return errors.New("plugindb: unexpected form of the verifier")
		}
		// the defaults are no superuser, no new roles or databases, no
		// replication, no bypass of row security; checked below
		if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s LOGIN NOINHERIT CONNECTION LIMIT %d PASSWORD '%s'`, role, lim.Connections, verifier)); err != nil {
			return err
		}
	} else if _, err := tx.Exec(ctx, fmt.Sprintf(`ALTER ROLE %s CONNECTION LIMIT %d`, role, lim.Connections)); err != nil {
		return err
	}
	if err := checkRole(ctx, tx, acct.Role); err != nil {
		return err
	}
	if err := tempLimit(ctx, tx, role, lim.TempMB); err != nil {
		return err
	}
	// the wiki must be able to hand the schema to the role: a user with
	// CREATEROLE but not superuser gets the right to set the role, not its
	// privileges (the plugin's role is never a member of the wiki's)
	var super bool
	if err := tx.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err != nil {
		return err
	}
	if !super {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`GRANT %s TO CURRENT_USER WITH INHERIT FALSE, SET TRUE`, role)); err != nil {
			return err
		}
	}
	return ensureOwnerRole(ctx, tx, outboxRoleName(acct.Role), super)
}

// ensureOwnerRole makes the role that owns the plugin's outbox: no login,
// no rights but the objects it owns; its functions run with it, never
// with the wiki's user (who may be the superuser of the server).
func ensureOwnerRole(ctx context.Context, tx pgx.Tx, name string, super bool) error {
	o := pgx.Identifier{name}.Sanitize()
	exists, err := roleExists(ctx, tx, name)
	if err != nil {
		return err
	}
	if !exists {
		if _, err := tx.Exec(ctx, `CREATE ROLE `+o+` NOLOGIN NOINHERIT`); err != nil {
			return err
		}
	}
	var bad bool
	if err := tx.QueryRow(ctx, `SELECT r.rolsuper OR r.rolcreaterole OR r.rolcreatedb OR r.rolreplication OR r.rolbypassrls OR r.rolcanlogin
		OR EXISTS (SELECT 1 FROM pg_auth_members m WHERE m.member = r.oid) FROM pg_roles r WHERE r.rolname = $1`, name).Scan(&bad); err != nil {
		return err
	}
	if bad {
		return fmt.Errorf("%w: the role %s may log in or has rights beyond the plugin's outbox", ErrRefused, name)
	}
	if !super {
		if _, err := tx.Exec(ctx, `GRANT `+o+` TO CURRENT_USER WITH INHERIT FALSE, SET TRUE`); err != nil {
			return err
		}
	}
	return nil
}

// ensureDatabase makes the plugin's database (owned by the wiki's user,
// from template0: nothing of template1 comes along) and lets only the
// plugin's role connect to it. A database the wiki made once and that is
// gone now is refused: making it anew would hide the loss of its data.
func ensureDatabase(ctx context.Context, conn *pgx.Conn, acct Account, ready, fresh bool) error {
	name := pgx.Identifier{acct.Role}.Sanitize()
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, acct.Role).Scan(&exists); err != nil {
		return err
	}
	switch {
	case !exists && ready:
		return fmt.Errorf("%w: the database %s of the plugin %s is missing; restore it from a backup, or remove the plugin's data on purpose", ErrRefused, acct.Role, acct.PluginID)
	case exists && fresh:
		// record refused such a name already; this holds should one appear
		// in between
		return fmt.Errorf("%w: a database %s exists, but the wiki did not make it for the plugin %s", ErrRefused, acct.Role, acct.PluginID)
	case !exists:
		if _, err := conn.Exec(ctx, `CREATE DATABASE `+name+` TEMPLATE template0 ENCODING 'UTF8'`); err != nil {
			return err
		}
	}
	// only the plugin's role (and the wiki) may connect; temporary tables
	// are allowed, limited by temp_file_limit
	_, err := conn.Exec(ctx, `REVOKE ALL ON DATABASE `+name+` FROM PUBLIC; GRANT CONNECT, TEMPORARY ON DATABASE `+name+` TO `+name)
	return err
}

// ConnectAsWiki connects to the plugin's database as the wiki's user.
func ConnectAsWiki(ctx context.Context, wikiURL string, acct Account, app string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(wikiURL)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	cfg.Database = acct.Role
	// only pg_catalog: no name the wiki uses in the plugin's database
	// resolves to an object the plugin made
	cfg.RuntimeParams = map[string]string{"application_name": app + " of plugin " + acct.PluginID, "search_path": "pg_catalog"}
	return pgx.ConnectConfig(ctx, cfg)
}

// ensureInside makes the plugin's schema and its outbox in its database.
func ensureInside(ctx context.Context, wikiURL string, acct Account, grants []string, lim OutboxLimits) error {
	c, err := ConnectAsWiki(ctx, wikiURL, acct, "ewiki setup")
	if err != nil {
		return err
	}
	defer c.Close(context.Background())
	if err := ensureSchema(ctx, c, acct); err != nil {
		return err
	}
	return ensureOutbox(ctx, c, acct, grants, lim)
}

// ensureSchema makes the schema of the role's name in the plugin's
// database, owned by the role, and refuses a database where everyone may
// create tables in public.
func ensureSchema(ctx context.Context, c *pgx.Conn, acct Account) error {
	role := pgx.Identifier{acct.Role}.Sanitize()
	var owner string
	err := c.QueryRow(ctx, `SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = $1`, acct.Role).Scan(&owner)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := c.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA %s AUTHORIZATION %s`, role, role)); err != nil {
			return err
		}
	case err != nil:
		return err
	case owner != acct.Role:
		return fmt.Errorf("%w: the schema %s belongs to %s, not to the plugin's role", ErrRefused, acct.Role, owner)
	}
	var publicCreate bool
	if err := c.QueryRow(ctx, `SELECT has_schema_privilege($1, 'public', 'CREATE')`, acct.Role).Scan(&publicCreate); err != nil {
		return err
	}
	if publicCreate {
		return fmt.Errorf("%w: every role may create tables in the schema public of the plugin's database; remove that right (REVOKE CREATE ON SCHEMA public FROM PUBLIC)", ErrRefused)
	}
	return nil
}

// tempLimit sets temp_file_limit of the role. Only a superuser or a user
// with SET on the parameter may; then the plugin cannot raise it (it is
// no setting of the session). Without that right the role keeps the
// server's limit, and the wiki says so in its log at the start.
func tempLimit(ctx context.Context, tx pgx.Tx, role string, mb int) error {
	if mb <= 0 {
		return nil
	}
	var may bool
	if err := tx.QueryRow(ctx, `SELECT has_parameter_privilege('temp_file_limit', 'SET')`).Scan(&may); err != nil {
		return err
	}
	if !may {
		return nil
	}
	_, err := tx.Exec(ctx, fmt.Sprintf(`ALTER ROLE %s SET temp_file_limit = '%dMB'`, role, mb))
	return err
}

// TempLimited reports whether the role's temporary files are limited by
// the wiki.
func TempLimited(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, role string) bool {
	var set bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_db_role_setting s JOIN pg_roles r ON r.oid = s.setrole
		WHERE r.rolname = $1 AND EXISTS (SELECT 1 FROM unnest(s.setconfig) c WHERE c LIKE 'temp_file_limit=%'))`, role).Scan(&set)
	return err == nil && set
}

func roleExists(ctx context.Context, tx pgx.Tx, role string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&ok)
	return ok, err
}

// checkRole refuses a role with more than logging in: whoever changed it
// (or a server that grants more by default) must not hand the plugin
// more rights than its schema.
func checkRole(ctx context.Context, tx pgx.Tx, role string) error {
	var super, createRole, createDB, replication, bypass, login, member bool
	err := tx.QueryRow(ctx, `SELECT r.rolsuper, r.rolcreaterole, r.rolcreatedb, r.rolreplication, r.rolbypassrls, r.rolcanlogin,
		EXISTS (SELECT 1 FROM pg_auth_members m WHERE m.member = r.oid)
		FROM pg_roles r WHERE r.rolname = $1`, role).Scan(&super, &createRole, &createDB, &replication, &bypass, &login, &member)
	if err != nil {
		return err
	}
	if super || createRole || createDB || replication || bypass || !login || member {
		return fmt.Errorf("%w: the role %s has rights beyond its schema (or may not log in); the wiki does not start the plugin with it", ErrRefused, role)
	}
	return nil
}
