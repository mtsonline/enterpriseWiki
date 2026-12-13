package ots

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

// refProof was written by the reference implementation
// (python-opentimestamps 0.4.5) for the message 00 01 … 1f: a pending
// attestation at the start; append 01 02, SHA-256, a second pending
// attestation; prepend aa×5, SHA-256, a Bitcoin attestation at 812345.
const (
	refProof = "ff0083dfe30d2ef90c8e1716687474703a2f2f3132372e302e302e313a3134373838f002010208ff0083dfe30d2ef90c8e1d1c68747470733a2f2f63616c656e6461722e6578616d706c652e636f6df105aaaaaaaaaa08000588960d73d7190103b9ca31"
	refLeaf  = "bdab3bb93bb3340d26a17ab9263fd236b4bbb67cda5bda98d3be7e868dc92b29"
)

func refMsg() []byte {
	m := make([]byte, 32)
	for i := range m {
		m[i] = byte(i)
	}
	return m
}

func TestReferenceProof(t *testing.T) {
	b, _ := hex.DecodeString(refProof)
	ts, err := Parse(b, refMsg())
	if err != nil {
		t.Fatal(err)
	}
	if got := ts.Marshal(); !bytes.Equal(got, b) {
		t.Fatalf("round trip differs:\n%x\n%x", got, b)
	}
	var uris []string
	var btc []Leaf
	for _, l := range ts.Leaves() {
		switch {
		case l.Attestation.IsPending():
			uris = append(uris, l.Attestation.URI)
		case l.Attestation.IsBitcoin():
			btc = append(btc, l)
		}
	}
	if len(uris) != 2 || uris[0] != "http://127.0.0.1:14788" || uris[1] != "https://calendar.example.com" {
		t.Fatalf("pending: %v", uris)
	}
	if len(btc) != 1 || btc[0].Attestation.Height != 812345 || hex.EncodeToString(btc[0].Msg) != refLeaf {
		t.Fatalf("bitcoin: %+v", btc)
	}
	if ts.Find(btc[0].Msg) == nil {
		t.Fatal("leaf not found")
	}
}

func TestMerge(t *testing.T) {
	b, _ := hex.DecodeString(refProof)
	full, _ := Parse(b, refMsg())
	// A pending proof (only the first attestation) gains the rest.
	part := &Timestamp{Msg: refMsg(), Attestations: full.Attestations}
	if err := part.Merge(full); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(part.Marshal(), b) {
		t.Fatal("merge differs")
	}
	// Merging twice changes nothing.
	if err := part.Merge(full); err != nil || !bytes.Equal(part.Marshal(), b) {
		t.Fatal("merge is not idempotent", err)
	}
	if err := part.Merge(&Timestamp{Msg: []byte{1}}); err == nil {
		t.Fatal("merged proofs of different messages")
	}
}

// TestHostile: proofs that break the format or the limits are refused.
func TestHostile(t *testing.T) {
	msg := refMsg()
	pend := func(uri string) []byte {
		p := append([]byte{byte(len(uri))}, uri...)
		return append(append(append([]byte{0x00}, TagPending[:]...), byte(len(p))), p...)
	}
	deep := bytes.Repeat([]byte{OpSHA256}, maxDepth+1)
	deep = append(deep, pend("https://a.example.com")...)
	long := append([]byte{OpAppend, 0xa0, 0x20}, make([]byte, 4096)...) // 4096 bytes appended to 32
	cases := map[string][]byte{
		"empty":        {},
		"unknown op":   append([]byte{0x02}, pend("https://a.example.com")...), // SHA-1
		"bad uri":      pend("https://a.example.com/?x=1"),
		"trailing":     append(pend("https://a.example.com"), 0x00),
		"truncated":    pend("https://a.example.com")[:12],
		"too deep":     deep,
		"too long msg": append(long, pend("https://a.example.com")...),
		"huge varuint": {OpAppend, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		"empty append": append([]byte{OpAppend, 0x00}, pend("https://a.example.com")...),
		"too large":    make([]byte, MaxProof+1),
	}
	for name, b := range cases {
		if _, err := Parse(b, msg); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v", name, err)
		}
	}
	many := []byte{}
	for range maxAttestation + 1 {
		many = append(many, 0xff)
		many = append(many, pend("https://a.example.com")...)
	}
	many = append(many, pend("https://a.example.com")...)
	if _, err := Parse(many, msg); !errors.Is(err, ErrFormat) {
		t.Errorf("too many attestations: %v", err)
	}
}

// FuzzParse: no input makes the reader panic, and what it accepts it
// writes back so that reading again gives the same proof.
func FuzzParse(f *testing.F) {
	b, _ := hex.DecodeString(refProof)
	f.Add(b)
	f.Fuzz(func(t *testing.T, in []byte) {
		ts, err := Parse(in, refMsg())
		if err != nil {
			return
		}
		out := ts.Marshal()
		again, err := Parse(out, refMsg())
		if err != nil {
			t.Fatalf("written proof does not read: %v", err)
		}
		if !bytes.Equal(again.Marshal(), out) {
			t.Fatal("not stable")
		}
	})
}
