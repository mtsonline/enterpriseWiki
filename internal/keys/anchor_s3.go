package keys

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/s3client"
)

// Laying the key log down in storage that nobody may change (concept 4.7,
// decision K5): every sealed checkpoint goes, together with the entries it
// seals, as one object into an S3 bucket with object lock, locked in
// COMPLIANCE mode for the retention set. Until then neither the wiki nor
// an administrator of the storage can change or delete it.
//
//  1. Write: one object per checkpoint (<prefix>checkpoint-<seq>.json),
//     with its SHA-256 for the storage to check.
//  2. Confirm: the wiki reads the retention of the new version back; only
//     if it is COMPLIANCE until the date asked for does it store the
//     anchor (key_log_anchors, kind 's3lock', append only). A bucket
//     without object lock stores nothing and shows the error.
//  3. Check (with the log): the object is read again; its digest, the
//     checkpoint and every entry in it must match the database, and the
//     lock must still hold (COMPLIANCE, not shortened).
//
// Writing runs outside any transaction.

// TrustS3 is the trust list for the https certificate of the storage
// (next to the system certificates).
const TrustS3 = "core.keys.s3"

// S3CheckpointFormat names the layout of the objects.
const S3CheckpointFormat = "ewiki-key-log-checkpoint-v1"

const s3Batch = 20 // checkpoints written per run

// S3Checkpoint is the content of one object: a checkpoint with its seal,
// the public key that checks the seal, and the entries it seals.
type S3Checkpoint struct {
	Format     string     `json:"format"`
	Seq        int64      `json:"seq"`
	Hash       []byte     `json:"hash"`
	SealedAt   time.Time  `json:"sealed_at"`
	Key        string     `json:"key"` // name@version of the seal key
	Algorithm  string     `json:"algorithm"`
	PublicKey  []byte     `json:"public_key"`
	SigEd25519 []byte     `json:"sig_ed25519"`
	SigMLDSA   []byte     `json:"sig_mldsa"`
	Entries    []LogEntry `json:"entries"` // after the checkpoint before, up to Seq
}

// s3Token is what the anchor stores about its object.
type s3Token struct {
	Bucket  string    `json:"bucket"`
	Key     string    `json:"key"`
	Version string    `json:"version"`
	Until   time.Time `json:"until"`
	SHA256  []byte    `json:"sha256"`
}

// S3Status counts the checkpoints laid down in the storage.
type S3Status struct {
	Stored    int        `json:"stored"`
	Open      int        `json:"open"`
	Last      *time.Time `json:"last,omitempty"`
	LastTry   *time.Time `json:"last_try,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

// GetS3Status counts the checkpoints; open ones only when enabled.
func GetS3Status(ctx context.Context, q db.Querier, enabled bool) (S3Status, error) {
	var st S3Status
	err := q.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM key_log_anchors WHERE kind='s3lock'),
		(SELECT count(*) FROM key_log_checkpoints c WHERE NOT EXISTS (SELECT 1 FROM key_log_anchors a WHERE a.seq=c.seq AND a.kind='s3lock')),
		(SELECT max(created_at) FROM key_log_anchors WHERE kind='s3lock'),
		(SELECT last_try FROM key_log_anchor_state WHERE kind='s3lock'),
		COALESCE((SELECT last_error FROM key_log_anchor_state WHERE kind='s3lock'), '')`).
		Scan(&st.Stored, &st.Open, &st.Last, &st.LastTry, &st.LastError)
	if !enabled {
		st.Open = 0
	}
	return st, err
}

// s3ObjectKey is the name of the object of a checkpoint.
func s3ObjectKey(prefix string, seq int64) string {
	return prefix + "checkpoint-" + strconv.FormatInt(seq, 10) + ".json"
}

// buildS3Checkpoint reads a checkpoint with its seal and entries.
func buildS3Checkpoint(ctx context.Context, q db.Querier, seq int64) ([]byte, error) {
	c := S3Checkpoint{Format: S3CheckpointFormat, Seq: seq}
	var name string
	var version int
	if err := q.QueryRow(ctx, `SELECT c.hash, c.at, k.name, k.version, k.algorithm, k.public, c.sig_ed25519, c.sig_mldsa
		FROM key_log_checkpoints c JOIN keys k ON k.id = c.key_id WHERE c.seq=$1`, seq).
		Scan(&c.Hash, &c.SealedAt, &name, &version, &c.Algorithm, &c.PublicKey, &c.SigEd25519, &c.SigMLDSA); err != nil {
		return nil, err
	}
	c.Key = name + "@" + strconv.Itoa(version)
	rows, err := q.Query(ctx, `SELECT seq, at, event, key, actor, data, prev, hash FROM key_log
		WHERE seq > COALESCE((SELECT max(seq) FROM key_log_checkpoints WHERE seq < $1), 0) AND seq <= $1 ORDER BY seq`, seq)
	if err != nil {
		return nil, err
	}
	c.Entries, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (LogEntry, error) {
		var e LogEntry
		return e, r.Scan(&e.Seq, &e.At, &e.Event, &e.Key, &e.Actor, &e.Data, &e.Prev, &e.Hash)
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(c)
}

// AnchorS3 writes every checkpoint not yet in the bucket, locked until
// retain days from now, and stores the anchors the storage confirms. It
// returns how many checkpoints were laid down in this run.
func AnchorS3(ctx context.Context, pool db.Querier, c *s3client.Client, prefix string, days int) (int, error) {
	todo, err := otsCheckpoints(ctx, pool, `SELECT c.seq, c.hash FROM key_log_checkpoints c
		WHERE NOT EXISTS (SELECT 1 FROM key_log_anchors a WHERE a.seq=c.seq AND a.kind='s3lock')
		ORDER BY c.seq LIMIT $1`, s3Batch)
	if err != nil || len(todo) == 0 {
		return 0, err
	}
	done := 0
	var failed error
	on, err := c.LockEnabled(ctx)
	switch {
	case err != nil:
		failed = err
	case !on:
		failed = errors.New("s3: object lock is not switched on for the bucket")
	}
	for _, cp := range todo {
		if failed != nil {
			break
		}
		body, err := buildS3Checkpoint(ctx, pool, cp.seq)
		if err != nil {
			return done, err
		}
		key := s3ObjectKey(prefix, cp.seq)
		until := time.Now().UTC().AddDate(0, 0, days).Truncate(time.Second)
		version, err := c.PutLocked(ctx, key, body, "application/json", until)
		if err == nil {
			err = confirmS3Lock(ctx, c, key, version, until)
		}
		if err != nil {
			failed = fmt.Errorf("checkpoint %d: %w", cp.seq, err)
			break
		}
		sum := sha256.Sum256(body)
		token, _ := json.Marshal(s3Token{Bucket: c.Bucket, Key: key, Version: version, Until: until, SHA256: sum[:]})
		if _, err := pool.Exec(ctx, `INSERT INTO key_log_anchors(seq, kind, token, gen_time, authority, url)
			VALUES ($1,'s3lock',$2,now(),$3,$4) ON CONFLICT DO NOTHING`,
			cp.seq, token, "s3 "+c.Bucket+"/"+key+" COMPLIANCE until "+until.Format(time.RFC3339), c.Endpoint); err != nil {
			return done, err
		}
		done++
	}
	msg := ""
	if failed != nil {
		msg = failed.Error()
	}
	if _, err := pool.Exec(ctx, `INSERT INTO key_log_anchor_state(kind, last_try, last_error) VALUES ('s3lock', now(), $1)
		ON CONFLICT (kind) DO UPDATE SET last_try=now(), last_error=$1`, clip(msg)); err != nil {
		return done, err
	}
	return done, failed
}

// confirmS3Lock checks that the storage keeps the version locked in
// COMPLIANCE mode at least until until.
func confirmS3Lock(ctx context.Context, c *s3client.Client, key, version string, until time.Time) error {
	r, err := c.GetRetention(ctx, key, version)
	if err != nil {
		return err
	}
	if r.Mode != "COMPLIANCE" || r.Until.Before(until) {
		return fmt.Errorf("s3: the storage keeps the object as %q until %s, not COMPLIANCE until %s",
			r.Mode, r.Until.Format(time.RFC3339), until.Format(time.RFC3339))
	}
	return nil
}

// checkS3Anchor reads the object of an anchor and checks it against the
// database: its digest, its checkpoint, every entry in it, and its lock.
func checkS3Anchor(ctx context.Context, q db.Querier, c *s3client.Client, seq int64, hash, token []byte) error {
	var t s3Token
	if err := json.Unmarshal(token, &t); err != nil {
		return errors.New("unreadable anchor")
	}
	cl := *c
	cl.Bucket = t.Bucket // the bucket the object went to, even if the settings changed since
	body, err := cl.Get(ctx, t.Key, t.Version)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(body); !bytes.Equal(sum[:], t.SHA256) {
		return errors.New("the object in the storage was changed")
	}
	if err := confirmS3Lock(ctx, &cl, t.Key, t.Version, t.Until); err != nil {
		return err
	}
	var obj S3Checkpoint
	if err := json.Unmarshal(body, &obj); err != nil || obj.Format != S3CheckpointFormat || obj.Seq != seq || !bytes.Equal(obj.Hash, hash) {
		return errors.New("the object does not hold this checkpoint")
	}
	if len(obj.Entries) == 0 || obj.Entries[len(obj.Entries)-1].Seq != seq {
		return errors.New("the object does not end with the sealed entry")
	}
	seqs := make([]int64, len(obj.Entries))
	for i, e := range obj.Entries {
		seqs[i] = e.Seq
	}
	rows, err := q.Query(ctx, `SELECT seq, hash FROM key_log WHERE seq = ANY($1)`, seqs)
	if err != nil {
		return err
	}
	inDB := map[int64][]byte{}
	for rows.Next() {
		var s int64
		var h []byte
		if err := rows.Scan(&s, &h); err != nil {
			rows.Close()
			return err
		}
		inDB[s] = h
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range obj.Entries {
		if !bytes.Equal(inDB[e.Seq], e.Hash) {
			return fmt.Errorf("entry %d differs from the copy in the storage", e.Seq)
		}
	}
	return nil
}
