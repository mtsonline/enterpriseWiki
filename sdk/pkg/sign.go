package pkg

// Signatures of packages (plan P5b): a hybrid signature, Ed25519 together
// with ML-DSA-65, over MANIFEST.sha256 together with the plugin's id and
// version. Both parts must be valid. A signature names what it is for, so
// it never counts for another plugin, another version or another use.
//
// MANIFEST.sig, the second entry of a signed package, holds the signature
// (JSON). It is not listed in MANIFEST.sha256, which it signs. A package
// without it is unsigned.
//
// Levels of trust, decided by the key that signed:
//
//   - official: a key of the project, built into the wiki;
//   - verified: a partner's key, endorsed by a key of the project for the
//     partner's namespaces until a date; the endorsement is in MANIFEST.sig;
//   - organization: a key an administrator of the wiki trusts;
//   - unsigned: no MANIFEST.sig (runs only in the development mode).
//
// A signature that does not verify, or a key the wiki does not trust, is
// refused, never taken for unsigned.
//
// A publisher who changes keys adds a key change to MANIFEST.sig: the
// old key and the new one both sign that, for one plugin, the new key
// follows the old one (keychange.go). The wiki then lets an update signed
// with the new key replace a version signed with the old one; the new key
// must still be trusted on its own.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Formats and uses of the signatures.
const (
	ManifestSig       = "MANIFEST.sig"
	SignatureFormat   = "ewiki-plugin-signature-v1"
	EndorsementFormat = "ewiki-plugin-endorsement-v1"
	KeyFormat         = "ewiki-plugin-key-v1"
	KeyChangeFormat   = "ewiki-plugin-key-change-v1"

	// the ML-DSA contexts (FIPS 204) of the two uses; the messages carry
	// their format as well, for the Ed25519 part
	packageContext     = "ewiki-plugin-package"
	endorsementContext = "ewiki-plugin-endorsement"
	keyChangeContext   = "ewiki-plugin-key-change"
)

// Levels of trust of a package.
const (
	LevelOfficial     = "official"
	LevelVerified     = "verified"
	LevelOrganization = "organization"
	LevelUnsigned     = "unsigned"
)

// maxSig bounds MANIFEST.sig (a signature with an endorsement is about
// 15 KB).
const maxSig = 64 << 10

// maxNamespaces bounds the namespaces of an endorsement.
const maxNamespaces = 20

var reNamespace = regexp.MustCompile(`^[a-z][a-z0-9-]*(\.[a-z][a-z0-9-]*)*$`)

var mlParams = mldsa.MLDSA65()

// PublicKey is the public part of a signing key: the Ed25519 key (32
// bytes) followed by the ML-DSA-65 key (1952 bytes).
type PublicKey []byte

// ParsePublicKey reads a public key in standard base64.
func ParsePublicKey(s string) (PublicKey, error) {
	b, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize+mlParams.PublicKeySize() {
		return nil, errors.New("not a public key of a plugin signature (base64 of Ed25519 and ML-DSA-65)")
	}
	if _, err := mldsa.NewPublicKey(mlParams, b[ed25519.PublicKeySize:]); err != nil {
		return nil, fmt.Errorf("not a public key of a plugin signature: %w", err)
	}
	return PublicKey(b), nil
}

// String is the key in standard base64.
func (k PublicKey) String() string { return base64.StdEncoding.EncodeToString(k) }

// ID names the key: the SHA-256 of the key in hex.
func (k PublicKey) ID() string {
	s := sha256.Sum256(k)
	return hex.EncodeToString(s[:])
}

// verify checks both parts of a hybrid signature (Ed25519, then
// ML-DSA-65).
func (k PublicKey) verify(msg, sig []byte, context string) bool {
	if len(k) != ed25519.PublicKeySize+mlParams.PublicKeySize() || len(sig) != ed25519.SignatureSize+mlParams.SignatureSize() {
		return false
	}
	ml, err := mldsa.NewPublicKey(mlParams, k[ed25519.PublicKeySize:])
	if err != nil {
		return false
	}
	edOK := ed25519.Verify(ed25519.PublicKey(k[:ed25519.PublicKeySize]), msg, sig[:ed25519.SignatureSize])
	mlOK := mldsa.Verify(ml, msg, sig[ed25519.SignatureSize:], &mldsa.Options{Context: context}) == nil
	return edOK && mlOK
}

// PrivateKey is a signing key (both secret parts in memory).
type PrivateKey struct {
	ed ed25519.PrivateKey
	ml *mldsa.PrivateKey
}

// keyFile is a private key on disk: the two seeds.
type keyFile struct {
	Format  string `json:"format"`
	Ed25519 string `json:"ed25519_seed"`
	MLDSA65 string `json:"mldsa65_seed"`
}

// GenerateKey makes a new signing key.
func GenerateKey() (*PrivateKey, error) {
	seed := make([]byte, ed25519.SeedSize+mldsa.PrivateKeySize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	return newPrivateKey(seed[:ed25519.SeedSize], seed[ed25519.SeedSize:])
}

func newPrivateKey(edSeed, mlSeed []byte) (*PrivateKey, error) {
	if len(edSeed) != ed25519.SeedSize || len(mlSeed) != mldsa.PrivateKeySize {
		return nil, errors.New("a private key needs two seeds of 32 bytes")
	}
	ml, err := mldsa.NewPrivateKey(mlParams, mlSeed)
	if err != nil {
		return nil, err
	}
	return &PrivateKey{ed: ed25519.NewKeyFromSeed(edSeed), ml: ml}, nil
}

// ParsePrivateKey reads a private key written by MarshalPrivateKey.
func ParsePrivateKey(b []byte) (*PrivateKey, error) {
	var f keyFile
	if err := strictJSON(b, &f); err != nil || f.Format != KeyFormat {
		return nil, errors.New("not a private key of a plugin signature")
	}
	ed, err1 := base64.StdEncoding.Strict().DecodeString(f.Ed25519)
	ml, err2 := base64.StdEncoding.Strict().DecodeString(f.MLDSA65)
	if err1 != nil || err2 != nil {
		return nil, errors.New("not a private key of a plugin signature")
	}
	return newPrivateKey(ed, ml)
}

// MarshalPrivateKey writes the key's two seeds (keep the file secret).
func (k *PrivateKey) MarshalPrivateKey() []byte {
	b, _ := json.MarshalIndent(keyFile{Format: KeyFormat, Ed25519: base64.StdEncoding.EncodeToString(k.ed.Seed()),
		MLDSA65: base64.StdEncoding.EncodeToString(k.ml.Bytes())}, "", "  ")
	return append(b, '\n')
}

// Public returns the public part.
func (k *PrivateKey) Public() PublicKey {
	return slices.Concat([]byte(k.ed.Public().(ed25519.PublicKey)), k.ml.PublicKey().Bytes())
}

func (k *PrivateKey) sign(msg []byte, context string) ([]byte, error) {
	ml, err := k.ml.Sign(rand.Reader, msg, &mldsa.Options{Context: context})
	if err != nil {
		return nil, err
	}
	return slices.Concat(ed25519.Sign(k.ed, msg), ml), nil
}

// Endorsement is the project's confirmation of a partner's key (level
// verified): for the partner's namespaces, until the end of a day (UTC).
type Endorsement struct {
	Format     string   `json:"format"`
	Partner    string   `json:"partner"`
	Key        string   `json:"key"`
	Namespaces []string `json:"namespaces"`
	Expires    string   `json:"expires"` // YYYY-MM-DD, valid through that day (UTC)
	By         string   `json:"by"`      // the project's key that signed
	Sig        string   `json:"sig"`
}

// message is what the project signs: every field but the signature, one
// per line (no field may hold a line break).
func (e *Endorsement) message() []byte {
	return []byte(strings.Join([]string{EndorsementFormat, e.Partner, e.Key, strings.Join(e.Namespaces, ","), e.Expires}, "\n"))
}

// check refuses an endorsement whose fields are not well formed.
func (e *Endorsement) check() error {
	switch {
	case e.Format != EndorsementFormat:
		return errors.New("the endorsement has an unknown format")
	case e.Partner == "" || len([]rune(e.Partner)) > 200 || strings.ContainsFunc(e.Partner, unicode.IsControl):
		return errors.New("the endorsement needs the partner's name (1 to 200 characters, one line)")
	case len(e.Namespaces) == 0 || len(e.Namespaces) > maxNamespaces:
		return fmt.Errorf("the endorsement needs 1 to %d namespaces", maxNamespaces)
	}
	for _, ns := range e.Namespaces {
		if !reNamespace.MatchString(ns) || ns == "core" || strings.HasPrefix(ns, "core.") {
			return fmt.Errorf("%q is no namespace a partner may have", ns)
		}
	}
	if _, err := time.Parse(time.DateOnly, e.Expires); err != nil {
		return errors.New("the endorsement needs its last day as YYYY-MM-DD")
	}
	return nil
}

// covers reports whether the endorsement's namespaces hold the plugin id.
func (e *Endorsement) covers(id string) bool {
	for _, ns := range e.Namespaces {
		if id == ns || strings.HasPrefix(id, ns+".") {
			return true
		}
	}
	return false
}

// Endorse signs the endorsement of a partner's key with a key of the
// project.
func Endorse(project *PrivateKey, partner string, key PublicKey, namespaces []string, expires time.Time) (*Endorsement, error) {
	e := &Endorsement{Format: EndorsementFormat, Partner: partner, Key: key.String(), Namespaces: namespaces,
		Expires: expires.UTC().Format(time.DateOnly), By: project.Public().String()}
	if _, err := ParsePublicKey(e.Key); err != nil {
		return nil, err
	}
	if err := e.check(); err != nil {
		return nil, err
	}
	sig, err := project.sign(e.message(), endorsementContext)
	if err != nil {
		return nil, err
	}
	e.Sig = base64.StdEncoding.EncodeToString(sig)
	return e, nil
}

// Signature is the content of MANIFEST.sig.
type Signature struct {
	Format      string       `json:"format"`
	Key         string       `json:"key"`
	Sig         string       `json:"sig"`
	Endorsement *Endorsement `json:"endorsement,omitempty"`
	KeyChange   *KeyChange   `json:"key_change,omitempty"`
}

// packageMessage is what a package's signature signs.
func packageMessage(id, version string, sums []byte) []byte {
	s := sha256.Sum256(sums)
	return []byte(strings.Join([]string{SignatureFormat, id, version, hex.EncodeToString(s[:])}, "\n"))
}

// Trust is what the wiki trusts: the project's keys and the keys of its
// administrators, and the time to check endorsements against.
type Trust struct {
	Official     []PublicKey
	Organization []PublicKey
	Now          time.Time
	// Revoked is the newest revocation list the wiki has (nil: none).
	Revoked *Revocations
}

// Verdict is the level of a package and who signed it.
type Verdict struct {
	Level   string `json:"level"`
	Key     string `json:"key,omitempty"`     // ID of the signing key
	Partner string `json:"partner,omitempty"` // level verified: the partner
	Expires string `json:"expires,omitempty"` // level verified: last day of the endorsement
	// KeyChangedFrom is the ID of the publisher's former key, when the
	// package carries a key change from it to the signing key.
	KeyChangedFrom string `json:"key_changed_from,omitempty"`
}

// Verify decides the level of the package of plugin id in version (both
// from its manifest). A signature that does not verify, an endorsement
// that does not hold, a key the wiki does not trust, or a plugin version
// or key on the revocation list is an error.
func (p *Package) Verify(id, version string, t Trust) (Verdict, error) {
	v, s, err := p.level(id, version, t)
	if err != nil || s == nil || s.KeyChange == nil {
		return v, err
	}
	// a key change counts only with both signatures, for this plugin and
	// the signing key, and never from a revoked key (someone who stole it
	// could hand the plugin to a key of their own)
	old, err := s.KeyChange.verify(id, s.Key)
	if err != nil {
		return Verdict{}, err
	}
	if why := t.Revoked.revoked(id, version, old.ID()); why != "" {
		return Verdict{}, invalid("the key change comes from the revoked key %s: %s", old.ID(), why)
	}
	v.KeyChangedFrom = old.ID()
	return v, nil
}

// level decides the level of trust of the package (Verify) and returns
// its signature (nil: unsigned).
func (p *Package) level(id, version string, t Trust) (Verdict, *Signature, error) {
	// a revoked plugin version is refused signed or not
	if why := t.Revoked.revoked(id, version); why != "" {
		return Verdict{}, nil, invalid("%s %s is revoked: %s", id, version, why)
	}
	if p.SigFile == nil {
		return Verdict{Level: LevelUnsigned}, nil, nil
	}
	s, key, err := p.signature(id, version)
	if err != nil {
		return Verdict{}, nil, err
	}
	if why := t.Revoked.revoked(id, version, key.ID()); why != "" {
		return Verdict{}, nil, invalid("the key %s is revoked: %s", key.ID(), why)
	}
	official := slices.ContainsFunc(t.Official, func(k PublicKey) bool { return bytes.Equal(k, key) })
	switch {
	case official && s.Endorsement != nil:
		return Verdict{}, nil, invalid("a package signed with a key of the project carries no endorsement")
	case official:
		return Verdict{Level: LevelOfficial, Key: key.ID()}, s, nil
	case s.Endorsement != nil:
		e := s.Endorsement
		by, err := ParsePublicKey(e.By)
		if err != nil || !slices.ContainsFunc(t.Official, func(k PublicKey) bool { return bytes.Equal(k, by) }) {
			return Verdict{}, nil, invalid("the endorsement is not signed with a key of the project")
		}
		sig, err := base64.StdEncoding.Strict().DecodeString(e.Sig)
		if err != nil || !by.verify(e.message(), sig, endorsementContext) {
			return Verdict{}, nil, invalid("the endorsement's signature does not verify")
		}
		if e.Key != key.String() {
			return Verdict{}, nil, invalid("the endorsement is for another key")
		}
		last, _ := time.Parse(time.DateOnly, e.Expires) // checked by signature()
		if !t.Now.UTC().Before(last.AddDate(0, 0, 1)) {
			return Verdict{}, nil, invalid("the endorsement of %s ended on %s", e.Partner, e.Expires)
		}
		if !e.covers(id) {
			return Verdict{}, nil, invalid("the endorsement of %s does not cover the plugin %s", e.Partner, id)
		}
		return Verdict{Level: LevelVerified, Key: key.ID(), Partner: e.Partner, Expires: e.Expires}, s, nil
	case slices.ContainsFunc(t.Organization, func(k PublicKey) bool { return bytes.Equal(k, key) }):
		return Verdict{Level: LevelOrganization, Key: key.ID()}, s, nil
	}
	return Verdict{}, nil, invalid("signed with the key %s, which this wiki does not trust", key.ID())
}

// Signer checks the signature of a signed package without deciding about
// trust (for the developer's tools): the signature and, if there is one,
// the endorsement's form. Unsigned: nil.
func (p *Package) Signer(id, version string) (*Signature, PublicKey, error) {
	if p.SigFile == nil {
		return nil, nil, nil
	}
	return p.signature(id, version)
}

// signature reads MANIFEST.sig strictly and checks its signature.
func (p *Package) signature(id, version string) (*Signature, PublicKey, error) {
	var s Signature
	if err := strictJSON(p.SigFile, &s); err != nil || s.Format != SignatureFormat {
		return nil, nil, invalid("%s is not a signature of the format %s", ManifestSig, SignatureFormat)
	}
	key, err := ParsePublicKey(s.Key)
	if err != nil {
		return nil, nil, invalid("%s: %v", ManifestSig, err)
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(s.Sig)
	if err != nil || !key.verify(packageMessage(id, version, p.SumsFile), sig, packageContext) {
		return nil, nil, invalid("the signature does not verify for %s %s", id, version)
	}
	if s.Endorsement != nil {
		if err := s.Endorsement.check(); err != nil {
			return nil, nil, invalid("%v", err)
		}
	}
	if s.KeyChange != nil {
		if _, err := s.KeyChange.verify(id, s.Key); err != nil {
			return nil, nil, err
		}
	}
	return &s, key, nil
}

// Sign writes the package read from r to w with MANIFEST.sig for plugin
// id in version (from its manifest), signed with key; endorsement is the
// project's confirmation for a partner's key (nil for others). A former
// signature is replaced. The package is read with lim first: only a
// package the wiki would read gets signed.
func Sign(r io.Reader, w io.Writer, id, version string, key *PrivateKey, endorsement *Endorsement, lim Limits) error {
	return SignWith(r, w, id, version, key, SignOptions{Endorsement: endorsement}, lim)
}

// SignOptions are what a signature may carry besides the signature.
type SignOptions struct {
	// Endorsement: the project's confirmation of a partner's key.
	Endorsement *Endorsement
	// KeyChange: the publisher's change from a former key to this one.
	KeyChange *KeyChange
}

// SignWith is Sign with a key change as well.
func SignWith(r io.Reader, w io.Writer, id, version string, key *PrivateKey, o SignOptions, lim Limits) error {
	endorsement := o.Endorsement
	data, err := io.ReadAll(io.LimitReader(r, lim.Bytes+maxSig+1<<20))
	if err != nil {
		return err
	}
	p, err := Read(bytes.NewReader(data), lim, nil)
	if err != nil {
		return err
	}
	if err := p.CheckID(id); err != nil {
		return err
	}
	if endorsement != nil {
		if err := endorsement.check(); err != nil {
			return err
		}
		if endorsement.Key != key.Public().String() {
			return errors.New("the endorsement is for another key")
		}
		if !endorsement.covers(id) {
			return fmt.Errorf("the endorsement does not cover the plugin %s", id)
		}
	}
	if o.KeyChange != nil {
		if _, err := o.KeyChange.verify(id, key.Public().String()); err != nil {
			return err
		}
	}
	sig, err := key.sign(packageMessage(id, version, p.SumsFile), packageContext)
	if err != nil {
		return err
	}
	file, err := json.MarshalIndent(Signature{Format: SignatureFormat, Key: key.Public().String(),
		Sig: base64.StdEncoding.EncodeToString(sig), Endorsement: endorsement, KeyChange: o.KeyChange}, "", "  ")
	if err != nil {
		return err
	}
	return replaceSignature(bytes.NewReader(data), w, append(file, '\n'))
}

// strictJSON decodes exactly one JSON value without unknown fields.
func strictJSON(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("more than one value")
	}
	return nil
}
