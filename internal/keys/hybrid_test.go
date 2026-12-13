package keys

import (
	"bytes"
	"crypto/rand"
	"strings"
	"testing"
)

// TestHybridVersions: both hybrid algorithms sign and verify; the use
// (context) is separated in both parts of v2; a signature of one version
// is never valid as the other; the encoding of v2 stays as published.
func TestHybridVersions(t *testing.T) {
	seed := make([]byte, 32+32)
	if _, err := rand.Read(seed); err != nil {
		t.Fatal(err)
	}
	h, pub, err := openHybrid(seed)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(alg string, msg, context string) HybridSignature {
		t.Helper()
		p, err := hybridParts(alg, []byte(msg), context)
		if err != nil {
			t.Fatal(err)
		}
		sig, err := h.SignParts(p)
		if err != nil {
			t.Fatal(err)
		}
		return sig
	}
	for _, alg := range []string{HybridSig, HybridSigV2} {
		sig := sign(alg, "evidence", "seal")
		if ed, ml := VerifyHybrid(alg, pub, []byte("evidence"), sig, "seal"); !ed || !ml {
			t.Fatalf("%s: does not verify: %v %v", alg, ed, ml)
		}
		if _, ml := VerifyHybrid(alg, pub, []byte("evidence"), sig, "log"); ml {
			t.Fatalf("%s: the ML-DSA part verifies for another use", alg)
		}
		if ed, ml := VerifyHybrid(alg, pub, []byte("changed"), sig, "seal"); ed || ml {
			t.Fatalf("%s: a changed message verifies: %v %v", alg, ed, ml)
		}
	}
	// v2 separates the use in the Ed25519 part as well
	v2 := sign(HybridSigV2, "evidence", "seal")
	if ed, _ := VerifyHybrid(HybridSigV2, pub, []byte("evidence"), v2, "log"); ed {
		t.Fatal("v2: the Ed25519 part verifies for another use")
	}
	// one version is never taken for the other
	v1 := sign(HybridSig, "evidence", "seal")
	if ed, ml := VerifyHybrid(HybridSigV2, pub, []byte("evidence"), v1, "seal"); ed || ml {
		t.Fatalf("a v1 signature verifies as v2: %v %v", ed, ml)
	}
	if ed, ml := VerifyHybrid(HybridSig, pub, []byte("evidence"), v2, "seal"); ed || ml {
		t.Fatalf("a v2 signature verifies as v1: %v %v", ed, ml)
	}
	if ed, ml := VerifyHybrid("hybrid-sig-v9", pub, []byte("evidence"), v1, "seal"); ed || ml {
		t.Fatal("an unknown algorithm verifies")
	}
	// the encoding of v2: label, length of the context, context, message;
	// ML-DSA with the empty context
	p, err := hybridParts(HybridSigV2, []byte("msg"), "seal")
	if err != nil {
		t.Fatal(err)
	}
	want := append([]byte("ewiki-hybrid-sig-v2\x04seal"), "msg"...)
	if !bytes.Equal(p.Ed25519, want) || !bytes.Equal(p.MLDSA, want) || p.MLContext != "" {
		t.Fatalf("v2 parts: %q %q %q", p.Ed25519, p.MLDSA, p.MLContext)
	}
	// a context and a message cannot be shifted into each other
	a, _ := hybridParts(HybridSigV2, []byte("bc"), "a")
	b, _ := hybridParts(HybridSigV2, []byte("c"), "ab")
	if bytes.Equal(a.Ed25519, b.Ed25519) {
		t.Fatal("v2: context and message are ambiguous")
	}
	if _, err := hybridParts(HybridSigV2, []byte("x"), strings.Repeat("c", 256)); err == nil {
		t.Fatal("a context longer than 255 bytes")
	}
}
