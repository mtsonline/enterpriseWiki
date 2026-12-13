// Package signature_smime signs outgoing e-mails with S/MIME (RFC 8551):
// certificates of the organisation for the senders of the wiki and personal
// certificates for e-mails sent in the name of a person. It warns before
// certificates expire and can seal signature evidence additionally with the
// certificate of the organisation.
//
// Settings (plugin_settings."signature.smime"):
//
//	mail_signing:  sign e-mails when a certificate fits the sender (default true)
//	on_expired:    "unsigned" (default) or "hold": what happens to e-mails of a
//	               sender whose certificates have all expired
//	personal:      people may upload their own certificate (default true)
//	seal_evidence: seal signature evidence with the certificate of the
//	               organisation marked "seal" (default false)
package signature_smime

import (
	"context"
	"crypto"
	"crypto/x509"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

//go:embed plugin.json
var manifest []byte

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed locales/*.json
var locales embed.FS

// ID is the plugin id.
const ID = "signature.smime"

// Plugin is the S/MIME plugin.
type Plugin struct {
	host *coreplugin.Host
	now  func() time.Time
}

func init() {
	coreplugin.Register(&Plugin{})
	notify.RegisterKind(ID+".expiry", "signature.smime.notify_expiry")
}

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Setup registers the signer of e-mails, the seal, the routes and the
// check of expiring certificates. Every site gets its own instance.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("certificates", "plugin_smime_certs.user_id:own", "plugin_smime_certs.created_by")
	q := &Plugin{host: host, now: time.Now}
	host.Mail.SetSigner(q)
	host.Signatures.SetCMSSealer(q.seal)
	q.routes()
	// the trust list for the certificates of the organisation and of people
	host.RegisterTrustPurpose("keys.trust.signature.smime", q.rateTrust)
	host.RegisterWorker("expiry", 6*time.Hour, q.checkExpiry)
	host.RegisterWorker("revocation", time.Hour, q.checkRevocations)
	host.RegisterKeys(q.inventory)
	return nil
}

// ---------------------------------------------------------------- settings

// Settings are the S/MIME settings of a site.
type Settings struct {
	MailSigning  bool   `json:"mail_signing"`
	OnExpired    string `json:"on_expired"` // unsigned | hold
	Personal     bool   `json:"personal"`
	SealEvidence bool   `json:"seal_evidence"`
	// RevocationPrivate: revocation lists and OCSP servers may be at
	// internal addresses (an authority of the organisation); off by default,
	// because the addresses come from uploaded certificates
	RevocationPrivate bool `json:"revocation_private"`
}

func (p *Plugin) settings() Settings {
	s := p.host.Settings()
	b := func(k string, def bool) bool {
		if v, ok := s[k].(bool); ok {
			return v
		}
		return def
	}
	out := Settings{MailSigning: b("mail_signing", true), Personal: b("personal", true), SealEvidence: b("seal_evidence", false), OnExpired: "unsigned",
		RevocationPrivate: b("revocation_private", false)}
	if v, _ := s["on_expired"].(string); v == "hold" {
		out.OnExpired = "hold"
	}
	return out
}

// ---------------------------------------------------------------- keys

// loaded is a certificate ready to sign.
type loaded struct {
	id      int64
	userID  *int64
	cert    *x509.Certificate
	parents []*x509.Certificate
	key     crypto.Signer
}

// load prepares certificate id for signing: its chain, and a signer of the
// key store (the private key stays in the store, see internal/keys).
func (p *Plugin) load(ctx context.Context, q db.Querier, id int64, userID *int64, chain string, keyID int64) (*loaded, error) {
	cert, parents, err := parseChainPEM(chain)
	if err != nil {
		return nil, fmt.Errorf("certificate %d: %w", id, err)
	}
	signer, err := p.host.OwnKeys().Signer(ctx, q, keyID, p.now())
	if err != nil {
		return nil, fmt.Errorf("certificate %d: %w", id, err)
	}
	return &loaded{id: id, userID: userID, cert: cert, parents: parents, key: signer}, nil
}

// ---------------------------------------------------------------- e-mail

// SignDetached implements mail.Signer: a valid personal certificate of the
// person who owns the sender address (confirmed address) comes first, then
// one of the organisation. The newest valid certificate wins, so a renewed
// certificate takes over at the start of its validity.
func (p *Plugin) SignDetached(ctx context.Context, from string, msgID int64, content []byte) ([]byte, error) {
	if !p.host.Active() {
		return nil, nil
	}
	st := p.settings()
	if !st.MailSigning {
		return nil, nil
	}
	from = strings.ToLower(strings.TrimSpace(from))
	now := p.now()
	pick := func(personal bool) (*loaded, error) {
		var (
			id     int64
			userID *int64
			chain  string
			key    int64
		)
		sql := `SELECT c.id, c.user_id, c.chain, c.key_id FROM plugin_smime_certs c WHERE c.user_id IS NULL AND c.sign_mail
			AND $1 = ANY(c.emails) AND c.not_before <= $2 AND c.not_after > $2 AND c.revocation <> 'revoked' ORDER BY c.not_before DESC, c.id DESC LIMIT 1`
		if personal {
			sql = `SELECT c.id, c.user_id, c.chain, c.key_id FROM plugin_smime_certs c JOIN users u ON u.id = c.user_id
				WHERE c.sign_mail AND $1 = ANY(c.emails) AND c.not_before <= $2 AND c.not_after > $2 AND c.revocation <> 'revoked' AND NOT u.disabled
				AND EXISTS (SELECT 1 FROM user_emails e WHERE e.user_id = u.id AND e.email = $1 AND e.verified)
				ORDER BY c.not_before DESC, c.id DESC LIMIT 1`
		}
		err := p.host.DB.QueryRow(ctx, sql, from, now).Scan(&id, &userID, &chain, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return p.load(ctx, p.host.DB, id, userID, chain, key)
	}
	var (
		c   *loaded
		err error
	)
	if st.Personal {
		if c, err = pick(true); err != nil {
			return nil, err
		}
	}
	if c == nil {
		if c, err = pick(false); err != nil {
			return nil, err
		}
	}
	if c == nil {
		// no valid certificate: held only when one for this sender has expired
		// or was revoked
		var expired bool
		if err := p.host.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_smime_certs WHERE sign_mail AND $1 = ANY(emails)
			AND (not_after <= $2 OR revocation = 'revoked') AND ($3 OR user_id IS NULL))`, from, now, st.Personal).Scan(&expired); err != nil {
			return nil, err
		}
		if expired && st.OnExpired == "hold" {
			return nil, fmt.Errorf("%w: the S/MIME certificate of %s has expired", mail.ErrHold, from)
		}
		return nil, nil
	}
	sig, err := signDetached(content, c.cert, c.key, c.parents)
	if err != nil {
		return nil, err
	}
	if c.userID != nil {
		// every use of a personal key is recorded
		_ = audit.Log(ctx, p.host.DB, "signature.smime.mail_signed", "mail", msgID, nil,
			map[string]any{"certificate": c.id, "user_id": *c.userID, "from": from})
	}
	return sig, nil
}

// ---------------------------------------------------------------- seal

// seal implements signature.CMSSealer with the newest valid certificate of
// the organisation marked "seal".
func (p *Plugin) seal(ctx context.Context, q db.Querier, msg []byte) ([]byte, error) {
	if !p.host.Active() || !p.settings().SealEvidence {
		return nil, nil
	}
	var (
		id    int64
		chain string
		key   int64
	)
	err := q.QueryRow(ctx, `SELECT id, chain, key_id FROM plugin_smime_certs WHERE user_id IS NULL AND seal
		AND not_before <= $1 AND not_after > $1 AND revocation <> 'revoked' ORDER BY not_before DESC, id DESC LIMIT 1`, p.now()).Scan(&id, &chain, &key)
	if errors.Is(err, pgx.ErrNoRows) {
		p.host.Log.Warn("S/MIME seal of signature evidence is on, but no valid certificate is marked for it")
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c, err := p.load(ctx, q, id, nil, chain, key)
	if err != nil {
		return nil, err
	}
	return signDetached(msg, c.cert, c.key, c.parents)
}
