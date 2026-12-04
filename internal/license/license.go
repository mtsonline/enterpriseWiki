// Package license checks license keys offline. A key is
//
//	EWL1.<base64url(JSON payload)>.<base64url(signature)>
//
// signed by the licensor with a hybrid key (decision K3 of the key
// management, 14.11.2026): the signature is an Ed25519 signature followed
// by an ML-DSA-65 signature (FIPS 204) of the same text, and a key is only
// valid if both are. A quantum computer that forges Ed25519 cannot forge
// the key, nor can a flaw in either method alone. The public keys are
// compiled in. The key does not lock any function: Enterprise Wiki is
// licensed under the Business Source License 1.1 and free for private use
// by natural persons. Organisations need a license; the key documents it
// (licensee, edition, users, term) and the administration shows when it
// has expired or too many users are active.
package license

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Prefix starts every license key (format version 1).
const Prefix = "EWL1."

// mldsaContext separates license signatures from other uses of ML-DSA.
const mldsaContext = "ewiki-license-v1"

// PublicKey verifies license keys: base64 of the Ed25519 public key (32
// bytes) followed by the ML-DSA-65 public key (1952 bytes).
type PublicKey struct {
	Key string
	// Test marks a key whose secret part is not kept safe for releases (a
	// key for the test versions): a release with it is refused
	// (TestNoTestKeyInRelease, step of the release in docker-publish).
	Test bool
}

// PublicKeys verify license keys. Several keys allow a key change: keys
// issued with the old key stay valid.
var PublicKeys = []PublicKey{
	// the test key of the test versions (04.12.2026); its secret part lies
	// with the project owner, outside every repository. Replaced by the key
	// of the release before the first release.
	{Key: testKey, Test: true},
}

// Editions of a license.
var Editions = []string{"business", "public", "edu", "nonprofit", "trial"}

// License is the content of a key.
type License struct {
	ID       string `json:"id"`                // e.g. L-2026-0001
	Licensee string `json:"licensee"`          // organisation
	Email    string `json:"email,omitempty"`   // contact
	Edition  string `json:"edition"`           // business | public | edu | nonprofit | trial
	Users    int    `json:"users"`             // licensed active users (0 = unlimited)
	Issued   string `json:"issued"`            // YYYY-MM-DD
	Expires  string `json:"expires,omitempty"` // YYYY-MM-DD (last valid day), empty = unlimited
	Note     string `json:"note,omitempty"`
}

// Errors of Parse.
var (
	ErrFormat    = errors.New("this is not an Enterprise Wiki license key")
	ErrSignature = errors.New("the signature of the license key is invalid")
)

// SigningKey is the secret part of a hybrid key (for the issuing tool and
// tests): the Ed25519 seed (32 bytes) followed by the ML-DSA-65 seed (32
// bytes).
type SigningKey struct {
	ed ed25519.PrivateKey
	ml *mldsa.PrivateKey
}

// SeedSize is the size of the secret part of a hybrid key.
const SeedSize = ed25519.SeedSize + mldsa.PrivateKeySize

// NewSigningKey makes a new hybrid key; it returns the key and its seed
// (to be kept secret).
func NewSigningKey() (*SigningKey, []byte, error) {
	seed := make([]byte, SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, nil, err
	}
	k, err := SigningKeyFromSeed(seed)
	return k, seed, err
}

// SigningKeyFromSeed opens a hybrid key from its seed.
func SigningKeyFromSeed(seed []byte) (*SigningKey, error) {
	if len(seed) != SeedSize {
		return nil, fmt.Errorf("license: a seed has %d bytes", SeedSize)
	}
	ml, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed[ed25519.SeedSize:])
	if err != nil {
		return nil, err
	}
	return &SigningKey{ed: ed25519.NewKeyFromSeed(seed[:ed25519.SeedSize]), ml: ml}, nil
}

// Public returns the public key (base64) to compile into the wiki.
func (k *SigningKey) Public() string {
	pub := append([]byte(nil), k.ed.Public().(ed25519.PublicKey)...)
	pub = append(pub, k.ml.PublicKey().Bytes()...)
	return base64.StdEncoding.EncodeToString(pub)
}

// Encode builds the payload part (for the issuing tool and tests).
func Encode(l License) (string, error) {
	b, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	return Prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// Sign returns a complete key (for the issuing tool and tests).
func Sign(l License, k *SigningKey) (string, error) {
	head, err := Encode(l)
	if err != nil {
		return "", err
	}
	ml, err := k.ml.Sign(rand.Reader, []byte(head), &mldsa.Options{Context: mldsaContext})
	if err != nil {
		return "", err
	}
	sig := append(ed25519.Sign(k.ed, []byte(head)), ml...)
	return head + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// Parse verifies a key with the compiled-in public keys.
func Parse(key string) (*License, error) { return ParseWith(key, PublicKeys) }

// verify reports whether sig is a valid hybrid signature of head by pub:
// both parts must be valid.
func verify(pub PublicKey, head string, sig []byte) bool {
	raw, err := base64.StdEncoding.DecodeString(pub.Key)
	if err != nil || len(raw) <= ed25519.PublicKeySize || len(sig) <= ed25519.SignatureSize {
		return false
	}
	if !ed25519.Verify(ed25519.PublicKey(raw[:ed25519.PublicKeySize]), []byte(head), sig[:ed25519.SignatureSize]) {
		return false
	}
	ml, err := mldsa.NewPublicKey(mldsa.MLDSA65(), raw[ed25519.PublicKeySize:])
	if err != nil {
		return false
	}
	return mldsa.Verify(ml, []byte(head), sig[ed25519.SignatureSize:], &mldsa.Options{Context: mldsaContext}) == nil
}

// ParseWith verifies a key with the given public keys.
func ParseWith(key string, pubs []PublicKey) (*License, error) {
	key = strings.Join(strings.Fields(key), "") // pasted keys may contain line breaks
	if !strings.HasPrefix(key, Prefix) {
		return nil, ErrFormat
	}
	i := strings.LastIndexByte(key, '.')
	if i <= len(Prefix) {
		return nil, ErrFormat
	}
	head, sigB64 := key[:i], key[i+1:]
	sig, err := base64.RawURLEncoding.Strict().DecodeString(sigB64)
	if err != nil || len(sig) <= ed25519.SignatureSize {
		return nil, ErrFormat
	}
	ok := false
	for _, p := range pubs {
		if verify(p, head, sig) {
			ok = true
			break
		}
	}
	if !ok {
		return nil, ErrSignature
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(head[len(Prefix):])
	if err != nil {
		return nil, ErrFormat
	}
	var l License
	if err := json.Unmarshal(payload, &l); err != nil || l.Licensee == "" {
		return nil, ErrFormat
	}
	return &l, nil
}

// Status is the license state shown to administrators.
type Status struct {
	Installed   bool     `json:"installed"`
	Valid       bool     `json:"valid"` // signature ok and not expired
	Error       string   `json:"error,omitempty"`
	License     *License `json:"license,omitempty"`
	ActiveUsers int      `json:"active_users"`
	OverUsers   bool     `json:"over_users"`
	Expired     bool     `json:"expired"`
	DaysLeft    *int     `json:"days_left,omitempty"`
	// Level: ok | info (no license: private use only) | warning (expires
	// within 30 days, over the user limit) | error (invalid or expired)
	Level string `json:"level"`
}

// Evaluate checks a configured key against the number of active users.
func Evaluate(key string, activeUsers int, now time.Time) Status {
	return EvaluateWith(key, PublicKeys, activeUsers, now)
}

// EvaluateWith is Evaluate with the given public keys.
func EvaluateWith(key string, pubs []PublicKey, activeUsers int, now time.Time) Status {
	st := Status{ActiveUsers: activeUsers, Level: "ok"}
	if strings.TrimSpace(key) == "" {
		st.Level = "info"
		return st
	}
	st.Installed = true
	l, err := ParseWith(key, pubs)
	if err != nil {
		st.Error, st.Level = err.Error(), "error"
		return st
	}
	st.License, st.Valid = l, true
	if l.Expires != "" {
		end, err := time.ParseInLocation("2006-01-02", l.Expires, time.Local)
		if err != nil {
			st.Error, st.Level, st.Valid = fmt.Sprintf("invalid expiry date %q", l.Expires), "error", false
			return st
		}
		end = end.AddDate(0, 0, 1) // valid through the last day
		days := int(end.Sub(now).Hours() / 24)
		st.DaysLeft = &days
		if !now.Before(end) {
			st.Expired, st.Valid, st.Level = true, false, "error"
		} else if days < 30 {
			st.Level = "warning"
		}
	}
	if l.Users > 0 && activeUsers > l.Users {
		st.OverUsers = true
		if st.Level == "ok" {
			st.Level = "warning"
		}
	}
	return st
}
