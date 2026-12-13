// Package p11proto is the protocol between the wiki and its helper program
// ewiki-pkcs11, which alone loads the PKCS#11 module of an HSM (decision
// of the project owner, 05.12.2026: the wiki stays a static program
// without cgo, and a crash in the module of a vendor never takes the wiki
// with it).
//
// The two talk over a Unix socket. Each message is a frame: four bytes of
// length (big endian), then JSON. A frame is at most MaxFrame bytes; a
// longer one ends the connection. One request, one answer; the helper
// knows no command to export or delete a key.
//
// Before either side sends a word it checks who is at the other end
// (peer credentials of the socket): the wiki talks only to the user of the
// helper, the helper only to the user of the wiki (decision 06.12.2026:
// nobody can swap the helper to fake or control the store).
package p11proto

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// MaxFrame is the largest frame either side reads.
const MaxFrame = 1 << 20

// Operations of the protocol.
const (
	OpInfo     = "info"     // what the token can do
	OpGenerate = "generate" // a new hybrid key: Ed25519 and ML-DSA-65
	OpSign     = "sign"     // sign with one part of a key
)

// Parts of a hybrid key.
const (
	PartEd25519 = "ed25519"
	PartMLDSA   = "ml-dsa-65"
)

// Request is what the wiki asks.
type Request struct {
	Op string `json:"op"`
	// Label names a key (generate: the new one; sign: the one to use).
	Label string `json:"label,omitempty"`
	// Part and Data: what to sign with which part.
	Part string `json:"part,omitempty"`
	Data []byte `json:"data,omitempty"`
	// Context is the context string of ML-DSA (empty: none).
	Context string `json:"context,omitempty"`
}

// Info is what the token can do.
type Info struct {
	// Cryptoki is the version of the module ("3.2").
	Cryptoki string `json:"cryptoki"`
	// Token is the label of the token the helper uses.
	Token string `json:"token"`
	// MLDSA reports ML-DSA-65; MLDSAContext the context string
	// (CK_SIGN_ADDITIONAL_CONTEXT); EdDSA Ed25519.
	MLDSA        bool `json:"ml_dsa"`
	MLDSAContext bool `json:"ml_dsa_context"`
	EdDSA        bool `json:"eddsa"`
}

// Response is the answer of the helper.
type Response struct {
	Error string `json:"error,omitempty"`
	Info  *Info  `json:"info,omitempty"`
	// Public keys of a new key (Ed25519: 32 bytes, ML-DSA-65: 1952).
	Ed25519 []byte `json:"ed25519,omitempty"`
	MLDSA   []byte `json:"ml_dsa_65,omitempty"`
	// Signature made by sign.
	Signature []byte `json:"signature,omitempty"`
}

// ErrFrame is returned for a frame that is too long or empty.
var ErrFrame = errors.New("p11proto: bad frame")

// Write sends v as one frame.
func Write(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > MaxFrame {
		return ErrFrame
	}
	frame := make([]byte, 4+len(raw))
	binary.BigEndian.PutUint32(frame, uint32(len(raw))) // #nosec G115 -- at most MaxFrame, checked above
	copy(frame[4:], raw)
	_, err = w.Write(frame)
	return err
}

// Read reads one frame into v.
func Read(r io.Reader, v any) error {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n == 0 || n > MaxFrame {
		return ErrFrame
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(r, raw); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("p11proto: %w", err)
	}
	return nil
}
