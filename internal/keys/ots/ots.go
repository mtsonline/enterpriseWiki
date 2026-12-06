// Package ots reads, writes and evaluates proofs in the OpenTimestamps
// format (anchoring the key log in the Bitcoin block chain, concept of the
// key management 4.7, decision K5).
//
// A proof is a tree. It starts at a message (here the digest of a
// checkpoint of the key log); every edge is an operation (SHA-256, append
// or prepend bytes) that turns the message of its node into the message of
// the next one; leaves carry attestations: "pending" (a calendar server
// promises a proof later) or "Bitcoin" (the message is the Merkle root of
// the block at a height). Whoever trusts the block chain can then check
// that the message existed when the block was made.
//
// Every proof comes from outside, so the reader is strict: limits for the
// size, the depth, the length of every message and every argument; only
// the operations the calendars use (SHA-256, append, prepend) are known,
// everything else is refused. The format follows the reference
// implementation (python-opentimestamps, LGPL; this is an own
// implementation of the format, no code was taken over).
package ots

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
)

// Limits of the reader (python-opentimestamps uses the same message and
// payload limits).
const (
	MaxProof       = 32 << 10 // bytes of one serialized proof
	maxDepth       = 256      // operations from the start to a leaf
	maxMsg         = 4096     // bytes of every message
	maxPayload     = 8192     // bytes of the payload of an attestation
	maxURI         = 1000     // bytes of the address in a pending attestation
	maxAttestation = 64       // attestations in a whole proof
)

// Operation tags (only those the calendars use).
const (
	OpSHA256  byte = 0x08
	OpAppend  byte = 0xf0
	OpPrepend byte = 0xf1
)

// Attestation tags.
var (
	TagPending = [8]byte{0x83, 0xdf, 0xe3, 0x0d, 0x2e, 0xf9, 0x0c, 0x8e}
	TagBitcoin = [8]byte{0x05, 0x88, 0x96, 0x0d, 0x73, 0xd7, 0x19, 0x01}
)

// ErrFormat marks a proof that does not follow the format or the limits.
var ErrFormat = errors.New("ots: invalid proof")

// Attestation is a leaf of the proof.
type Attestation struct {
	Tag     [8]byte
	Payload []byte // as serialized (for kinds this package does not know)
	URI     string // pending: the calendar that promises the proof
	Height  uint64 // Bitcoin: the height of the block
}

// IsPending and IsBitcoin tell the kinds apart.
func (a Attestation) IsPending() bool { return a.Tag == TagPending }
func (a Attestation) IsBitcoin() bool { return a.Tag == TagBitcoin }

// Step is an operation and the proof that follows from its result.
type Step struct {
	Op   byte
	Arg  []byte // append, prepend
	Next *Timestamp
}

// Timestamp is a node of the proof: its message, the attestations of the
// message and the operations that lead on.
type Timestamp struct {
	Msg          []byte
	Attestations []Attestation
	Steps        []Step
}

// Leaf is an attestation together with the message it attests.
type Leaf struct {
	Msg         []byte
	Attestation Attestation
}

// apply computes the result of an operation.
func apply(op byte, arg, msg []byte) ([]byte, error) {
	var out []byte
	switch op {
	case OpSHA256:
		if len(arg) != 0 {
			return nil, ErrFormat
		}
		h := sha256.Sum256(msg)
		out = h[:]
	case OpAppend:
		out = append(slices.Clip(slices.Clone(msg)), arg...)
	case OpPrepend:
		out = append(slices.Clone(arg), msg...)
	default:
		return nil, fmt.Errorf("%w: unknown operation 0x%02x", ErrFormat, op)
	}
	if len(out) > maxMsg {
		return nil, fmt.Errorf("%w: message too long", ErrFormat)
	}
	return out, nil
}

// reader reads the serialized form and counts attestations.
type reader struct {
	b     []byte
	atts  int
	depth int
}

func (r *reader) byte() (byte, error) {
	if len(r.b) == 0 {
		return 0, fmt.Errorf("%w: unexpected end", ErrFormat)
	}
	c := r.b[0]
	r.b = r.b[1:]
	return c, nil
}

func (r *reader) bytes(n int) ([]byte, error) {
	if n < 0 || n > len(r.b) {
		return nil, fmt.Errorf("%w: unexpected end", ErrFormat)
	}
	out := slices.Clone(r.b[:n])
	r.b = r.b[n:]
	return out, nil
}

// varuint reads an unsigned LEB128 number (at most 63 bits).
func (r *reader) varuint() (uint64, error) {
	var v uint64
	for shift := uint(0); ; shift += 7 {
		if shift > 56 {
			return 0, fmt.Errorf("%w: number too large", ErrFormat)
		}
		c, err := r.byte()
		if err != nil {
			return 0, err
		}
		v |= uint64(c&0x7f) << shift
		if c&0x80 == 0 {
			return v, nil
		}
	}
}

// varbytes reads a length and that many bytes (lo ≤ length ≤ hi).
func (r *reader) varbytes(lo, hi int) ([]byte, error) {
	n, err := r.varuint()
	if err != nil {
		return nil, err
	}
	// lo and hi are small non-negative constants of this package, and n is
	// checked against them before it becomes an int.
	if n < uint64(lo) || n > uint64(hi) { // #nosec G115 -- lo, hi are non-negative limits of this package
		return nil, fmt.Errorf("%w: length %d out of range", ErrFormat, n)
	}
	return r.bytes(int(n)) // #nosec G115 -- n ≤ hi ≤ maxPayload, checked above
}

func (r *reader) attestation() (Attestation, error) {
	r.atts++
	if r.atts > maxAttestation {
		return Attestation{}, fmt.Errorf("%w: too many attestations", ErrFormat)
	}
	tag, err := r.bytes(8)
	if err != nil {
		return Attestation{}, err
	}
	payload, err := r.varbytes(0, maxPayload)
	if err != nil {
		return Attestation{}, err
	}
	a := Attestation{Payload: payload}
	copy(a.Tag[:], tag)
	in := reader{b: payload}
	switch a.Tag {
	case TagPending:
		uri, err := in.varbytes(1, maxURI)
		if err != nil {
			return a, err
		}
		for _, c := range uri {
			if !uriChar(c) {
				return a, fmt.Errorf("%w: invalid calendar address", ErrFormat)
			}
		}
		a.URI = string(uri)
	case TagBitcoin:
		if a.Height, err = in.varuint(); err != nil {
			return a, err
		}
	default:
		return a, nil // unknown kinds are kept as they are
	}
	if len(in.b) != 0 {
		return a, fmt.Errorf("%w: trailing bytes in an attestation", ErrFormat)
	}
	return a, nil
}

// uriChar: the characters python-opentimestamps allows in calendar addresses.
func uriChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || bytes.IndexByte([]byte("._/:-"), c) >= 0
}

func (r *reader) timestamp(msg []byte) (*Timestamp, error) {
	if r.depth >= maxDepth {
		return nil, fmt.Errorf("%w: too deep", ErrFormat)
	}
	r.depth++
	defer func() { r.depth-- }()
	t := &Timestamp{Msg: msg}
	do := func(tag byte) error {
		if tag == 0x00 {
			a, err := r.attestation()
			if err != nil {
				return err
			}
			t.Attestations = append(t.Attestations, a)
			return nil
		}
		var arg []byte
		switch tag {
		case OpAppend, OpPrepend:
			var err error
			if arg, err = r.varbytes(1, maxMsg); err != nil {
				return err
			}
		case OpSHA256:
		default:
			return fmt.Errorf("%w: unknown operation 0x%02x", ErrFormat, tag)
		}
		out, err := apply(tag, arg, msg)
		if err != nil {
			return err
		}
		next, err := r.timestamp(out)
		if err != nil {
			return err
		}
		t.Steps = append(t.Steps, Step{Op: tag, Arg: arg, Next: next})
		return nil
	}
	tag, err := r.byte()
	if err != nil {
		return nil, err
	}
	for tag == 0xff {
		c, err := r.byte()
		if err != nil {
			return nil, err
		}
		if err := do(c); err != nil {
			return nil, err
		}
		if tag, err = r.byte(); err != nil {
			return nil, err
		}
	}
	if err := do(tag); err != nil {
		return nil, err
	}
	return t, nil
}

// Parse reads a serialized proof that starts at msg. The whole input must
// be one proof.
func Parse(b, msg []byte) (*Timestamp, error) {
	if len(b) > MaxProof {
		return nil, fmt.Errorf("%w: too large", ErrFormat)
	}
	if len(msg) == 0 || len(msg) > maxMsg {
		return nil, fmt.Errorf("%w: invalid message", ErrFormat)
	}
	r := &reader{b: b}
	t, err := r.timestamp(slices.Clone(msg))
	if err != nil {
		return nil, err
	}
	if len(r.b) != 0 {
		return nil, fmt.Errorf("%w: trailing bytes", ErrFormat)
	}
	return t, nil
}

func putVaruint(w *bytes.Buffer, v uint64) {
	for v >= 0x80 {
		w.WriteByte(byte(v) | 0x80)
		v >>= 7
	}
	w.WriteByte(byte(v))
}

func putVarbytes(w *bytes.Buffer, b []byte) {
	putVaruint(w, uint64(len(b)))
	w.Write(b)
}

func (a Attestation) marshal(w *bytes.Buffer) {
	w.Write(a.Tag[:])
	putVarbytes(w, a.Payload)
}

func (s Step) marshalOp(w *bytes.Buffer) {
	w.WriteByte(s.Op)
	if s.Op != OpSHA256 {
		putVarbytes(w, s.Arg)
	}
}

// Marshal writes the proof in the serialized form (attestations and steps
// in a fixed order, so equal proofs give equal bytes).
func (t *Timestamp) Marshal() []byte {
	var w bytes.Buffer
	t.marshal(&w)
	return w.Bytes()
}

func (t *Timestamp) marshal(w *bytes.Buffer) {
	atts := slices.Clone(t.Attestations)
	slices.SortFunc(atts, func(a, b Attestation) int {
		if c := bytes.Compare(a.Tag[:], b.Tag[:]); c != 0 {
			return c
		}
		return bytes.Compare(a.Payload, b.Payload)
	})
	steps := slices.Clone(t.Steps)
	slices.SortFunc(steps, func(a, b Step) int {
		if a.Op != b.Op {
			return int(a.Op) - int(b.Op)
		}
		return bytes.Compare(a.Arg, b.Arg)
	})
	// Every element but the last is introduced by 0xff.
	n := len(atts) + len(steps)
	i := 0
	for _, a := range atts {
		i++
		if i < n {
			w.WriteByte(0xff)
		}
		w.WriteByte(0x00)
		a.marshal(w)
	}
	for _, s := range steps {
		i++
		if i < n {
			w.WriteByte(0xff)
		}
		s.marshalOp(w)
		s.Next.marshal(w)
	}
}

// Merge adds what o proves to t; both must start at the same message.
// Equal attestations and equal operations are joined.
func (t *Timestamp) Merge(o *Timestamp) error {
	if !bytes.Equal(t.Msg, o.Msg) {
		return errors.New("ots: proofs of different messages")
	}
	for _, a := range o.Attestations {
		if !slices.ContainsFunc(t.Attestations, func(b Attestation) bool {
			return a.Tag == b.Tag && bytes.Equal(a.Payload, b.Payload)
		}) {
			t.Attestations = append(t.Attestations, a)
		}
	}
	for _, s := range o.Steps {
		i := slices.IndexFunc(t.Steps, func(x Step) bool { return x.Op == s.Op && bytes.Equal(x.Arg, s.Arg) })
		if i < 0 {
			t.Steps = append(t.Steps, s)
			continue
		}
		if err := t.Steps[i].Next.Merge(s.Next); err != nil {
			return err
		}
	}
	return nil
}

// Find returns the node whose message is msg (the first one found).
func (t *Timestamp) Find(msg []byte) *Timestamp {
	if bytes.Equal(t.Msg, msg) {
		return t
	}
	for _, s := range t.Steps {
		if n := s.Next.Find(msg); n != nil {
			return n
		}
	}
	return nil
}

// Leaves lists every attestation with the message it attests.
func (t *Timestamp) Leaves() []Leaf {
	var out []Leaf
	var walk func(*Timestamp)
	walk = func(n *Timestamp) {
		for _, a := range n.Attestations {
			out = append(out, Leaf{Msg: n.Msg, Attestation: a})
		}
		for _, s := range n.Steps {
			walk(s.Next)
		}
	}
	walk(t)
	return out
}
