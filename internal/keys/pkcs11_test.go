package keys

import (
	"context"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/keys/p11proto"
)

// TestPKCS11DriverRefuses: what the driver of PKCS#11 checks with a helper
// that answers (a stand-in in this process; the real helper with SoftHSM
// is tested in cmd/ewiki-pkcs11): a socket the checks refuse, a peer that
// is not the helper's user, a signature that does not verify, a token
// without ML-DSA; and that v1 is chosen when the token takes the context.
func TestPKCS11DriverRefuses(t *testing.T) {
	ctx := context.Background()
	seed := make([]byte, 64)
	if _, err := rand.Read(seed); err != nil {
		t.Fatal(err)
	}
	h, pub, err := openHybrid(seed)
	if err != nil {
		t.Fatal(err)
	}
	info := &p11proto.Info{Cryptoki: "3.2", Token: "test", MLDSA: true, EdDSA: true, MLDSAContext: true}
	honest := true
	dir, err := os.MkdirTemp("", "p11")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "helper.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			var req p11proto.Request
			if err := p11proto.Read(c, &req); err == nil {
				res := p11proto.Response{}
				switch req.Op {
				case p11proto.OpInfo:
					res.Info = info
				case p11proto.OpGenerate:
					res.Ed25519, res.MLDSA = pub[:32], pub[32:]
				case p11proto.OpSign:
					if req.Part == p11proto.PartEd25519 {
						res.Signature = ed25519.Sign(h.ed, req.Data)
					} else {
						res.Signature, _ = h.ml.Sign(rand.Reader, req.Data, &mldsa.Options{Context: req.Context})
					}
					if !honest {
						res.Signature[0] ^= 1
					}
				}
				_ = p11proto.Write(c, res)
			}
			c.Close()
		}
	}()
	uid := os.Getuid()
	// first another user than the one of this process (also when root)
	cfg := config.PKCS11{Socket: sock, HelperUID: uid + 4242}
	d := NewPKCS11Driver(func() config.PKCS11 { return cfg })
	socketOK := true
	d.checkSocket = func(string, uint32) error {
		if !socketOK {
			return errors.New("socket refused")
		}
		return nil
	}
	// a socket the checks refuse is never used
	socketOK = false
	if _, err := d.Info(ctx); err == nil || !strings.Contains(err.Error(), "socket refused") {
		t.Fatalf("a refused socket is used: %v", err)
	}
	socketOK = true
	// another user at the other end than the helper's: refused
	if _, err := d.Info(ctx); err == nil || !strings.Contains(err.Error(), "not by the helper") {
		t.Fatalf("a peer that is not the helper: %v", err)
	}
	if uid == 0 {
		t.Skip("the rest needs a helper user that is not root (run as another user)")
	}
	cfg.HelperUID = uid
	// the token takes the context: v1
	if alg, err := d.Algorithm(ctx); err != nil || alg != HybridSig {
		t.Fatalf("algorithm with context: %q %v", alg, err)
	}
	k := &Stored{ID: 7, Name: "core/x", Version: 1, Algorithm: HybridSig, Driver: DriverPKCS11, Public: pub, Handle: `{"label":"ewiki-7-x"}`}
	signer, err := d.Signer(ctx, nil, k)
	if err != nil {
		t.Fatal(err)
	}
	parts, _ := hybridParts(HybridSig, []byte("msg"), "seal")
	sig, err := signer.SignParts(parts)
	if err != nil {
		t.Fatal(err)
	}
	if ed, ml := VerifyHybrid(HybridSig, pub, []byte("msg"), sig, "seal"); !ed || !ml {
		t.Fatal("signature through the helper does not verify")
	}
	honest = false
	if _, err := signer.SignParts(parts); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("a wrong signature of the helper: %v", err)
	}
	honest = true
	// without the context: v2; without ML-DSA: no keys
	d.Forget()
	info.MLDSAContext = false
	if alg, err := d.Algorithm(ctx); err != nil || alg != HybridSigV2 {
		t.Fatalf("algorithm without context: %q %v", alg, err)
	}
	d.Forget()
	info.MLDSA = false
	if _, err := d.Algorithm(ctx); err == nil {
		t.Fatal("keys from a token without ML-DSA")
	}
}
