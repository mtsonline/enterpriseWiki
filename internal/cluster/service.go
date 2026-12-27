package cluster

import (
	"context"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// Timing of the list of nodes: a node says it is alive every Beat and
// counts as gone after Gone without a sign; joining tokens live TokenTTL.
const (
	Beat     = 2 * time.Second
	Gone     = 6 * time.Second
	TokenTTL = 10 * time.Minute
)

// Service keeps the authority, the nodes and the joining tokens of the
// cluster in the database. The key of the authority is sealed with the
// wiki's vault (secrets), as every other secret.
type Service struct {
	pool *pgxpool.Pool
	box  func() *secrets.Box
	// Signature names the method for a new authority (the setting
	// cluster_security.signature; nil: DefaultSignature)
	Signature func() string

	mu      sync.Mutex
	trusted map[int64][2]string // node -> fingerprint, the one before (renewal)
	loaded  time.Time
}

// NewService creates the service.
func NewService(pool *pgxpool.Pool, box func() *secrets.Box) *Service {
	return &Service{pool: pool, box: box}
}

func init() {
	// the key of the authority is a secret of the vault (inventory of keys, re-sealing)
	secrets.Register(secrets.Column{Table: "cluster_authorities", Key: "id::text", Value: "key", Purpose: "cluster.authority"})
}

func authorityAAD(id int64) string { return "cluster_authorities:" + strconv.FormatInt(id, 10) }

// authority loads the current authority, creating it on first use.
func (s *Service) authority(ctx context.Context) (int64, *Authority, error) {
	var id int64
	var cert, key []byte
	err := s.pool.QueryRow(ctx, `SELECT id, cert, key FROM cluster_authorities WHERE retired_at IS NULL ORDER BY id DESC LIMIT 1`).Scan(&id, &cert, &key)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.newAuthority(ctx, false)
	}
	if err != nil {
		return 0, nil, err
	}
	der, err := s.box().Open(key, authorityAAD(id))
	if err != nil {
		return 0, nil, err
	}
	a, err := LoadAuthority(cert, der)
	return id, a, err
}

// signature is the method a new authority gets.
func (s *Service) signature() string {
	if s.Signature != nil {
		if sig := s.Signature(); Signatures[sig] != (mldsa.Parameters{}) {
			return sig
		}
	}
	return DefaultSignature
}

// newAuthority creates an authority with the method of the settings; with
// retire the current one is retired in the same transaction (it stays
// trusted for a node lifetime, while the nodes renew their certificates).
func (s *Service) newAuthority(ctx context.Context, retire bool) (int64, *Authority, error) {
	a, err := NewAuthorityFor("ewiki", s.signature())
	if err != nil {
		return 0, nil, err
	}
	der, err := MarshalKey(a.Key())
	if err != nil {
		return 0, nil, err
	}
	var id int64
	// the row first (its number is the place of the sealed key), in one transaction
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if retire {
			if _, err := tx.Exec(ctx, `UPDATE cluster_authorities SET retired_at = now() WHERE retired_at IS NULL`); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `INSERT INTO cluster_authorities(cert, key, algorithm) VALUES ($1, '', $2) RETURNING id`, a.Cert.Raw, a.Signature()).Scan(&id); err != nil {
			return err
		}
		sealed, err := s.box().Seal(der, authorityAAD(id))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE cluster_authorities SET key = $2 WHERE id = $1`, id, sealed)
		return err
	})
	return id, a, err
}

// RenewAuthority replaces the authority by a new one with the signature
// method of the settings (action "renew the authority"): the nodes trust
// both while they renew their certificates, each with a new key of the
// new method, within a day; the old one is trusted for a node lifetime.
func (s *Service) RenewAuthority(ctx context.Context) (string, error) {
	_, a, err := s.newAuthority(ctx, true)
	if err != nil {
		return "", err
	}
	return a.Signature(), nil
}

// Current names the signature method of the current authority and since
// when it signs ("" without an authority yet).
func (s *Service) Current(ctx context.Context) (string, time.Time, error) {
	var alg string
	var at time.Time
	err := s.pool.QueryRow(ctx, `SELECT algorithm, created_at FROM cluster_authorities WHERE retired_at IS NULL ORDER BY id DESC LIMIT 1`).Scan(&alg, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, nil
	}
	return alg, at, err
}

// CurrentCert returns the certificate of the current authority (nil
// without one yet).
func (s *Service) CurrentCert(ctx context.Context) (*x509.Certificate, error) {
	var der []byte
	err := s.pool.QueryRow(ctx, `SELECT cert FROM cluster_authorities WHERE retired_at IS NULL ORDER BY id DESC LIMIT 1`).Scan(&der)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

// Authorities returns the certificates of the authorities nodes trust: the
// current one and those retired less than a node lifetime ago (renewal).
func (s *Service) Authorities(ctx context.Context) ([]*x509.Certificate, error) {
	rows, err := s.pool.Query(ctx, `SELECT cert FROM cluster_authorities WHERE retired_at IS NULL OR retired_at > now() - $1::interval ORDER BY id`,
		nodeLifetime.String())
	if err != nil {
		return nil, err
	}
	ders, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return nil, err
	}
	out := make([]*x509.Certificate, 0, len(ders))
	for _, d := range ders {
		c, err := x509.ParseCertificate(d)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// NewToken returns a token to join the cluster once, within TokenTTL; only
// its hash is kept.
func (s *Service) NewToken(ctx context.Context, by int64) (string, time.Time, error) {
	if _, _, err := s.authority(ctx); err != nil {
		return "", time.Time{}, err
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", time.Time{}, err
	}
	token := "ewc_" + base64.RawURLEncoding.EncodeToString(b)
	until := time.Now().Add(TokenTTL).Truncate(time.Second)
	var creator *int64
	if by > 0 {
		creator = &by
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO cluster_tokens(hash, expires_at, created_by) VALUES ($1, $2, $3)`, tokenHash(token), until, creator)
	return token, until, err
}

// ErrToken: the token is unknown, used or expired.
var ErrToken = apperr.BadRequest("the token to join the cluster is unknown, used or expired")

// Joined is what a new node gets: its number, its certificate and the
// authorities to trust.
type Joined struct {
	ID          int64
	Cert        []byte
	Authorities [][]byte
}

// Join uses a token (once) to enter a node: it is listed under addr and
// gets a certificate for its public key (PKIX, DER; the private key never
// leaves the node).
func (s *Service) Join(ctx context.Context, token, addr string, publicKey []byte) (*Joined, error) {
	pub, err := x509.ParsePKIXPublicKey(publicKey)
	if err != nil {
		return nil, apperr.BadRequest("the public key of the node cannot be read")
	}
	if addr == "" || len(addr) > 255 {
		return nil, apperr.BadRequest("the address of the node is missing")
	}
	authID, a, err := s.authority(ctx)
	if err != nil {
		return nil, err
	}
	out := &Joined{}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE cluster_tokens SET used_at = now() WHERE hash = $1 AND used_at IS NULL AND expires_at > now()`, tokenHash(token))
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrToken
		}
		if err := tx.QueryRow(ctx, `INSERT INTO cluster_nodes(addr, fingerprint, cert, authority_id) VALUES ($1, '', '', $2) RETURNING id`, addr, authID).Scan(&out.ID); err != nil {
			return err
		}
		cert, err := a.Issue(out.ID, pub)
		if err != nil {
			return apperr.BadRequest("%v", err)
		}
		out.Cert = cert.Raw
		_, err = tx.Exec(ctx, `UPDATE cluster_nodes SET fingerprint = $2, cert = $3 WHERE id = $1`, out.ID, Fingerprint(cert), cert.Raw)
		return err
	})
	if err != nil {
		return nil, err
	}
	cas, err := s.Authorities(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range cas {
		out.Authorities = append(out.Authorities, c.Raw)
	}
	return out, nil
}

// Renew issues a new certificate for a node that is listed and not revoked
// (called by the node itself, which reaches the database); the fingerprint
// before stays trusted until the connections with it have ended.
func (s *Service) Renew(ctx context.Context, id int64, publicKey []byte) ([]byte, error) {
	pub, err := x509.ParsePKIXPublicKey(publicKey)
	if err != nil {
		return nil, apperr.BadRequest("the public key of the node cannot be read")
	}
	authID, a, err := s.authority(ctx)
	if err != nil {
		return nil, err
	}
	cert, err := a.Issue(id, pub)
	if err != nil {
		return nil, err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE cluster_nodes SET prev_fingerprint = fingerprint, fingerprint = $2, cert = $3, authority_id = $4
		WHERE id = $1 AND revoked_at IS NULL`, id, Fingerprint(cert), cert.Raw, authID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 1 {
		return nil, apperr.NotFound("node")
	}
	return cert.Raw, nil
}

// Beat says that node id is alive at addr.
func (s *Service) Beat(ctx context.Context, id int64, addr string) error {
	_, err := s.pool.Exec(ctx, `UPDATE cluster_nodes SET seen_at = now(), addr = $2 WHERE id = $1 AND revoked_at IS NULL`, id, addr)
	return err
}

// Alive returns the other nodes that gave a sign within Gone.
func (s *Service) Alive(ctx context.Context, self int64) ([]Node, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, addr FROM cluster_nodes WHERE id <> $1 AND revoked_at IS NULL AND seen_at > now() - $2::interval ORDER BY id`,
		self, Gone.String())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Node, error) {
		var n Node
		return n, r.Scan(&n.ID, &n.Addr)
	})
}

// Trusts reports whether node id with this fingerprint may take part: it is
// listed, not revoked, and the fingerprint is its current one or the one
// before a renewal. The list is read again at most every Beat, so a
// revocation counts within that time.
func (s *Service) Trusts(ctx context.Context, id int64, fingerprint string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.loaded) > Beat || s.trusted == nil {
		rows, err := s.pool.Query(ctx, `SELECT id, fingerprint, coalesce(prev_fingerprint, '') FROM cluster_nodes WHERE revoked_at IS NULL`)
		if err != nil {
			return false // fail closed
		}
		m := map[int64][2]string{}
		for rows.Next() {
			var nid int64
			var fp, prev string
			if err := rows.Scan(&nid, &fp, &prev); err != nil {
				rows.Close()
				return false
			}
			m[nid] = [2]string{fp, prev}
		}
		rows.Close()
		if rows.Err() != nil {
			return false
		}
		s.trusted, s.loaded = m, time.Now()
	}
	f, ok := s.trusted[id]
	return ok && fingerprint != "" && (f[0] == fingerprint || f[1] == fingerprint)
}

// Revoke ends the membership of node id: no node takes its connections any
// more (within Beat), and it cannot renew its certificate.
func (s *Service) Revoke(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `UPDATE cluster_nodes SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return apperr.NotFound("node")
	}
	s.mu.Lock()
	s.trusted = nil
	s.mu.Unlock()
	return nil
}

// NodeInfo is a node as the administration shows it.
type NodeInfo struct {
	ID        int64      `json:"id"`
	Addr      string     `json:"addr"`
	SeenAt    *time.Time `json:"seen_at"`
	Alive     bool       `json:"alive"`
	CertUntil time.Time  `json:"cert_until"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at"`
}

// Nodes lists every node of the cluster, the revoked ones too.
func (s *Service) Nodes(ctx context.Context) ([]NodeInfo, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, addr, seen_at, coalesce(seen_at > now() - $1::interval, false), cert, created_at, revoked_at
		FROM cluster_nodes ORDER BY id`, Gone.String())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (NodeInfo, error) {
		var n NodeInfo
		var der []byte
		if err := r.Scan(&n.ID, &n.Addr, &n.SeenAt, &n.Alive, &der, &n.CreatedAt, &n.RevokedAt); err != nil {
			return n, err
		}
		if c, err := x509.ParseCertificate(der); err == nil {
			n.CertUntil = c.NotAfter
		}
		n.Alive = n.Alive && n.RevokedAt == nil
		return n, nil
	})
}
