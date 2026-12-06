package keys

import (
	"context"
	"crypto/x509"
	"fmt"
	"net/http"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/keys/ots"
	"github.com/mtsonline/enterprisewiki/internal/s3client"
)

// Anchoring the key log outside the wiki (concept 4.7, decision K5): every
// sealed checkpoint gets a time stamp after RFC 3161 from the authority set
// by who manages keys (tsa.go) and, if set, a proof in the Bitcoin block
// chain through OpenTimestamps (anchor_ots.go) and a copy in storage with
// object lock (anchor_s3.go). Asking runs outside any transaction (a slow
// authority never holds a lock); a stamp is stored once per checkpoint and
// never changed. A failed attempt is noted and tried again at the next run.

// TrustTSA is the trust list of time-stamping authorities.
const TrustTSA = "core.keys.tsa"

// anchorBatch is how many checkpoints one run anchors at most.
const anchorBatch = 20

// AnchorStatus is the state of the anchoring.
type AnchorStatus struct {
	URL       string     `json:"tsa_url"`
	Anchored  int        `json:"anchored"`
	Pending   int        `json:"pending"`
	Last      *time.Time `json:"last_anchor,omitempty"`
	LastTry   *time.Time `json:"last_try,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

// GetAnchorStatus counts anchored and pending checkpoints.
func GetAnchorStatus(ctx context.Context, q db.Querier, url string) (AnchorStatus, error) {
	st := AnchorStatus{URL: url}
	err := q.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM key_log_anchors WHERE kind='rfc3161'),
		(SELECT count(*) FROM key_log_checkpoints c WHERE NOT EXISTS (SELECT 1 FROM key_log_anchors a WHERE a.seq=c.seq AND a.kind='rfc3161')),
		(SELECT max(gen_time) FROM key_log_anchors WHERE kind='rfc3161'),
		(SELECT last_try FROM key_log_anchor_state WHERE kind='rfc3161'),
		COALESCE((SELECT last_error FROM key_log_anchor_state WHERE kind='rfc3161'), '')`).
		Scan(&st.Anchored, &st.Pending, &st.Last, &st.LastTry, &st.LastError)
	if url == "" {
		st.Pending = 0
	}
	return st, err
}

// AnchorCheckpoints asks the authority at url for a time stamp of every
// checkpoint that has none yet (oldest first, at most anchorBatch) and
// stores them. pool is what the authority's certificate must chain up to;
// client sends the requests. It returns how many were anchored.
func AnchorCheckpoints(ctx context.Context, pool db.Querier, client *http.Client, url string, trust *x509.CertPool) (int, error) {
	rows, err := pool.Query(ctx, `SELECT c.seq, c.hash FROM key_log_checkpoints c
		WHERE NOT EXISTS (SELECT 1 FROM key_log_anchors a WHERE a.seq=c.seq AND a.kind='rfc3161')
		ORDER BY c.seq LIMIT $1`, anchorBatch)
	if err != nil {
		return 0, err
	}
	type cp struct {
		seq  int64
		hash []byte
	}
	var todo []cp
	for rows.Next() {
		var c cp
		if err := rows.Scan(&c.seq, &c.hash); err != nil {
			rows.Close()
			return 0, err
		}
		todo = append(todo, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	var failed error
	for _, c := range todo {
		ts, err := RequestTimeStamp(ctx, client, url, CheckpointDigest(c.seq, c.hash), trust)
		if err != nil {
			failed = fmt.Errorf("checkpoint %d: %w", c.seq, err)
			break
		}
		if _, err := pool.Exec(ctx, `INSERT INTO key_log_anchors(seq, kind, token, gen_time, authority, url)
			VALUES ($1,'rfc3161',$2,$3,$4,$5) ON CONFLICT DO NOTHING`, c.seq, ts.Token, ts.GenTime, ts.Signer, url); err != nil {
			return n, err
		}
		n++
	}
	msg := ""
	if failed != nil {
		msg = clip(failed.Error())
	}
	if len(todo) > 0 {
		if _, err := pool.Exec(ctx, `INSERT INTO key_log_anchor_state(kind, last_try, last_error) VALUES ('rfc3161', now(), $1)
			ON CONFLICT (kind) DO UPDATE SET last_try=now(), last_error=$1`, msg); err != nil {
			return n, err
		}
	}
	return n, failed
}

// AnchorCheck is the result of checking the stored anchors.
type AnchorCheck struct {
	Checked int    `json:"checked"`
	Problem string `json:"problem,omitempty"`
	At      int64  `json:"at,omitempty"` // checkpoint of the problem
	// Unchecked: anchors that could not be checked because nothing to
	// check them with is set (no Bitcoin node, no storage).
	Unchecked int `json:"unchecked,omitempty"`
}

// AnchorCheckers is what the anchors are checked with: the authorities
// trusted now for time stamps, the Bitcoin node or explorers for
// OpenTimestamps proofs and the storage with object lock (nil: those anchors are not checked
// and counted as unchecked).
type AnchorCheckers struct {
	TSA  *x509.CertPool
	Node HeaderSource
	S3   *s3client.Client
}

// VerifyAnchors checks every stored anchor against its checkpoint.
func VerifyAnchors(ctx context.Context, q db.Querier, with AnchorCheckers) (AnchorCheck, error) {
	var out AnchorCheck
	rows, err := q.Query(ctx, `SELECT a.seq, a.kind, c.hash, a.token FROM key_log_anchors a
		JOIN key_log_checkpoints c ON c.seq = a.seq ORDER BY a.seq, a.kind`)
	if err != nil {
		return out, err
	}
	type anchor struct {
		seq         int64
		kind        string
		hash, token []byte
	}
	var all []anchor
	for rows.Next() {
		var a anchor
		if err := rows.Scan(&a.seq, &a.kind, &a.hash, &a.token); err != nil {
			rows.Close()
			return out, err
		}
		all = append(all, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	src := &headerSource{node: with.Node}
	for _, a := range all {
		digest := CheckpointDigest(a.seq, a.hash)
		var err error
		switch a.kind {
		case "rfc3161":
			_, err = VerifyTimeStamp(a.token, digest, nil, with.TSA)
		case "s3lock":
			if with.S3 == nil {
				out.Unchecked++
				continue
			}
			err = checkS3Anchor(ctx, q, with.S3, a.seq, a.hash, a.token)
		case "ots":
			if with.Node == nil {
				out.Unchecked++
				continue
			}
			var t *ots.Timestamp
			if t, err = ots.Parse(a.token, digest); err == nil {
				_, err = checkOTS(ctx, src, t)
			}
		default:
			err = fmt.Errorf("unknown anchor %q", a.kind)
		}
		if err != nil {
			out.Problem, out.At = a.kind+": "+err.Error(), a.seq
			return out, nil
		}
		out.Checked++
	}
	return out, nil
}
