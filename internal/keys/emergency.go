package keys

// The emergency code (key management K3c): a printed code, split into n
// shares of which any k give it back (internal/shamir), that replaces the
// missing approvals and the waiting time of one request – for when the
// people who approve are gone. The browser makes and splits the code; the
// wiki keeps only its SHA-256 hash, so neither the server nor its database
// can make a valid code. Making a code is itself a critical action
// (ActionEmergency, under its own policy), else anybody who may ask could
// make a code of their own and pass by every approval. A code is used once.

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/shamir"
)

// ActionEmergency makes a new emergency code (and ends the one before).
const ActionEmergency = "core.keys.emergency"

// Events of the key log for the emergency code.
const (
	EventEmergencyMade   = "emergency_made"
	EventEmergencyUsed   = "emergency_used"
	EventEmergencyFailed = "emergency_failed"
)

// EmergencySecretSize is the size of an emergency code (256 bits).
const EmergencySecretSize = 32

// Emergency describes the emergency code (never the code itself).
type Emergency struct {
	ID        int64     `json:"id"`
	Shares    int       `json:"shares"`
	Threshold int       `json:"threshold"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy int64     `json:"created_by"`
}

// emergencyParams are the parameters of ActionEmergency: the hash of the
// code and how it was split (for the people who keep the shares).
type emergencyParams struct {
	Hash      string `json:"hash"`
	Shares    int    `json:"shares"`
	Threshold int    `json:"threshold"`
}

// RegisterEmergencyAction makes a new emergency code a critical action;
// maxShares returns the most shares allowed (a limit of the expert
// settings). k is at least 2: with one share each paper would be the
// whole code.
func (r *Registry) RegisterEmergencyAction(maxShares func() int) {
	r.RegisterAction(ActionEmergency, Action{
		Check: func(ctx context.Context, q db.Querier, raw json.RawMessage) (json.RawMessage, error) {
			var in emergencyParams
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, apperr.BadRequest("invalid parameters")
			}
			if h, err := hex.DecodeString(in.Hash); err != nil || len(h) != sha256.Size {
				return nil, apperr.BadRequest("the hash of the emergency code is not valid")
			}
			if in.Threshold < 2 || in.Threshold > in.Shares || in.Shares > maxShares() {
				return nil, apperr.BadRequest("an emergency code needs 2 to %d shares, of which at least 2 give it back", maxShares())
			}
			return json.Marshal(in)
		},
		Run: func(ctx context.Context, tx pgx.Tx, req *Request) error {
			var in emergencyParams
			if err := json.Unmarshal(req.Params, &in); err != nil {
				return err
			}
			h, err := hex.DecodeString(in.Hash)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE key_emergency SET state='replaced', ended_at=now() WHERE state='active'`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO key_emergency(hash, shares, threshold, created_by, request_id) VALUES ($1,$2,$3,$4,$5)`,
				h, in.Shares, in.Threshold, req.RequestedBy, req.ID); err != nil {
				return err
			}
			return AppendLog(ctx, tx, EventEmergencyMade, ActionEmergency, map[string]any{"request": req.ID, "shares": in.Shares, "threshold": in.Threshold})
		},
	})
}

// ActiveEmergency returns the emergency code in force (nil: none).
func ActiveEmergency(ctx context.Context, q db.Querier) (*Emergency, error) {
	var e Emergency
	err := q.QueryRow(ctx, `SELECT id, shares, threshold, created_at, created_by FROM key_emergency WHERE state='active'`).
		Scan(&e.ID, &e.Shares, &e.Threshold, &e.CreatedAt, &e.CreatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &e, err
}

// ErrWrongEmergency: the shares do not give the emergency code in force.
var ErrWrongEmergency = apperr.Forbidden("these shares do not give the emergency code")

// UseEmergency carries out req (held in tx) without its missing approvals
// and waiting time, when the shares give the emergency code in force. The
// person who asked must have confirmed it; the code is spent with it.
func (r *Registry) UseEmergency(ctx context.Context, tx pgx.Tx, req *Request, texts []string) error {
	if !req.Open() || (req.State == StateOpen && time.Now().After(req.ExpiresAt)) {
		return apperr.Conflict("this request is closed")
	}
	if !req.Confirmed() {
		return apperr.Conflict("the person who asked must confirm the request first")
	}
	var id int64
	var hash []byte
	err := tx.QueryRow(ctx, `SELECT id, hash FROM key_emergency WHERE state='active' FOR UPDATE`).Scan(&id, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.Conflict("there is no emergency code")
	}
	if err != nil {
		return err
	}
	shares := make([]shamir.Share, 0, len(texts))
	for _, t := range texts {
		s, err := shamir.Parse(t)
		if err != nil {
			return apperr.BadRequest("a share is not valid or mistyped")
		}
		shares = append(shares, s)
	}
	secret, err := shamir.Combine(shares)
	if err != nil {
		return apperr.BadRequest("the shares do not belong together, or there are too few")
	}
	sum := sha256.Sum256(secret)
	if len(secret) != EmergencySecretSize || subtle.ConstantTimeCompare(sum[:], hash) != 1 {
		return ErrWrongEmergency
	}
	if _, err := tx.Exec(ctx, `UPDATE key_emergency SET state='used', ended_at=now(), used_by=$2, used_for=$3 WHERE id=$1`, id, principal(ctx), req.ID); err != nil {
		return err
	}
	if err := AppendLog(ctx, tx, EventEmergencyUsed, req.Action, map[string]any{"request": req.ID, "code": id}); err != nil {
		return err
	}
	if err := r.event(ctx, tx, req, "emergency"); err != nil {
		return err
	}
	return r.run(ctx, tx, req)
}

// LogEmergencyFailed notes a use with wrong shares in the key log (in a
// transaction of its own: the use itself is rolled back).
func LogEmergencyFailed(ctx context.Context, tx pgx.Tx, req *Request) error {
	return AppendLog(ctx, tx, EventEmergencyFailed, req.Action, map[string]any{"request": req.ID})
}
