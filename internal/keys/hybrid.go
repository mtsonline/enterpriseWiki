package keys

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"errors"
	"fmt"
)

// Hybrid signatures: Ed25519 together with ML-DSA-65. A signature is valid
// only if both parts are (safe against quantum computers as far as known
// today, and against a flaw in either method). The public key is the
// Ed25519 key followed by the ML-DSA-65 key.
//
// One key serves several uses (the seal of evidence, the checkpoints of
// the key log); a context names the use, so a signature for one use is
// never valid for another. The two versions differ only in where the
// context goes:
//
//   - HybridSig (v1): Ed25519 signs the message, ML-DSA-65 signs it with
//     the context as its context string (FIPS 204). Used where the store
//     passes the context to ML-DSA (the sealed database).
//   - HybridSigV2: both parts sign the encoded message
//     "ewiki-hybrid-sig-v2" | len(context) | context | message, ML-DSA-65
//     with the empty context. For stores that sign ML-DSA only with the
//     empty context (OpenBao 2.7). The use is separated just as well, now
//     for both parts.
//
// Every key names its algorithm; checks know both versions for good.
const (
	HybridSig   = "hybrid-sig-v1"
	HybridSigV2 = "hybrid-sig-v2"
)

// hybridV2Label starts every message signed with HybridSigV2.
const hybridV2Label = "ewiki-hybrid-sig-v2"

// IsHybrid reports whether alg is a hybrid signature algorithm.
func IsHybrid(alg string) bool { return alg == HybridSig || alg == HybridSigV2 }

// HybridSignature is a signature of a hybrid algorithm.
type HybridSignature struct {
	Ed25519 []byte
	MLDSA   []byte
}

// HybridParts is what the two parts of a hybrid signature sign.
type HybridParts struct {
	Ed25519   []byte // the message of the Ed25519 part
	MLDSA     []byte // the message of the ML-DSA-65 part
	MLContext string // the context string of the ML-DSA-65 part
}

// hybridParts returns what the two parts sign for msg and the use context
// under the algorithm alg.
func hybridParts(alg string, msg []byte, context string) (HybridParts, error) {
	if len(context) > 255 {
		return HybridParts{}, errors.New("a context is at most 255 bytes")
	}
	switch alg {
	case HybridSig:
		return HybridParts{Ed25519: msg, MLDSA: msg, MLContext: context}, nil
	case HybridSigV2:
		m := make([]byte, 0, len(hybridV2Label)+1+len(context)+len(msg))
		m = append(m, hybridV2Label...)
		m = append(m, byte(len(context))) // #nosec G115 -- at most 255, checked above
		m = append(m, context...)
		m = append(m, msg...)
		return HybridParts{Ed25519: m, MLDSA: m}, nil
	}
	return HybridParts{}, fmt.Errorf("%q is no hybrid signature algorithm", alg)
}

// hybrid is an opened hybrid key (both secret parts in memory).
type hybrid struct {
	ed ed25519.PrivateKey
	ml *mldsa.PrivateKey
}

// openHybrid opens the two seeds (Ed25519, then ML-DSA-65) and returns the
// key with its public key.
func openHybrid(seed []byte) (*hybrid, []byte, error) {
	if len(seed) != ed25519.SeedSize+mldsa.PrivateKeySize {
		return nil, nil, errors.New("keys: hybrid key of the wrong size")
	}
	ed := ed25519.NewKeyFromSeed(seed[:ed25519.SeedSize])
	ml, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed[ed25519.SeedSize:])
	if err != nil {
		return nil, nil, err
	}
	pub := append(append([]byte{}, ed.Public().(ed25519.PublicKey)...), ml.PublicKey().Bytes()...)
	return &hybrid{ed: ed, ml: ml}, pub, nil
}

// SplitHybrid returns the Ed25519 and the ML-DSA-65 part of a public key
// of a hybrid algorithm.
func SplitHybrid(public []byte) (ed, ml []byte, err error) {
	if len(public) != ed25519.PublicKeySize+mldsa.MLDSA65().PublicKeySize() {
		return nil, nil, errors.New("keys: hybrid public key of the wrong size")
	}
	return public[:ed25519.PublicKeySize], public[ed25519.PublicKeySize:], nil
}

// VerifyHybrid reports whether sig is a valid signature of msg for the use
// context by the public key of a key of the algorithm alg: both parts must
// be valid. An unknown algorithm verifies nothing.
func VerifyHybrid(alg string, public, msg []byte, sig HybridSignature, context string) (edOK, mlOK bool) {
	ed, ml, err := SplitHybrid(public)
	if err != nil {
		return false, false
	}
	parts, err := hybridParts(alg, msg, context)
	if err != nil {
		return false, false
	}
	return verifyPartsSplit(ed, ml, parts, sig)
}

// verifyParts reports whether both parts of sig are valid for p.
func verifyParts(public []byte, p HybridParts, sig HybridSignature) bool {
	ed, ml, err := SplitHybrid(public)
	if err != nil {
		return false
	}
	edOK, mlOK := verifyPartsSplit(ed, ml, p, sig)
	return edOK && mlOK
}

func verifyPartsSplit(ed, ml []byte, p HybridParts, sig HybridSignature) (edOK, mlOK bool) {
	edOK = ed25519.Verify(ed, p.Ed25519, sig.Ed25519)
	if pk, err := mldsa.NewPublicKey(mldsa.MLDSA65(), ml); err == nil {
		mlOK = mldsa.Verify(pk, p.MLDSA, sig.MLDSA, &mldsa.Options{Context: p.MLContext}) == nil
	}
	return edOK, mlOK
}
