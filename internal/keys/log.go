package keys

// The key log (key management K3a): every event about keys – made,
// renewed, retired, deleted, revoked, warned – in a log that only grows.
// Each entry holds the hash of the one before, so changing or removing an
// entry breaks the chain; checkpoints seal the newest hash with the seal
// key of the store (hybrid), so even a chain rebuilt from the start is
// found out. Entries are written in the transaction of their event.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Events of the key log.
const (
	EventCreate  = "create"
	EventRenew   = "renew"
	EventDelete  = "delete"
	EventRevoked = "revoked"
	EventWarning = "warning"
)

// LogEntry is one entry of the key log.
type LogEntry struct {
	Seq   int64           `json:"seq"`
	At    time.Time       `json:"at"`
	Event string          `json:"event"`
	Key   string          `json:"key"`
	Actor string          `json:"actor"`
	Data  json.RawMessage `json:"data"`
	Prev  []byte          `json:"prev"`
	Hash  []byte          `json:"hash"`
}

// entryHash is SHA-256 over the hash of the entry before and the fields
// of this one, each with its length (no two entries hash alike by moving
// text from one field to another).
func entryHash(prev []byte, seq int64, at time.Time, event, key, actor string, data []byte) []byte {
	h := sha256.New()
	field := func(b []byte) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		h.Write(n[:])
		h.Write(b)
	}
	var s [8]byte
	binary.BigEndian.PutUint64(s[:], uint64(seq)) // #nosec G115 -- seq counts from 1 (table check seq > 0)
	field(prev)
	field(s[:])
	field([]byte(at.UTC().Format(time.RFC3339Nano)))
	field([]byte(event))
	field([]byte(key))
	field([]byte(actor))
	field(data)
	return h.Sum(nil)
}

// AppendLog adds an entry to the key log inside tx (the transaction of the
// event). The log is locked for the transaction, so entries chain in order.
func AppendLog(ctx context.Context, tx pgx.Tx, event, key string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if data == nil {
		raw = []byte("{}")
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('key_log'))`); err != nil {
		return err
	}
	var seq int64
	var prev []byte
	err = tx.QueryRow(ctx, `SELECT seq, hash FROM key_log ORDER BY seq DESC LIMIT 1`).Scan(&seq, &prev)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	seq++
	at := time.Now().UTC().Truncate(time.Microsecond) // as the database keeps it
	actor := "system"
	if p := identity.From(ctx); p != nil && p.UserID > 0 {
		actor = p.Handle()
	}
	hash := entryHash(prev, seq, at, event, key, actor, raw)
	_, err = tx.Exec(ctx, `INSERT INTO key_log(seq, at, event, key, actor, data, prev, hash) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		seq, at, event, key, actor, raw, prev, hash)
	return err
}

// LogPage lists entries of the key log, newest first, before seq (0: from
// the newest), at most limit.
func LogPage(ctx context.Context, q db.Querier, before int64, limit int) ([]LogEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if before <= 0 {
		before = 1 << 62
	}
	rows, err := q.Query(ctx, `SELECT seq, at, event, key, actor, data, prev, hash FROM key_log WHERE seq < $1 ORDER BY seq DESC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LogEntry, error) {
		var e LogEntry
		return e, r.Scan(&e.Seq, &e.At, &e.Event, &e.Key, &e.Actor, &e.Data, &e.Prev, &e.Hash)
	})
}

// sealContextLog separates the seals of the log from other uses of the key.
const sealContextLog = "ewiki key log checkpoint"

// checkpointMessage is what a checkpoint seals.
func checkpointMessage(seq int64, hash []byte) []byte {
	return fmt.Appendf(nil, "ewiki key log %d %x", seq, hash)
}

// Checkpoint seals the newest entry of the log with the seal key sealKey
// (owner core), unless it is sealed already. It returns the sequence
// number it sealed (0: nothing new).
func (s *Store) Checkpoint(ctx context.Context, tx pgx.Tx, sealKey string) (int64, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('key_log'))`); err != nil {
		return 0, err
	}
	var seq int64
	var hash []byte
	err := tx.QueryRow(ctx, `SELECT seq, hash FROM key_log ORDER BY seq DESC LIMIT 1`).Scan(&seq, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var done bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM key_log_checkpoints WHERE seq=$1)`, seq).Scan(&done); err != nil || done {
		return 0, err
	}
	k, err := s.EnsureHybrid(ctx, tx, "core", sealKey, "keys.purpose.seal")
	if err != nil {
		return 0, err
	}
	sig, err := s.SignHybrid(ctx, tx, "core", k, checkpointMessage(seq, hash), sealContextLog)
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO key_log_checkpoints(seq, hash, key_id, sig_ed25519, sig_mldsa) VALUES ($1,$2,$3,$4,$5)`,
		seq, hash, k.ID, sig.Ed25519, sig.MLDSA)
	return seq, err
}

// LogCheck is the result of checking the key log.
type LogCheck struct {
	OK          bool   `json:"ok"`
	Entries     int64  `json:"entries"`
	Checkpoints int    `json:"checkpoints"`
	LastSealed  int64  `json:"last_sealed"`
	Problem     string `json:"problem,omitempty"`
	At          int64  `json:"at,omitempty"` // sequence number of the problem
}

// VerifyLog checks the whole chain and every checkpoint.
func VerifyLog(ctx context.Context, q db.Querier) (LogCheck, error) {
	out := LogCheck{OK: true}
	cps := map[int64][]byte{}
	type cp struct {
		seq           int64
		hash, pub     []byte
		ed, ml        []byte
		sealedVersion string
		algorithm     string
	}
	rows, err := q.Query(ctx, `SELECT c.seq, c.hash, k.public, c.sig_ed25519, c.sig_mldsa, k.name || '@' || k.version, k.algorithm
		FROM key_log_checkpoints c JOIN keys k ON k.id = c.key_id ORDER BY c.seq`)
	if err != nil {
		return out, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (cp, error) {
		var x cp
		return x, r.Scan(&x.seq, &x.hash, &x.pub, &x.ed, &x.ml, &x.sealedVersion, &x.algorithm)
	})
	if err != nil {
		return out, err
	}
	fail := func(at int64, problem string) (LogCheck, error) {
		out.OK, out.At, out.Problem = false, at, problem
		return out, nil
	}
	for _, c := range list {
		edOK, mlOK := VerifyHybrid(c.algorithm, c.pub, checkpointMessage(c.seq, c.hash), HybridSignature{Ed25519: c.ed, MLDSA: c.ml}, sealContextLog)
		if !edOK || !mlOK {
			return fail(c.seq, "the seal of a checkpoint is not valid ("+c.sealedVersion+")")
		}
		cps[c.seq] = c.hash
		out.Checkpoints++
		out.LastSealed = c.seq
	}
	// the chain, entry by entry (streamed: the log may be long)
	ents, err := q.Query(ctx, `SELECT seq, at, event, key, actor, data, prev, hash FROM key_log ORDER BY seq`)
	if err != nil {
		return out, err
	}
	defer ents.Close()
	var prev []byte
	var want int64 = 1
	for ents.Next() {
		var e LogEntry
		if err := ents.Scan(&e.Seq, &e.At, &e.Event, &e.Key, &e.Actor, &e.Data, &e.Prev, &e.Hash); err != nil {
			return out, err
		}
		switch {
		case e.Seq != want:
			return fail(want, "an entry is missing")
		case string(e.Prev) != string(prev):
			return fail(e.Seq, "the entry does not follow the one before")
		case string(entryHash(e.Prev, e.Seq, e.At, e.Event, e.Key, e.Actor, e.Data)) != string(e.Hash):
			return fail(e.Seq, "the entry was changed")
		}
		if h, ok := cps[e.Seq]; ok && string(h) != string(e.Hash) {
			return fail(e.Seq, "the entry differs from its sealed checkpoint")
		}
		prev, want = e.Hash, want+1
		out.Entries++
	}
	if err := ents.Err(); err != nil {
		return out, err
	}
	if out.LastSealed > out.Entries {
		return fail(out.Entries+1, "entries after a sealed checkpoint are missing")
	}
	return out, nil
}
