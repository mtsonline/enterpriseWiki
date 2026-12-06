package keys

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/keys/ots"
)

// Anchoring the key log in the Bitcoin block chain through OpenTimestamps
// (concept 4.7, decision K5). Next to the time stamps after RFC 3161
// (anchor.go) this needs no authority one has to trust:
//
//  1. Submit: the digest of every new checkpoint goes to the calendars set
//     by who manages keys (only the digest, never an entry). Each answers
//     with a pending proof, kept in key_log_ots_pending.
//  2. Upgrade: every hour the wiki asks each calendar for the rest of its
//     proof. A calendar puts many digests into one Bitcoin transaction;
//     once that is in a block, the proof leads from the digest to the
//     Merkle root of the block.
//  3. Check: a proof counts only when the Merkle root it reaches is that of
//     the block at the stated height, as the operator's own Bitcoin node
//     reports it, with at least otsMinConfirmations confirmations on the
//     chain the settings name. Then it is stored once in key_log_anchors
//     (kind 'ots', append only) with the time of the block.
//
// The calendars and the node come from outside: every answer is read with
// the strict reader of package ots and limited in size; the wiki asks a
// calendar only at the address that is set, never at an address a proof
// names. Asking runs outside any transaction.

// TrustOTS is the trust list for the https certificates of the calendars
// and the Bitcoin node (next to the system certificates).
const TrustOTS = "core.keys.ots"

const (
	otsMinConfirmations = 6
	otsBatch            = 20  // checkpoints submitted per run
	otsUpgradeBatch     = 100 // pending proofs asked for per run
	otsTimeout          = 20 * time.Second
	otsMaxRPC           = 1 << 20
)

var (
	errOTSNotYet    = errors.New("ots: the proof is not in a confirmed block yet")
	errOTSWrongRoot = errors.New("ots: the proof does not lead to the block of the Bitcoin node")
)

// BitcoinNode asks a Bitcoin Core node for block headers (JSON-RPC).
type BitcoinNode struct {
	URL, User, Password string
	Chain               string // the chain the node must report (main, regtest …)
	Client              *http.Client
}

// BlockHeader is what a proof is checked against.
type BlockHeader struct {
	Height        uint64
	Hash          string
	MerkleRoot    []byte // byte order as in the block (reversed hex of the RPC)
	Time          time.Time
	Confirmations int64
}

func (n *BitcoinNode) call(ctx context.Context, method string, out any, params ...any) error {
	ctx, cancel := context.WithTimeout(ctx, otsTimeout)
	defer cancel()
	if params == nil {
		params = []any{}
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "1.0", "id": "ewiki", "method": method, "params": params})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if n.User != "" || n.Password != "" {
		req.SetBasicAuth(n.User, n.Password)
	}
	res, err := n.Client.Do(req)
	if err != nil {
		return fmt.Errorf("bitcoin node: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, otsMaxRPC+1))
	if err != nil {
		return fmt.Errorf("bitcoin node: %w", err)
	}
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return errors.New("bitcoin node: access refused (user or password)")
	}
	if len(raw) > otsMaxRPC {
		return errors.New("bitcoin node: answer too large")
	}
	var ans struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &ans); err != nil {
		return fmt.Errorf("bitcoin node: status %d, no JSON-RPC answer", res.StatusCode)
	}
	if ans.Error != nil {
		return fmt.Errorf("bitcoin node: %s: %s (%d)", method, ans.Error.Message, ans.Error.Code)
	}
	return json.Unmarshal(ans.Result, out)
}

// Check asks the node whether it answers and is on the chain set.
func (n *BitcoinNode) Check(ctx context.Context) error {
	var info struct {
		Chain string `json:"chain"`
	}
	if err := n.call(ctx, "getblockchaininfo", &info); err != nil {
		return err
	}
	if info.Chain != n.Chain {
		return fmt.Errorf("bitcoin node: on chain %q, the settings name %q", info.Chain, n.Chain)
	}
	return nil
}

// Header returns the header of the block at height on the node's best
// chain, after checking that the node is on the chain set.
func (n *BitcoinNode) Header(ctx context.Context, height uint64) (BlockHeader, error) {
	if err := n.Check(ctx); err != nil {
		return BlockHeader{}, err
	}
	var hash string
	if err := n.call(ctx, "getblockhash", &hash, height); err != nil {
		return BlockHeader{}, err
	}
	var h struct {
		Hash          string `json:"hash"`
		Height        uint64 `json:"height"`
		Confirmations int64  `json:"confirmations"`
		MerkleRoot    string `json:"merkleroot"`
		Time          int64  `json:"time"`
	}
	if err := n.call(ctx, "getblockheader", &h, hash, true); err != nil {
		return BlockHeader{}, err
	}
	root, err := hex.DecodeString(h.MerkleRoot)
	if err != nil || len(root) != 32 || h.Hash != hash || h.Height != height {
		return BlockHeader{}, errors.New("bitcoin node: unexpected block header")
	}
	slices.Reverse(root)
	return BlockHeader{Height: height, Hash: hash, MerkleRoot: root, Time: time.Unix(h.Time, 0).UTC(), Confirmations: h.Confirmations}, nil
}

// headerSource gives block headers; a run keeps the ones it has seen.
type headerSource struct {
	node  HeaderSource
	cache map[uint64]BlockHeader
}

func (s *headerSource) header(ctx context.Context, height uint64) (BlockHeader, error) {
	if h, ok := s.cache[height]; ok {
		return h, nil
	}
	h, err := s.node.Header(ctx, height)
	if err != nil {
		return h, err
	}
	if s.cache == nil {
		s.cache = map[uint64]BlockHeader{}
	}
	s.cache[height] = h
	return h, nil
}

// CheckOTSProof checks a stored OpenTimestamps proof of digest against
// the block headers of src and returns the block that anchors it.
func CheckOTSProof(ctx context.Context, src HeaderSource, digest, proof []byte) (BlockHeader, error) {
	t, err := ots.Parse(proof, digest)
	if err != nil {
		return BlockHeader{}, err
	}
	return checkOTS(ctx, &headerSource{node: src}, t)
}

// checkOTS checks every Bitcoin attestation of a proof against the node
// and returns the earliest confirmed block. A single attestation that does
// not match its block makes the whole proof fail (it is forged or broken).
func checkOTS(ctx context.Context, src *headerSource, t *ots.Timestamp) (BlockHeader, error) {
	var best *BlockHeader
	seen := false
	for _, l := range t.Leaves() {
		if !l.Attestation.IsBitcoin() {
			continue
		}
		seen = true
		h, err := src.header(ctx, l.Attestation.Height)
		if err != nil {
			return BlockHeader{}, err
		}
		if !bytes.Equal(l.Msg, h.MerkleRoot) {
			return BlockHeader{}, fmt.Errorf("%w (block %d)", errOTSWrongRoot, h.Height)
		}
		if h.Confirmations < otsMinConfirmations {
			continue
		}
		if best == nil || h.Height < best.Height {
			best = &h
		}
	}
	if best == nil {
		if seen {
			return BlockHeader{}, fmt.Errorf("%w (fewer than %d confirmations)", errOTSNotYet, otsMinConfirmations)
		}
		return BlockHeader{}, errOTSNotYet
	}
	return *best, nil
}

// calendarRequest sends a request to a calendar and reads its proof
// (status 404: not yet).
func calendarRequest(ctx context.Context, client *http.Client, method, url string, body, msg []byte) (*ots.Timestamp, error) {
	ctx, cancel := context.WithTimeout(ctx, otsTimeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.opentimestamps.v1")
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calendar: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, ots.MaxProof+1))
	if err != nil {
		return nil, fmt.Errorf("calendar: %w", err)
	}
	switch {
	case res.StatusCode == http.StatusNotFound && method == http.MethodGet:
		return nil, errOTSNotYet
	case res.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("calendar: status %d", res.StatusCode)
	}
	return ots.Parse(raw, msg)
}

// OTSStatus counts the checkpoints by their state in OpenTimestamps.
type OTSStatus struct {
	Confirmed int        `json:"confirmed"` // proof checked and stored
	Waiting   int        `json:"waiting"`   // submitted, not in a confirmed block yet
	Open      int        `json:"open"`      // not submitted yet
	Last      *time.Time `json:"last_block,omitempty"`
	LastTry   *time.Time `json:"last_try,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

// GetOTSStatus counts the checkpoints; open ones only when enabled.
func GetOTSStatus(ctx context.Context, q db.Querier, enabled bool) (OTSStatus, error) {
	var st OTSStatus
	err := q.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM key_log_anchors WHERE kind='ots'),
		(SELECT count(DISTINCT p.seq) FROM key_log_ots_pending p WHERE NOT EXISTS (SELECT 1 FROM key_log_anchors a WHERE a.seq=p.seq AND a.kind='ots')),
		(SELECT count(*) FROM key_log_checkpoints c WHERE NOT EXISTS (SELECT 1 FROM key_log_anchors a WHERE a.seq=c.seq AND a.kind='ots')
			AND NOT EXISTS (SELECT 1 FROM key_log_ots_pending p WHERE p.seq=c.seq)),
		(SELECT max(gen_time) FROM key_log_anchors WHERE kind='ots'),
		(SELECT last_try FROM key_log_anchor_state WHERE kind='ots'),
		COALESCE((SELECT last_error FROM key_log_anchor_state WHERE kind='ots'), '')`).
		Scan(&st.Confirmed, &st.Waiting, &st.Open, &st.Last, &st.LastTry, &st.LastError)
	if !enabled {
		st.Open = 0
	}
	return st, err
}

// AnchorOTS submits the digests of new checkpoints to the calendars,
// asks for the rest of the pending proofs and stores every proof the node
// confirms. It returns how many checkpoints were anchored in this run.
func AnchorOTS(ctx context.Context, pool db.Querier, client *http.Client, calendars []string, chain string, node HeaderSource) (int, error) {
	if len(calendars) == 0 || node == nil {
		return 0, nil
	}
	var problems []string
	tried := false
	note := func(err error) {
		if len(problems) < 3 {
			problems = append(problems, err.Error())
		}
	}
	// Nothing is submitted while the node cannot check the proofs.
	if err := node.Check(ctx); err != nil {
		if dbErr := noteOTSTry(ctx, pool, err.Error()); dbErr != nil {
			return 0, dbErr
		}
		return 0, err
	}

	// 1. Submit checkpoints that no calendar set now has.
	todo, err := otsCheckpoints(ctx, pool, `SELECT c.seq, c.hash FROM key_log_checkpoints c
		WHERE NOT EXISTS (SELECT 1 FROM key_log_anchors a WHERE a.seq=c.seq AND a.kind='ots')
		AND NOT EXISTS (SELECT 1 FROM key_log_ots_pending p WHERE p.seq=c.seq AND p.calendar = ANY($1))
		ORDER BY c.seq LIMIT $2`, calendars, otsBatch)
	if err != nil {
		return 0, err
	}
submit:
	for _, c := range todo {
		tried = true
		digest := CheckpointDigest(c.seq, c.hash)
		ok := 0
		for _, cal := range calendars {
			t, err := calendarRequest(ctx, client, http.MethodPost, cal+"/digest", digest, digest)
			if err != nil {
				note(fmt.Errorf("checkpoint %d, %s: %w", c.seq, cal, err))
				continue
			}
			if _, err := pool.Exec(ctx, `INSERT INTO key_log_ots_pending(seq, calendar, proof) VALUES ($1,$2,$3)
				ON CONFLICT DO NOTHING`, c.seq, cal, t.Marshal()); err != nil {
				return 0, err
			}
			ok++
		}
		if ok == 0 {
			break submit // no calendar answers: try again at the next run
		}
	}

	// 2. Ask for the rest of the pending proofs and keep what the node confirms.
	rows, err := pool.Query(ctx, `SELECT p.seq, c.hash, p.calendar, p.proof FROM key_log_ots_pending p
		JOIN key_log_checkpoints c ON c.seq = p.seq
		WHERE p.calendar = ANY($1) AND NOT EXISTS (SELECT 1 FROM key_log_anchors a WHERE a.seq=p.seq AND a.kind='ots')
		ORDER BY p.seq, p.calendar LIMIT $2`, calendars, otsUpgradeBatch)
	if err != nil {
		return 0, err
	}
	type pending struct {
		seq      int64
		hash     []byte
		calendar string
		proof    []byte
	}
	var waiting []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.seq, &p.hash, &p.calendar, &p.proof); err != nil {
			rows.Close()
			return 0, err
		}
		waiting = append(waiting, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	src := &headerSource{node: node}
	anchored := map[int64]bool{}
	for _, p := range waiting {
		if anchored[p.seq] {
			continue
		}
		tried = true
		digest := CheckpointDigest(p.seq, p.hash)
		t, err := ots.Parse(p.proof, digest)
		if err != nil {
			return 0, fmt.Errorf("checkpoint %d: stored proof: %w", p.seq, err)
		}
		before := t.Marshal()
		rowErr := upgradeOTS(ctx, client, p.calendar, t)
		var block BlockHeader
		if rowErr == nil {
			block, rowErr = checkOTS(ctx, src, t)
		}
		if rowErr == nil {
			proof := t.Marshal()
			if _, err := pool.Exec(ctx, `WITH a AS (
					INSERT INTO key_log_anchors(seq, kind, token, gen_time, authority, url)
					VALUES ($1,'ots',$2,$3,$4,$5) ON CONFLICT DO NOTHING)
				DELETE FROM key_log_ots_pending WHERE seq=$1`,
				p.seq, proof, block.Time, otsAuthority(chain, block), p.calendar); err != nil {
				return 0, err
			}
			anchored[p.seq] = true
			continue
		}
		msg := ""
		if !errors.Is(rowErr, errOTSNotYet) {
			msg = clip(rowErr.Error())
			note(fmt.Errorf("checkpoint %d, %s: %w", p.seq, p.calendar, rowErr))
		}
		// Keep what the calendar added (a forged proof is not kept).
		proof := p.proof
		if !errors.Is(rowErr, errOTSWrongRoot) {
			if b := t.Marshal(); !bytes.Equal(b, before) && len(b) <= ots.MaxProof {
				proof = b
			}
		}
		if _, err := pool.Exec(ctx, `UPDATE key_log_ots_pending SET proof=$3, last_try=now(), last_error=$4
			WHERE seq=$1 AND calendar=$2`, p.seq, p.calendar, proof, msg); err != nil {
			return 0, err
		}
	}

	var failed error
	if len(problems) > 0 {
		failed = errors.New(clip(fmt.Sprint(problems)))
	}
	if tried {
		msg := ""
		if failed != nil {
			msg = failed.Error()
		}
		if err := noteOTSTry(ctx, pool, msg); err != nil {
			return len(anchored), err
		}
	}
	return len(anchored), failed
}

// noteOTSTry records the time and the error (empty: none) of a run.
func noteOTSTry(ctx context.Context, q db.Querier, msg string) error {
	_, err := q.Exec(ctx, `INSERT INTO key_log_anchor_state(kind, last_try, last_error) VALUES ('ots', now(), $1)
		ON CONFLICT (kind) DO UPDATE SET last_try=now(), last_error=$1`, clip(msg))
	return err
}

// upgradeOTS asks the calendar for the rest of every pending attestation
// of the proof and merges the answers in. It asks only the calendar the
// proof was submitted to, whatever address the proof names.
func upgradeOTS(ctx context.Context, client *http.Client, calendar string, t *ots.Timestamp) error {
	for _, l := range t.Leaves() {
		if !l.Attestation.IsPending() {
			continue
		}
		up, err := calendarRequest(ctx, client, http.MethodGet, calendar+"/timestamp/"+hex.EncodeToString(l.Msg), nil, l.Msg)
		if errors.Is(err, errOTSNotYet) {
			continue
		}
		if err != nil {
			return err
		}
		if err := t.Find(l.Msg).Merge(up); err != nil {
			return err
		}
	}
	if len(t.Marshal()) > ots.MaxProof {
		return errors.New("ots: proof too large")
	}
	return nil
}

func otsAuthority(chain string, b BlockHeader) string {
	return "bitcoin:" + chain + " block " + strconv.FormatUint(b.Height, 10) + " " + b.Hash
}

type checkpointRef struct {
	seq  int64
	hash []byte
}

func otsCheckpoints(ctx context.Context, q db.Querier, sql string, args ...any) ([]checkpointRef, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []checkpointRef
	for rows.Next() {
		var c checkpointRef
		if err := rows.Scan(&c.seq, &c.hash); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// clip shortens an error for storing (at most 500 bytes, whole characters).
func clip(s string) string {
	if len(s) <= 500 {
		return s
	}
	s = s[:500]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
