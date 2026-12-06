package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/keys"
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

// CheckpointKeyLogNow seals the newest entry of the key log now if it is
// newer than the last checkpoint (before stamping on request, so the stamp
// covers the log as it is).
func (a *App) CheckpointKeyLogNow(ctx context.Context) error {
	var since int64
	if err := a.DB.QueryRow(ctx, `SELECT count(*) FROM key_log WHERE seq > COALESCE((SELECT max(seq) FROM key_log_checkpoints), 0)`).Scan(&since); err != nil || since == 0 {
		return err
	}
	return db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		_, err := a.KeyStore.Checkpoint(ctx, tx, signature.SealKey)
		return err
	})
}

// AnchorKeyLog anchors the checkpoints of the key log outside the wiki:
// a time stamp from the time-stamping authority set for the key log
// (key_log.tsa_url; internal/keys/anchor.go) and, when calendars and a
// Bitcoin node are set (key_log.ots), a proof in the Bitcoin block chain
// (internal/keys/anchor_ots.go). An authority's certificate must chain up
// to the system certificates or the trust list of time-stamping
// authorities; the same is asked of its https certificate. Calendars and
// node use the trust list of OpenTimestamps.
func (a *App) AnchorKeyLog(ctx context.Context) error {
	var errs []error
	if url := a.Config.Get().KeyLog.TSA; url != "" {
		pool, err := a.TSAPool(ctx)
		if err == nil {
			_, err = keys.AnchorCheckpoints(ctx, a.DB, httpsClient(pool), url, pool)
		}
		errs = append(errs, err)
	}
	if o := a.Config.Get().KeyLog.OTS; o.Enabled() {
		node, err := a.BitcoinNode(ctx)
		if err == nil {
			var pool *x509.CertPool
			if pool, err = a.otsPool(ctx); err == nil {
				_, err = keys.AnchorOTS(ctx, a.DB, httpsClient(pool), o.Calendars, node)
			}
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// BitcoinNode is the node OpenTimestamps proofs are checked against (nil
// when none is set).
func (a *App) BitcoinNode(ctx context.Context) (*keys.BitcoinNode, error) {
	o := a.Config.Get().KeyLog.OTS
	if o.BitcoinRPC == "" {
		return nil, nil
	}
	pool, err := a.otsPool(ctx)
	if err != nil {
		return nil, err
	}
	return &keys.BitcoinNode{URL: o.BitcoinRPC, User: o.BitcoinUser, Password: o.BitcoinPassword,
		Chain: o.Chain(), Client: httpsClient(pool)}, nil
}

// TSAPool is what a time-stamping authority must chain up to: the system
// certificates plus the trust list of time-stamping authorities.
func (a *App) TSAPool(ctx context.Context) (*x509.CertPool, error) {
	pool, err := keys.TrustPool(ctx, a.DB, keys.TrustTSA)
	if err != nil || pool != nil {
		return pool, err
	}
	return x509.SystemCertPool()
}

// otsPool: the system certificates plus the trust list of OpenTimestamps.
func (a *App) otsPool(ctx context.Context) (*x509.CertPool, error) {
	pool, err := keys.TrustPool(ctx, a.DB, keys.TrustOTS)
	if err != nil || pool != nil {
		return pool, err
	}
	return x509.SystemCertPool()
}

// httpsClient trusts pool and follows no redirects (an answer must come
// from the address that is set).
func httpsClient(pool *x509.CertPool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
