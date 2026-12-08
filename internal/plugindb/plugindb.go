// Package plugindb gives each SDK plugin its own database (manifest:
// database) without ever handing it a password of the database.
//
//   - Account: the wiki makes a PostgreSQL database, a role and a schema in
//     it, all of the same name (provision.go). A database of its own,
//     because PostgreSQL shares notifications (LISTEN/NOTIFY) and advisory
//     locks within a database without any check of rights: in the wiki's
//     database a plugin could send false events to the cluster or hold the
//     wiki's locks. The role may log in, connect to its own database and
//     owns its schema, nothing else: no superuser, no new roles or
//     databases, no replication, member of no other role. Its password is
//     a secret of the wiki (table sdk_plugin_db, sealed like all secrets).
//   - Proxy: the plugin connects to a Unix socket of its run (proxy.go).
//     The wiki checks the process at the other end and a token of the
//     run, signs in with the plugin's role itself and passes the messages
//     through. Whatever user or database the plugin names, it reaches
//     only its role in its own database. The proxy also enforces the
//     limits the plugin could otherwise change with SET: the time of a
//     query and of an open transaction, the number of connections.
//   - Migrations: the SQL files of the plugin's package run before each
//     start with the plugin's role, so only in its own schema
//     (migrate.go).
package plugindb

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"time"
)

// Account is the role of one plugin. The schema has the same name.
type Account struct {
	PluginID string
	Role     string
	Password string
}

// Limits of a plugin's database (expert settings core.plugins.sdk_db_*).
type Limits struct {
	Connections int           // connections at the same time (also the role's CONNECTION LIMIT)
	Query       time.Duration // a query running longer is cancelled
	IdleTx      time.Duration // a transaction open longer without a query ends the connection
	// TempMB limits the temporary files of one session (temp_file_limit
	// of the role, which the plugin cannot change); 0: not set.
	TempMB int
	// Outbox are the limits of the plugin's outbox.
	Outbox OutboxLimits
}

// DefaultLimits are the defaults of the expert settings.
func DefaultLimits() Limits {
	return Limits{Connections: 10, Query: 60 * time.Second, IdleTx: 60 * time.Second, TempMB: 1024, Outbox: DefaultOutboxLimits()}
}

// roleRe is the form of every role name (also checked by the table).
var roleRe = regexp.MustCompile(`^ewp_[0-9a-f]{24}$`)

// newRoleName is a fresh name of a plugin's role and schema: random, so
// that two wikis on one PostgreSQL server never share a role (roles
// belong to the whole server, not to one database), and a database made
// anew under the same name never meets a role left from the old one.
// The table sdk_plugin_db keeps the name. A variable for tests.
var newRoleName = func() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "ewp_" + hex.EncodeToString(b), nil
}

// newPassword is a random password of a role.
func newPassword() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// scramIterations is the PBKDF2 work of the verifier, as PostgreSQL
// makes it by default.
const scramIterations = 4096

// scramVerifier is what PostgreSQL stores for a password with
// SCRAM-SHA-256 (RFC 5802, RFC 7677). The wiki gives the server only this,
// never the password: it never appears in an SQL statement and so in no
// log of the server. The password is hexadecimal, so SASLprep leaves it
// as it is.
func scramVerifier(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, scramIterations, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(msg string) []byte {
		h := hmac.New(sha256.New, salted)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac("Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", scramIterations, b64(salt), b64(stored[:]), b64(mac("Server Key"))), nil
}

// verifierRe is the form of a verifier; only such a string is written
// into CREATE ROLE (which takes no parameters).
var verifierRe = regexp.MustCompile(`^SCRAM-SHA-256\$[0-9]+:[A-Za-z0-9+/=]+\$[A-Za-z0-9+/=]+:[A-Za-z0-9+/=]+$`)
