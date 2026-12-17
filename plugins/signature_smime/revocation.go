package signature_smime

import (
	"context"
	"crypto/x509"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/netguard"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// Revocation of the stored certificates (key management K2c): a background
// job asks the issuer whether a certificate was taken back – its revocation
// list first, else its OCSP server – when the last answer runs out (at
// most once an hour, at least once a day). A revoked certificate never
// signs again (e-mails, seal) and is red in the key inventory; its owners
// (the administrators for the organisation, the person for a personal one)
// hear about it once, in the transaction that stores the answer.

// LimitRevocationMB bounds a revocation list or OCSP answer.
const LimitRevocationMB = "signature.smime.revocation_mb"

// revocationBatch bounds the certificates of one run (the next run goes on).
const revocationBatch = 50

// checker builds the revocation checker with the settings of the site:
// internal addresses only when allowed (the addresses come from certificates).
func (p *Plugin) checker() keys.RevocationChecker {
	return keys.RevocationChecker{
		Client:   netguard.Client(nil, p.settings().RevocationPrivate, 20*time.Second),
		MaxBytes: p.host.Limit(LimitRevocationMB) << 20,
	}
}

// checkRevocations checks the certificates whose last answer ran out.
func (p *Plugin) checkRevocations(ctx context.Context) error {
	now := p.now()
	rows, err := p.host.DB.Query(ctx, `SELECT id FROM plugin_smime_certs
		WHERE not_after > $1 AND (revocation_next IS NULL OR revocation_next <= $1) ORDER BY revocation_next NULLS FIRST, id LIMIT $2`, now, revocationBatch)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := p.checkRevocationOf(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// checkRevocationOf checks one certificate now and stores the answer.
func (p *Plugin) checkRevocationOf(ctx context.Context, id int64) error {
	var (
		chain  string
		userID *int64
		label  string
	)
	if err := p.host.DB.QueryRow(ctx, `SELECT chain, user_id, label FROM plugin_smime_certs WHERE id=$1`, id).Scan(&chain, &userID, &label); err != nil {
		return err
	}
	now := p.now()
	cert, parents, err := parseChainPEM(chain)
	if err != nil {
		return fmt.Errorf("certificate %d: %w", id, err)
	}
	issuer := parentOf(cert, parents)
	r := p.checker().Check(ctx, cert, issuer, now)
	// check again when the answer runs out, at least daily, at most hourly
	next := r.Next
	if next.After(now.Add(24 * time.Hour)) {
		next = now.Add(24 * time.Hour)
	}
	if next.Before(now.Add(time.Hour)) {
		next = now.Add(time.Hour)
	}
	return pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		// a revocation is final: a later "unknown" (the list cannot be
		// fetched) never makes the certificate sign again
		tag, err := tx.Exec(ctx, `UPDATE plugin_smime_certs SET revocation = CASE WHEN revocation = 'revoked' THEN 'revoked' ELSE $2 END,
			revocation_source=$3, revocation_reason=$4, revoked_at = COALESCE(revoked_at, $5), revocation_checked=$6, revocation_next=$7 WHERE id=$1`,
			id, r.Status, r.Source, r.Reason, r.RevokedAt, now, next)
		if err != nil || tag.RowsAffected() == 0 || r.Status != keys.RevocationRevoked {
			return err
		}
		// tell the owners once
		tag, err = tx.Exec(ctx, `UPDATE plugin_smime_certs SET revoked_noted=true WHERE id=$1 AND NOT revoked_noted`, id)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		var ref string
		if err := tx.QueryRow(ctx, `SELECT k.name || '@' || k.version FROM plugin_smime_certs c JOIN keys k ON k.id = c.key_id WHERE c.id=$1`, id).Scan(&ref); err != nil {
			return err
		}
		if err := keys.AppendLog(ctx, tx, keys.EventRevoked, ref, map[string]any{"source": r.Source, "revoked_at": r.RevokedAt}); err != nil {
			return err
		}
		var to []int64
		link := "/app/admin/smime"
		if userID != nil {
			to, link = []int64{*userID}, "/app/profile#ew-smime"
		} else if to, err = adminIDs(ctx, tx); err != nil {
			return err
		}
		params := map[string]string{"label": label, "date": r.RevokedAt.UTC().Format("2006-01-02")}
		if _, err := p.host.Notify.SendQ(ctx, tx, to, notify.Message{Kind: ID + ".expiry", EntityType: "smime_cert", EntityID: id, Link: link,
			Text: func(lang string) (string, string) {
				return p.host.T(ctx, lang, "signature.smime.revoked_title", params), p.host.T(ctx, lang, "signature.smime.revoked_body", params)
			}}); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "signature.smime.cert_revoked", "smime_cert", id, nil, map[string]any{"source": r.Source, "revoked_at": r.RevokedAt})
	})
}

// parentOf returns the certificate in parents that issued cert (nil if the
// chain does not hold it).
func parentOf(cert *x509.Certificate, parents []*x509.Certificate) *x509.Certificate {
	for _, c := range parents {
		if cert.CheckSignatureFrom(c) == nil {
			return c
		}
	}
	return nil
}
