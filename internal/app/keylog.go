package app

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/signature"
)

// keyLogCheckpointEvery: a checkpoint is due when the last one is a day old
// or this many entries came after it (key management K3a).
const keyLogCheckpointEvery = 1000

// checkpointKeyLog seals the newest entry of the key log with the seal key
// when a checkpoint is due (internal/keys/log.go).
func (a *App) checkpointKeyLog(ctx context.Context) error {
	var since int64
	var last *time.Time
	if err := a.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM key_log WHERE seq > COALESCE((SELECT max(seq) FROM key_log_checkpoints), 0)),
		(SELECT max(at) FROM key_log_checkpoints)`).Scan(&since, &last); err != nil {
		return err
	}
	if since == 0 || (last != nil && time.Since(*last) < 24*time.Hour && since < keyLogCheckpointEvery) {
		return nil
	}
	return db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		_, err := a.KeyStore.Checkpoint(ctx, tx, signature.SealKey)
		return err
	})
}
