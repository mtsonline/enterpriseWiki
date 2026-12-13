package keys

// The backup of the key file of the vault (key management K4b). Making a
// backup is a critical action (ActionBackup, under its own policy): the
// backup opens every secret of the wiki. Once the request is approved, the
// person who asked makes the backup, once and within the validity of
// requests: wrapped with a recovery password (secrets.SealBackup) or split
// into printed shares (internal/shamir). The wiki keeps when, by whom, the
// form and the fingerprint of the keys (table key_backups), never the
// backup. A test run opens a backup only in memory and checks that it holds
// the keys in use.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
	"github.com/mtsonline/enterprisewiki/internal/shamir"
)

// ActionBackup makes a backup of the key file of the vault.
const ActionBackup = "core.keys.backup"

// Forms of a backup.
const (
	BackupPassword = "password"
	BackupShares   = "shares"
)

// Events of the key log for backups.
const (
	EventBackupMade       = "backup_made"
	EventBackupTested     = "backup_tested"
	EventBackupTestFailed = "backup_test_failed"
)

// Backup describes a backup that was made (never the backup itself).
type Backup struct {
	ID          int64      `json:"id"`
	RequestID   int64      `json:"request_id"`
	Form        string     `json:"form"`
	Shares      *int       `json:"shares,omitempty"`
	Threshold   *int       `json:"threshold,omitempty"`
	Fingerprint string     `json:"fingerprint"`
	CreatedAt   time.Time  `json:"created_at"`
	CreatedBy   int64      `json:"created_by"`
	TestedAt    *time.Time `json:"tested_at,omitempty"`
}

// backupParams are the parameters of ActionBackup.
type backupParams struct {
	Form      string `json:"form"`
	Shares    int    `json:"shares,omitempty"`
	Threshold int    `json:"threshold,omitempty"`
}

// RegisterBackupAction makes a backup of the key file a critical action.
// here reports whether backups are made here (the key file belongs to the
// instance: its first site); maxShares is a limit of the expert settings.
func (r *Registry) RegisterBackupAction(here func() bool, maxShares func() int) {
	r.RegisterAction(ActionBackup, Action{
		Check: func(ctx context.Context, q db.Querier, raw json.RawMessage) (json.RawMessage, error) {
			if !here() {
				return nil, apperr.Forbidden("the key file belongs to the whole instance: back it up in the site main")
			}
			var in backupParams
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, apperr.BadRequest("invalid parameters")
			}
			switch in.Form {
			case BackupPassword:
				in.Shares, in.Threshold = 0, 0
			case BackupShares:
				if in.Threshold < 2 || in.Threshold > in.Shares || in.Shares > maxShares() {
					return nil, apperr.BadRequest("a backup in shares needs 2 to %d shares, of which at least 2 give it back", maxShares())
				}
			default:
				return nil, apperr.BadRequest("the form of a backup is password or shares")
			}
			return json.Marshal(in)
		},
		// approved: the person who asked makes the backup (MakeBackup)
		Run: func(context.Context, pgx.Tx, *Request) error { return nil },
	})
}

// LastBackup returns the newest backup (nil: none yet).
func LastBackup(ctx context.Context, q db.Querier) (*Backup, error) {
	var b Backup
	err := q.QueryRow(ctx, `SELECT id, request_id, form, shares, threshold, fingerprint, created_at, created_by, tested_at
		FROM key_backups ORDER BY created_at DESC, id DESC LIMIT 1`).
		Scan(&b.ID, &b.RequestID, &b.Form, &b.Shares, &b.Threshold, &b.Fingerprint, &b.CreatedAt, &b.CreatedBy, &b.TestedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &b, err
}

// ReadyBackup is an approved request for a backup the person may make now.
type ReadyBackup struct {
	RequestID int64     `json:"request_id"`
	Form      string    `json:"form"`
	Shares    int       `json:"shares,omitempty"`
	Threshold int       `json:"threshold,omitempty"`
	Until     time.Time `json:"until"`
}

// ReadyBackups lists the approved requests of uid for a backup that is not
// made yet and still valid (at most 20).
func ReadyBackups(ctx context.Context, q db.Querier, uid int64, valid time.Duration) ([]ReadyBackup, error) {
	rows, err := q.Query(ctx, `SELECT r.id, r.params, r.finished_at FROM key_requests r
		WHERE r.action=$1 AND r.state='done' AND r.requested_by=$2 AND r.finished_at > now() - make_interval(secs => $3)
		AND NOT EXISTS (SELECT 1 FROM key_backups b WHERE b.request_id=r.id) ORDER BY r.finished_at DESC LIMIT 20`, ActionBackup, uid, valid.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReadyBackup{}
	for rows.Next() {
		var id int64
		var raw []byte
		var finished time.Time
		if err := rows.Scan(&id, &raw, &finished); err != nil {
			return nil, err
		}
		var in backupParams
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		out = append(out, ReadyBackup{RequestID: id, Form: in.Form, Shares: in.Shares, Threshold: in.Threshold, Until: finished.Add(valid)})
	}
	return out, rows.Err()
}

// MadeBackup is a backup made now: the file (form password) or the shares,
// shown once.
type MadeBackup struct {
	Backup Backup   `json:"backup"`
	File   string   `json:"file,omitempty"`
	Shares []string `json:"shares,omitempty"`
}

// MakeBackup makes the backup of the approved request req (held in tx):
// only by the person who asked, once, within valid after the approval.
// password (form password) must have at least minPassword characters.
func MakeBackup(ctx context.Context, tx pgx.Tx, req *Request, box *secrets.Box, password string, minPassword int, valid time.Duration) (*MadeBackup, error) {
	uid := principal(ctx)
	if req.Action != ActionBackup || req.State != StateDone || req.FinishedAt == nil {
		return nil, apperr.Conflict("this request does not allow a backup (yet)")
	}
	if req.RequestedBy != uid {
		return nil, apperr.Forbidden("only the person who asked makes the backup")
	}
	if time.Since(*req.FinishedAt) > valid {
		return nil, apperr.Conflict("the approval of this backup is no longer valid: ask again")
	}
	var in backupParams
	if err := json.Unmarshal(req.Params, &in); err != nil {
		return nil, err
	}
	if in.Form == BackupPassword && utf8.RuneCountInString(password) < minPassword {
		return nil, apperr.BadRequest("the recovery password needs at least %d characters", minPassword)
	}
	material, err := box.Material()
	if err != nil {
		return nil, apperr.Conflict("there is no key file of the secrets to back up (mode plain)")
	}
	fp := secrets.FingerprintOf(material)
	out := &MadeBackup{}
	var shares, threshold *int
	switch in.Form {
	case BackupPassword:
		file, err := secrets.SealBackup(material, password, time.Now())
		if err != nil {
			return nil, err
		}
		out.File = string(file)
	case BackupShares:
		parts, err := shamir.Split(material, in.Shares, in.Threshold, rand.Reader)
		if err != nil {
			return nil, err
		}
		for _, p := range parts {
			out.Shares = append(out.Shares, p.String())
		}
		shares, threshold = &in.Shares, &in.Threshold
	}
	// once per request: a second try finds the row of the first
	b := &out.Backup
	err = tx.QueryRow(ctx, `INSERT INTO key_backups(request_id, form, shares, threshold, fingerprint, created_by)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (request_id) DO NOTHING
		RETURNING id, request_id, form, shares, threshold, fingerprint, created_at, created_by`, req.ID, in.Form, shares, threshold, fp, uid).
		Scan(&b.ID, &b.RequestID, &b.Form, &b.Shares, &b.Threshold, &b.Fingerprint, &b.CreatedAt, &b.CreatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.Conflict("the backup of this request was made already")
	}
	if err != nil {
		return nil, err
	}
	if err := AppendLog(ctx, tx, EventBackupMade, ActionBackup, map[string]any{"request": req.ID, "form": in.Form, "fingerprint": fp}); err != nil {
		return nil, err
	}
	return out, nil
}

// BackupMaterial reads the keys out of a backup: a file with its recovery
// password, or shares.
func BackupMaterial(file, password string, shareTexts []string) ([]byte, error) {
	if file != "" {
		m, err := secrets.OpenBackup([]byte(file), password)
		if err != nil {
			return nil, apperr.BadRequest("%v", err)
		}
		return m, nil
	}
	parts := make([]shamir.Share, 0, len(shareTexts))
	for _, t := range shareTexts {
		s, err := shamir.Parse(t)
		if err != nil {
			return nil, apperr.BadRequest("a share is not valid or mistyped")
		}
		parts = append(parts, s)
	}
	m, err := shamir.Combine(parts)
	if err != nil || len(m) != secrets.MaterialSize {
		return nil, apperr.BadRequest("the shares do not belong together, or there are too few")
	}
	return m, nil
}

// ErrOtherKeys: a backup holds other keys than the key file in use.
var ErrOtherKeys = apperr.Conflict("the backup holds other keys than the key file in use")

// TestBackup checks that material holds the keys in use; nothing is
// changed but the note of the test run, in the key log and on the backups
// of these keys. A failed test run returns ErrOtherKeys and is noted by
// LogBackupTestFailed in a transaction of its own.
func TestBackup(ctx context.Context, tx pgx.Tx, box *secrets.Box, material []byte) error {
	fp := secrets.FingerprintOf(material)
	if err := box.Matches(material); err != nil {
		return ErrOtherKeys
	}
	if _, err := tx.Exec(ctx, `UPDATE key_backups SET tested_at=now() WHERE fingerprint=$1`, fp); err != nil {
		return err
	}
	return AppendLog(ctx, tx, EventBackupTested, ActionBackup, map[string]any{"fingerprint": fp})
}

// LogBackupTestFailed notes a failed test run in the key log.
func LogBackupTestFailed(ctx context.Context, tx pgx.Tx, material []byte) error {
	return AppendLog(ctx, tx, EventBackupTestFailed, ActionBackup, map[string]any{"fingerprint": secrets.FingerprintOf(material)})
}
