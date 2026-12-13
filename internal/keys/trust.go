package keys

// Trust lists (key management K2d): per purpose – the mail server, the
// directory server, S/MIME certificates of others – the certificate
// authorities the wiki trusts in addition to those of the system. Adding
// or removing one is a critical action with a policy of its own ("k of n"
// or a fixed order, approvals.go), so nobody slips in an authority alone.
// A certificate authority in config.yaml or a plugin setting still works
// while the list of its purpose is empty, with a warning that it is not
// approved; once the list has entries, the list counts.

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// EventTrust is the event of the key log when a trust list changes.
const EventTrust = "trust"

// TrustPrefix starts the action that changes the trust list of a purpose.
const TrustPrefix = "core.keys.trust."

// TrustAction is the critical action that changes the list of purpose.
func TrustAction(purpose string) string { return TrustPrefix + purpose }

// MaxAnchorBytes bounds the PEM text of one certificate.
const MaxAnchorBytes = 64 << 10

// TrustPurpose is a purpose with a trust list.
type TrustPurpose struct {
	ID    string `json:"id"`    // e.g. core.mail, auth.ldap, signature.smime
	Owner string `json:"owner"` // core or the plugin
	Label string `json:"label"` // text key
	// OnChange runs in the transaction of a change of the list with the
	// new pool (nil: the list is empty), e.g. to rate certificates again.
	OnChange func(ctx context.Context, tx pgx.Tx, pool *x509.CertPool) error `json:"-"`
}

// Anchor is a trusted certificate authority of a list.
type Anchor struct {
	ID          int64     `json:"id"`
	Purpose     string    `json:"purpose"`
	Fingerprint string    `json:"fingerprint"` // hex SHA-256 of the certificate
	Subject     string    `json:"subject"`
	NotAfter    time.Time `json:"not_after"`
	AddedAt     time.Time `json:"added_at"`
	AddedBy     *int64    `json:"added_by,omitempty"`
	PEM         string    `json:"pem"`
}

// trustParams are the parameters of a change: add the certificate in PEM
// or remove the one with the fingerprint.
type trustParams struct {
	Add         string `json:"add,omitempty"`
	Remove      string `json:"remove,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"` // of Add, filled in by Check
	Subject     string `json:"subject,omitempty"`
}

// parseAnchor reads one CA certificate from PEM.
func parseAnchor(text string) (*x509.Certificate, error) {
	if len(text) > MaxAnchorBytes {
		return nil, apperr.BadRequest("the certificate is too large")
	}
	b, rest := pem.Decode([]byte(strings.TrimSpace(text)))
	if b == nil || b.Type != "CERTIFICATE" || len(strings.TrimSpace(string(rest))) > 0 {
		return nil, apperr.BadRequest("give exactly one certificate in PEM form")
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return nil, apperr.BadRequest("the certificate cannot be read")
	}
	if !c.IsCA || !c.BasicConstraintsValid {
		return nil, apperr.BadRequest("only certificates of a certificate authority can be trusted")
	}
	if time.Now().After(c.NotAfter) {
		return nil, apperr.BadRequest("the certificate has expired")
	}
	return c, nil
}

func fingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return hex.EncodeToString(sum[:])
}

// RegisterTrustPurpose adds a purpose with a trust list (a purpose of the
// owner: core.… for the core, else beginning with the plugin id) and makes
// changing its list a critical action.
func (r *Registry) RegisterTrustPurpose(p TrustPurpose) error {
	if p.Owner == "" || (p.Owner == "core" && !strings.HasPrefix(p.ID, "core.")) ||
		(p.Owner != "core" && p.ID != p.Owner && !strings.HasPrefix(p.ID, p.Owner+".")) {
		return ErrNotOwner
	}
	r.mu.Lock()
	r.trust = append(r.trust, p)
	r.mu.Unlock()
	purpose, onChange := p.ID, p.OnChange
	changed := func(ctx context.Context, tx pgx.Tx) error {
		if onChange == nil {
			return nil
		}
		pool, err := TrustPool(ctx, tx, purpose)
		if err != nil {
			return err
		}
		return onChange(ctx, tx, pool)
	}
	r.RegisterAction(TrustAction(purpose), Action{
		Check: func(ctx context.Context, q db.Querier, raw json.RawMessage) (json.RawMessage, error) {
			var in trustParams
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, apperr.BadRequest("invalid parameters")
			}
			switch {
			case in.Add != "" && in.Remove == "":
				c, err := parseAnchor(in.Add)
				if err != nil {
					return nil, err
				}
				return json.Marshal(trustParams{Add: strings.TrimSpace(in.Add), Fingerprint: fingerprint(c), Subject: c.Subject.String()})
			case in.Remove != "" && in.Add == "":
				var exists bool
				if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM key_trust_anchors WHERE purpose=$1 AND fingerprint=$2)`, purpose, in.Remove).Scan(&exists); err != nil {
					return nil, err
				}
				if !exists {
					return nil, apperr.NotFound("certificate")
				}
				return json.Marshal(trustParams{Remove: in.Remove})
			}
			return nil, apperr.BadRequest("add a certificate or remove one")
		},
		Run: func(ctx context.Context, tx pgx.Tx, req *Request) error {
			var in trustParams
			if err := json.Unmarshal(req.Params, &in); err != nil {
				return err
			}
			if in.Remove != "" {
				if _, err := tx.Exec(ctx, `DELETE FROM key_trust_anchors WHERE purpose=$1 AND fingerprint=$2`, purpose, in.Remove); err != nil {
					return err
				}
				if err := AppendLog(ctx, tx, EventTrust, purpose, map[string]any{"request": req.ID, "removed": in.Remove}); err != nil {
					return err
				}
				return changed(ctx, tx)
			}
			c, err := parseAnchor(in.Add)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO key_trust_anchors(purpose, fingerprint, subject, not_after, pem, added_by, request_id)
				VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (purpose, fingerprint) DO NOTHING`,
				purpose, fingerprint(c), c.Subject.String(), c.NotAfter, in.Add, req.RequestedBy, req.ID); err != nil {
				return err
			}
			if err := AppendLog(ctx, tx, EventTrust, purpose, map[string]any{"request": req.ID, "added": fingerprint(c), "subject": c.Subject.String()}); err != nil {
				return err
			}
			return changed(ctx, tx)
		},
	})
	return nil
}

// TrustPurposes lists the purposes with a trust list, sorted.
func (r *Registry) TrustPurposes() []TrustPurpose {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := slices.Clone(r.trust)
	slices.SortFunc(out, func(a, b TrustPurpose) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Anchors returns the trusted authorities of purpose ("": of all).
func Anchors(ctx context.Context, q db.Querier, purpose string) ([]Anchor, error) {
	rows, err := q.Query(ctx, `SELECT id, purpose, fingerprint, subject, not_after, added_at, added_by, pem FROM key_trust_anchors
		WHERE $1 = '' OR purpose = $1 ORDER BY purpose, subject, id`, purpose)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Anchor, error) {
		var a Anchor
		err := row.Scan(&a.ID, &a.Purpose, &a.Fingerprint, &a.Subject, &a.NotAfter, &a.AddedAt, &a.AddedBy, &a.PEM)
		return a, err
	})
}

// TrustPool returns the certificates of the system plus the list of
// purpose, or nil when the list is empty (then the caller may use a
// certificate authority from its settings, with a warning).
func TrustPool(ctx context.Context, q db.Querier, purpose string) (*x509.CertPool, error) {
	as, err := Anchors(ctx, q, purpose)
	if err != nil || len(as) == 0 {
		return nil, err
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	for _, a := range as {
		if !pool.AppendCertsFromPEM([]byte(a.PEM)) {
			return nil, fmt.Errorf("keys: a certificate of the trust list %s cannot be read", purpose)
		}
	}
	return pool, nil
}

// TrustItems lists the trusted authorities of all lists in the inventory
// (certificates of others: nothing secret; the light by their method).
func (r *Registry) TrustItems(ctx context.Context, q db.Querier) ([]Item, error) {
	as, err := Anchors(ctx, q, "")
	if err != nil {
		return nil, err
	}
	labels := map[string]string{}
	for _, p := range r.TrustPurposes() {
		labels[p.ID] = p.Label
	}
	now := time.Now()
	out := make([]Item, 0, len(as))
	for _, a := range as {
		b, _ := pem.Decode([]byte(a.PEM))
		if b == nil {
			continue
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			continue
		}
		alg, light := CertificateFacts(c, false, now)
		added, expires := a.AddedAt, a.NotAfter
		out = append(out, Item{ID: "core/trust:" + a.Purpose + ":" + a.Fingerprint[:16], Kind: "certificate", Purpose: labels[a.Purpose],
			Algorithm: alg, Store: StoreNone, Protected: true, Created: &added, Expires: &expires, Light: light})
	}
	return out, nil
}

// ConfigCAItem is the inventory entry of a certificate authority taken
// from a setting (config.yaml or a plugin setting): not approved while
// the list of its purpose is empty, ignored once the list has entries.
func ConfigCAItem(id, purposeLabel string, listed bool) Item {
	it := Item{ID: id, Kind: "certificate", Purpose: purposeLabel, Store: StoreConfig, Protected: true, Light: Yellow, Advice: "keys.advice.unapproved_ca"}
	if listed {
		it.Advice = "keys.advice.ignored_ca"
	}
	return it
}
