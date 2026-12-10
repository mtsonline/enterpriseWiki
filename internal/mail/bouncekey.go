package mail

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// Bounces are matched only by a mark the wiki signed (security review T4):
// the VERP address of a recipient and the header X-Ewiki-Message of a
// message carry an HMAC of their numbers, with a key of the wiki (table
// mail_secret, sealed like every secret). A forged bounce to the bounce
// mailbox cannot mark a delivery as failed: the numbers alone are easy to
// guess, the mark is not.

var bounceAAD = secrets.AAD("mail_secret", "1")

func init() {
	secrets.Register(secrets.Column{Table: "mail_secret", Key: "id", Value: "secret", Purpose: "keys.purpose.mail_bounce"})
}

// errNoSecrets: the application did not hand the mail service its box.
var errNoSecrets = errors.New("mail: no box for the key of the bounce marks")

// bounceKey returns the key of the bounce marks (made once per site,
// shared by all nodes of a cluster).
func (s *Service) bounceKey(ctx context.Context) ([]byte, error) {
	if s.Secrets == nil {
		return nil, errNoSecrets
	}
	var v []byte
	err := s.pool.QueryRow(ctx, `SELECT secret FROM mail_secret WHERE id=1`).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		k := make([]byte, 32)
		if _, err := rand.Read(k); err != nil {
			return nil, err
		}
		sealed, serr := s.Secrets.Seal(k, bounceAAD)
		if serr != nil {
			return nil, serr
		}
		if _, err := s.pool.Exec(ctx, `INSERT INTO mail_secret(id, secret) VALUES (1, $1) ON CONFLICT (id) DO NOTHING`, sealed); err != nil {
			return nil, err
		}
		err = s.pool.QueryRow(ctx, `SELECT secret FROM mail_secret WHERE id=1`).Scan(&v)
	}
	if err != nil {
		return nil, err
	}
	return s.Secrets.Open(v, bounceAAD)
}

// bounceTag is the mark of message msg and recipient rcpt (0: the whole
// message, in the header): 16 hex digits of an HMAC-SHA256.
func bounceTag(key []byte, msg, rcpt int64) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("ewiki-bounce:" + strconv.FormatInt(msg, 10) + ":" + strconv.FormatInt(rcpt, 10)))
	return hex.EncodeToString(m.Sum(nil)[:8])
}

// validTag reports whether tag is the mark of msg and rcpt.
func validTag(key []byte, msg, rcpt int64, tag string) bool {
	return tag != "" && hmac.Equal([]byte(tag), []byte(bounceTag(key, msg, rcpt)))
}
