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

// Ensure makes the plugin's role and schema if they do not exist yet and
// checks them on every start: the role may log in and owns its schema,
// nothing more. The wiki's database user needs CREATEROLE for this (or
// is the superuser of its database server). pool is a pool of the
// wiki's shared schema.
func Ensure(ctx context.Context, pool *pgxpool.Pool, box *secrets.Box, pluginID string, lim Limits) (Account, error) {
	var acct Account
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		acct, err = ensureTx(ctx, tx, box, pluginID, lim)
		return err
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "42501" { // insufficient_privilege
		return Account{}, fmt.Errorf("%w: the wiki's database user may not set up the plugin's role and schema (%s); it needs CREATEROLE and the right to create schemas in the database (see the administration manual, SDK plugins)", ErrRefused, pg.Message)
	}
	return acct, err
}

func ensureTx(ctx context.Context, tx pgx.Tx, box *secrets.Box, pluginID string, lim Limits) (Account, error) {
	// two nodes starting the same plugin make its role once
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('ewiki.plugindb:' || $1, 0))`, pluginID); err != nil {
		return Account{}, err
	}
	acct := Account{PluginID: pluginID}
	var sealed string
	err := tx.QueryRow(ctx, `SELECT role_name, password FROM sdk_plugin_db WHERE plugin_id = $1`, pluginID).Scan(&acct.Role, &sealed)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if acct.Role, err = newRoleName(); err != nil {
			return Account{}, err
		}
		if acct.Password, err = newPassword(); err != nil {
			return Account{}, err
		}
		if sealed, err = box.SealString(acct.Password, aad(pluginID)); err != nil {
			return Account{}, err
		}
		// a role of that name the wiki did not record is not taken over
		if exists, err := roleExists(ctx, tx, acct.Role); err != nil {
			return Account{}, err
		} else if exists {
			return Account{}, fmt.Errorf("%w: the role %s exists, but the wiki did not make it for the plugin %s", ErrRefused, acct.Role, pluginID)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO sdk_plugin_db (plugin_id, role_name, password) VALUES ($1, $2, $3)`, pluginID, acct.Role, sealed); err != nil {
			return Account{}, err
		}
	case err != nil:
		return Account{}, err
	default:
		if acct.Password, err = box.OpenString(sealed, aad(pluginID)); err != nil {
			return Account{}, err
		}
	}
	if !roleRe.MatchString(acct.Role) {
		return Account{}, fmt.Errorf("%w: unexpected role name %q", ErrRefused, acct.Role)
	}
	role := pgx.Identifier{acct.Role}.Sanitize()

	// the role; made again from the stored password where it is missing
	// (a database restored on another server: roles are not part of it)
	exists, err := roleExists(ctx, tx, acct.Role)
	if err != nil {
		return Account{}, err
	}
	if !exists {
		verifier, err := scramVerifier(acct.Password)
		if err != nil {
			return Account{}, err
		}
		if !verifierRe.MatchString(verifier) {
			return Account{}, errors.New("plugindb: unexpected form of the verifier")
		}
		// the defaults are no superuser, no new roles or databases, no
		// replication, no bypass of row security; checked below
		if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s LOGIN NOINHERIT CONNECTION LIMIT %d PASSWORD '%s'`, role, lim.Connections, verifier)); err != nil {
			return Account{}, err
		}
	} else if _, err := tx.Exec(ctx, fmt.Sprintf(`ALTER ROLE %s CONNECTION LIMIT %d`, role, lim.Connections)); err != nil {
		return Account{}, err
	}
	if err := checkRole(ctx, tx, acct.Role); err != nil {
		return Account{}, err
	}
	if err := tempLimit(ctx, tx, role, lim.TempMB); err != nil {
		return Account{}, err
	}

	// the wiki itself must be able to hand the schema to the role: a user
	// with CREATEROLE but not superuser gets the right to set the role,
	// not its privileges (the plugin's role is never a member of the
	// wiki's)
	var super bool
	if err := tx.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err != nil {
		return Account{}, err
	}
	if !super {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`GRANT %s TO CURRENT_USER WITH INHERIT FALSE, SET TRUE`, role)); err != nil {
			return Account{}, err
		}
	}
	// every role may connect by default; where the operator took that
	// right from PUBLIC, the plugin's role gets it (the wiki then needs
	// to own the database)
	var canConnect bool
	if err := tx.QueryRow(ctx, `SELECT has_database_privilege($1, current_database(), 'CONNECT')`, acct.Role).Scan(&canConnect); err != nil {
		return Account{}, err
	}
	if !canConnect {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO %s`, pgx.Identifier{currentDatabase(ctx, tx)}.Sanitize(), role)); err != nil {
			return Account{}, err
		}
	}

	// the schema of the same name, owned by the role
	var owner string
	err = tx.QueryRow(ctx, `SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = $1`, acct.Role).Scan(&owner)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA %s AUTHORIZATION %s`, role, role)); err != nil {
			return Account{}, err
		}
	case err != nil:
		return Account{}, err
	case owner != acct.Role:
		return Account{}, fmt.Errorf("%w: the schema %s belongs to %s, not to the plugin's role", ErrRefused, acct.Role, owner)
	}

	// a database from before PostgreSQL 15 may still let everyone create
	// tables in public: then the plugin could reach beyond its schema
	var publicCreate bool
	if err := tx.QueryRow(ctx, `SELECT has_schema_privilege($1, 'public', 'CREATE')`, acct.Role).Scan(&publicCreate); err != nil {
		return Account{}, err
	}
	if publicCreate {
		return Account{}, fmt.Errorf("%w: every role may create tables in the schema public of this database; remove that right (REVOKE CREATE ON SCHEMA public FROM PUBLIC)", ErrRefused)
	}
	return acct, nil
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

func currentDatabase(ctx context.Context, tx pgx.Tx) string {
	var name string
	_ = tx.QueryRow(ctx, `SELECT current_database()`).Scan(&name)
	return name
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
