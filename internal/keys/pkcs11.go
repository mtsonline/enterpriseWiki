package keys

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/keys/p11proto"
)

// The driver "pkcs11": keys in an HSM, reached through the helper program
// ewiki-pkcs11 (cmd/ewiki-pkcs11), which alone loads the PKCS#11 module
// and runs as a user of its own (decisions of the project owner,
// 05./06.12.2026). The wiki keeps the label of each key (column handle)
// and its public keys; the secret parts never leave the HSM.
//
// Nobody can swap the helper to fake or control the store:
//   - Before every connection the socket is checked: its directory belongs
//     to root or the helper and nobody else can write to it; the socket
//     belongs to the user of the helper (secrets.pkcs11.helper_uid).
//   - After connecting, the kernel tells the user at the other end (peer
//     credentials); anything but the helper's user is refused before a
//     word is sent.
//   - Every signature is checked against the public keys the wiki kept
//     when the key was made: a helper without the HSM cannot sign for an
//     existing key.
//
// Whether the token takes the context string of ML-DSA decides the
// algorithm of new keys: hybrid-sig-v1 if it does, hybrid-sig-v2 if not.

// DriverPKCS11 is the name of the driver of PKCS#11.
const DriverPKCS11 = "pkcs11"

const pkcs11Timeout = 15 * time.Second

// PKCS11Driver talks to the helper program.
type PKCS11Driver struct {
	cfg         func() config.PKCS11
	checkSocket func(path string, helperUID uint32) error

	mu   sync.Mutex
	info *p11proto.Info // cached for a minute
	at   time.Time
}

// NewPKCS11Driver returns the driver; cfg gives the socket and the user of
// the helper (secrets.pkcs11 in config.yaml).
func NewPKCS11Driver(cfg func() config.PKCS11) *PKCS11Driver {
	return &PKCS11Driver{cfg: cfg, checkSocket: p11proto.CheckSocket}
}

func (d *PKCS11Driver) Name() string { return DriverPKCS11 }
func (d *PKCS11Driver) Kept() string { return StorePKCS11 }
func (d *PKCS11Driver) Drop(int64)   {}

func (d *PKCS11Driver) Forget() {
	d.mu.Lock()
	d.info = nil
	d.mu.Unlock()
}

// Info returns what the token can do (cached for a minute).
func (d *PKCS11Driver) Info(ctx context.Context) (*p11proto.Info, error) {
	d.mu.Lock()
	if d.info != nil && time.Since(d.at) < time.Minute {
		info := d.info
		d.mu.Unlock()
		return info, nil
	}
	d.mu.Unlock()
	res, err := d.ask(ctx, p11proto.Request{Op: p11proto.OpInfo})
	if err != nil {
		return nil, err
	}
	if res.Info == nil {
		return nil, errors.New("pkcs11: the helper gave no information on the token")
	}
	d.mu.Lock()
	d.info, d.at = res.Info, time.Now()
	d.mu.Unlock()
	return res.Info, nil
}

// Algorithm is hybrid-sig-v1 when the token takes the context of ML-DSA,
// else hybrid-sig-v2; a token without ML-DSA or Ed25519 makes no keys.
func (d *PKCS11Driver) Algorithm(ctx context.Context) (string, error) {
	info, err := d.Info(ctx)
	if err != nil {
		return "", err
	}
	if !info.MLDSA || !info.EdDSA {
		return "", fmt.Errorf("pkcs11: the token %q cannot make Ed25519 and ML-DSA-65 keys", info.Token)
	}
	if info.MLDSAContext {
		return HybridSig, nil
	}
	return HybridSigV2, nil
}

// pkcs11Handle names a key in the token (both parts carry this label and
// a suffix the helper adds).
type pkcs11Handle struct {
	Label string `json:"label"`
}

// Create makes the two key pairs of k in the token. The label carries a
// random part, so two wikis on one token never share a key. If the
// transaction of k is rolled back, the pairs stay unused in the token.
func (d *PKCS11Driver) Create(ctx context.Context, tx pgx.Tx, k *Stored) ([]byte, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	h := pkcs11Handle{Label: "ewiki-" + strconv.FormatInt(k.ID, 10) + "-" + hex.EncodeToString(random)}
	res, err := d.ask(ctx, p11proto.Request{Op: p11proto.OpGenerate, Label: h.Label})
	if err != nil {
		return nil, err
	}
	if len(res.Ed25519) != 32 || len(res.MLDSA) != 1952 {
		return nil, fmt.Errorf("pkcs11: public keys of the wrong size (%d, %d)", len(res.Ed25519), len(res.MLDSA))
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE keys SET handle=$2 WHERE id=$1`, k.ID, string(raw)); err != nil {
		return nil, err
	}
	return append(append([]byte{}, res.Ed25519...), res.MLDSA...), nil
}

func (d *PKCS11Driver) Signer(ctx context.Context, _ db.Querier, k *Stored) (HybridSigner, error) {
	var h pkcs11Handle
	if err := json.Unmarshal([]byte(k.Handle), &h); err != nil || h.Label == "" {
		return nil, fmt.Errorf("keys: %s has no label in the token", k.Ref())
	}
	return &pkcs11Signer{d: d, ctx: ctx, label: h.Label, public: k.Public}, nil
}

type pkcs11Signer struct {
	d      *PKCS11Driver
	ctx    context.Context
	label  string
	public []byte
}

func (s *pkcs11Signer) SignParts(p HybridParts) (HybridSignature, error) {
	ed, err := s.d.ask(s.ctx, p11proto.Request{Op: p11proto.OpSign, Label: s.label, Part: p11proto.PartEd25519, Data: p.Ed25519})
	if err != nil {
		return HybridSignature{}, err
	}
	ml, err := s.d.ask(s.ctx, p11proto.Request{Op: p11proto.OpSign, Label: s.label, Part: p11proto.PartMLDSA, Data: p.MLDSA, Context: p.MLContext})
	if err != nil {
		return HybridSignature{}, err
	}
	sig := HybridSignature{Ed25519: ed.Signature, MLDSA: ml.Signature}
	if !verifyParts(s.public, p, sig) {
		return HybridSignature{}, errors.New("pkcs11: the helper gave a signature that does not verify")
	}
	return sig, nil
}

// ask sends one request to the helper and returns its answer, after
// checking the socket and the user at the other end.
func (d *PKCS11Driver) ask(ctx context.Context, req p11proto.Request) (*p11proto.Response, error) {
	c := d.cfg()
	if c.Socket == "" || c.HelperUID <= 0 {
		return nil, errors.New("pkcs11: set secrets.pkcs11.socket and helper_uid")
	}
	uid := uint32(c.HelperUID) // #nosec G115 -- checked positive above and when read
	if err := d.checkSocket(c.Socket, uid); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, pkcs11Timeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return nil, fmt.Errorf("pkcs11: %w", err)
	}
	defer conn.Close()
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, errors.New("pkcs11: not a Unix socket")
	}
	peer, err := p11proto.PeerUID(uc)
	if err != nil {
		return nil, fmt.Errorf("pkcs11: %w", err)
	}
	if peer != uid {
		return nil, fmt.Errorf("pkcs11: the socket is served by the user %d, not by the helper (%d)", peer, uid)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if err := p11proto.Write(conn, req); err != nil {
		return nil, fmt.Errorf("pkcs11: %w", err)
	}
	var res p11proto.Response
	if err := p11proto.Read(conn, &res); err != nil {
		return nil, fmt.Errorf("pkcs11: %w", err)
	}
	if res.Error != "" {
		return nil, fmt.Errorf("pkcs11: %s", res.Error)
	}
	return &res, nil
}
