package keys

// Revocation of certificates (key management K2c): whether the authority
// that issued a certificate has taken it back. Revocation lists (CRL) come
// first, because many authorities stop offering OCSP; OCSP is asked when a
// certificate names no CRL. Every answer must be signed by the issuer;
// anything that cannot be checked is "unknown", never "good".

import (
	"bytes"
	"context"
	"crypto"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/crypto/ocsp"
)

// The states of a revocation check.
const (
	RevocationGood    = "good"
	RevocationRevoked = "revoked"
	RevocationUnknown = "unknown"
)

// Revocation is the result of a check.
type Revocation struct {
	Status string // RevocationGood, RevocationRevoked or RevocationUnknown
	// Source says how it was checked: "crl", "ocsp" or "" (not possible).
	Source string
	// RevokedAt: when the authority took it back (revoked only).
	RevokedAt *time.Time
	// Next: when to check again at the latest (the next update the
	// answer names, bounded by the caller).
	Next time.Time
	// Reason explains an unknown result (for the log and the inventory).
	Reason string
}

// RevocationChecker fetches revocation lists and OCSP answers.
type RevocationChecker struct {
	// Client must refuse internal addresses unless the operator allowed
	// them (netguard.Client): the addresses come from certificates.
	Client *http.Client
	// MaxBytes bounds a revocation list or an OCSP answer.
	MaxBytes int64
}

// Check asks whether cert, issued by issuer, is revoked at now.
func (rc RevocationChecker) Check(ctx context.Context, cert, issuer *x509.Certificate, now time.Time) Revocation {
	if issuer == nil {
		return Revocation{Status: RevocationUnknown, Next: now.Add(24 * time.Hour), Reason: "no issuing certificate in the chain"}
	}
	var reasons []string
	for _, u := range cert.CRLDistributionPoints {
		r, err := rc.crl(ctx, u, cert, issuer, now)
		if err == nil {
			return r
		}
		reasons = append(reasons, err.Error())
	}
	for _, u := range cert.OCSPServer {
		r, err := rc.ocsp(ctx, u, cert, issuer, now)
		if err == nil {
			return r
		}
		reasons = append(reasons, err.Error())
	}
	reason := "the certificate names no revocation list and no OCSP server"
	if len(reasons) > 0 {
		reason = errors.Join(errorsOf(reasons)...).Error()
	}
	return Revocation{Status: RevocationUnknown, Next: now.Add(6 * time.Hour), Reason: reason}
}

func errorsOf(s []string) []error {
	out := make([]error, len(s))
	for i, x := range s {
		out[i] = errors.New(x)
	}
	return out
}

// fetch asks u (http or https only) with the size bound.
func (rc RevocationChecker) fetch(ctx context.Context, method, u string, body []byte, contentType string) ([]byte, error) {
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" || pu.User != nil {
		return nil, fmt.Errorf("%q: only http and https addresses are used", u)
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, pu.String(), rd)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := rc.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", pu.Redacted(), err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", pu.Redacted(), res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, rc.MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", pu.Redacted(), err)
	}
	if int64(len(b)) > rc.MaxBytes {
		return nil, fmt.Errorf("%s: larger than %d bytes", pu.Redacted(), rc.MaxBytes)
	}
	return b, nil
}

// crl checks cert against the revocation list at u.
func (rc RevocationChecker) crl(ctx context.Context, u string, cert, issuer *x509.Certificate, now time.Time) (Revocation, error) {
	b, err := rc.fetch(ctx, http.MethodGet, u, nil, "")
	if err != nil {
		return Revocation{}, err
	}
	rl, err := x509.ParseRevocationList(b)
	if err != nil {
		return Revocation{}, fmt.Errorf("%s: no revocation list: %w", u, err)
	}
	// only a list the issuer signed counts, and only while it is current
	if err := rl.CheckSignatureFrom(issuer); err != nil {
		return Revocation{}, fmt.Errorf("%s: not signed by the issuer: %w", u, err)
	}
	if !rl.NextUpdate.IsZero() && rl.NextUpdate.Before(now) {
		return Revocation{}, fmt.Errorf("%s: the list is out of date (next update %s)", u, rl.NextUpdate.UTC().Format(time.RFC3339))
	}
	next := rl.NextUpdate
	if next.IsZero() {
		next = now.Add(24 * time.Hour)
	}
	for _, e := range rl.RevokedCertificateEntries {
		if e.SerialNumber != nil && e.SerialNumber.Cmp(cert.SerialNumber) == 0 {
			at := e.RevocationTime
			return Revocation{Status: RevocationRevoked, Source: "crl", RevokedAt: &at, Next: next}, nil
		}
	}
	return Revocation{Status: RevocationGood, Source: "crl", Next: next}, nil
}

// ocsp asks the OCSP server at u.
func (rc RevocationChecker) ocsp(ctx context.Context, u string, cert, issuer *x509.Certificate, now time.Time) (Revocation, error) {
	req, err := ocsp.CreateRequest(cert, issuer, &ocsp.RequestOptions{Hash: crypto.SHA256})
	if err != nil {
		return Revocation{}, err
	}
	b, err := rc.fetch(ctx, http.MethodPost, u, req, "application/ocsp-request")
	if err != nil {
		return Revocation{}, err
	}
	// ParseResponseForCert checks the signature (by the issuer or a
	// responder certificate the issuer signed) and that it is about cert
	res, err := ocsp.ParseResponseForCert(b, cert, issuer)
	if err != nil {
		return Revocation{}, fmt.Errorf("%s: %w", u, err)
	}
	if !res.NextUpdate.IsZero() && res.NextUpdate.Before(now) {
		return Revocation{}, fmt.Errorf("%s: the answer is out of date", u)
	}
	next := res.NextUpdate
	if next.IsZero() {
		next = now.Add(24 * time.Hour)
	}
	switch res.Status {
	case ocsp.Good:
		return Revocation{Status: RevocationGood, Source: "ocsp", Next: next}, nil
	case ocsp.Revoked:
		at := res.RevokedAt
		return Revocation{Status: RevocationRevoked, Source: "ocsp", RevokedAt: &at, Next: next}, nil
	}
	return Revocation{}, fmt.Errorf("%s: the server does not know the certificate", u)
}
