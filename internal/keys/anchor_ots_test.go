package keys

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/keys/ots"
)

// fakeNode answers the three JSON-RPC calls of BitcoinNode for one block.
// Only for this unit test; TestRealOTS (internal/server) runs against a
// real Bitcoin Core node and a real calendar.
type fakeNode struct {
	chain         string
	height        uint64
	root          []byte // byte order of the block
	confirmations int64
}

func (f *fakeNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string `json:"method"`
		Params []any  `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	var result any
	switch req.Method {
	case "getblockchaininfo":
		result = map[string]any{"chain": f.chain}
	case "getblockhash":
		result = strings.Repeat("ab", 32)
	case "getblockheader":
		display := slices.Clone(f.root)
		slices.Reverse(display)
		result = map[string]any{"hash": strings.Repeat("ab", 32), "height": f.height, "confirmations": f.confirmations,
			"merkleroot": hex.EncodeToString(display), "time": 1700000000}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"result": result, "error": nil})
}

// proofTo builds a proof from digest over append and SHA-256 to a leaf
// with a Bitcoin attestation at height, and returns it with the leaf.
func proofTo(digest []byte, height uint64) (*ots.Timestamp, []byte) {
	appended := append(slices.Clone(digest), 0x01, 0x02)
	leaf := sha256.Sum256(appended)
	payload := []byte{}
	for v := height; ; v >>= 7 {
		if v < 0x80 {
			payload = append(payload, byte(v))
			break
		}
		payload = append(payload, byte(v)|0x80)
	}
	end := &ots.Timestamp{Msg: leaf[:], Attestations: []ots.Attestation{{Tag: ots.TagBitcoin, Payload: payload, Height: height}}}
	mid := &ots.Timestamp{Msg: appended, Steps: []ots.Step{{Op: ots.OpSHA256, Next: end}}}
	t := &ots.Timestamp{Msg: slices.Clone(digest), Steps: []ots.Step{{Op: ots.OpAppend, Arg: []byte{0x01, 0x02}, Next: mid}}}
	return t, leaf[:]
}

// TestCheckOTS: a proof counts only when it reaches the Merkle root of its
// block on the node, the node is on the chain set, and the block has at
// least 6 confirmations.
func TestCheckOTS(t *testing.T) {
	ctx := context.Background()
	digest := CheckpointDigest(7, []byte("hash of checkpoint 7"))
	proof, leaf := proofTo(digest, 900000)
	f := &fakeNode{chain: "main", height: 900000, root: leaf, confirmations: 6}
	srv := httptest.NewServer(f)
	defer srv.Close()
	node := &BitcoinNode{URL: srv.URL, Chain: "main", Client: srv.Client()}

	b, err := CheckOTSProof(ctx, node, digest, proof.Marshal())
	if err != nil || b.Height != 900000 || b.Time.Unix() != 1700000000 {
		t.Fatalf("a good proof: %v %+v", err, b)
	}
	f.confirmations = 5
	if _, err := CheckOTSProof(ctx, node, digest, proof.Marshal()); !errors.Is(err, errOTSNotYet) {
		t.Fatalf("5 confirmations: %v", err)
	}
	f.confirmations = 6
	f.root = make([]byte, 32)
	if _, err := CheckOTSProof(ctx, node, digest, proof.Marshal()); !errors.Is(err, errOTSWrongRoot) {
		t.Fatalf("another Merkle root: %v", err)
	}
	f.root = leaf
	f.chain = "test"
	if _, err := CheckOTSProof(ctx, node, digest, proof.Marshal()); err == nil || !strings.Contains(err.Error(), "chain") {
		t.Fatalf("a node on another chain: %v", err)
	}
	f.chain = "main"
	other := slices.Clone(digest)
	other[0] ^= 1
	if _, err := CheckOTSProof(ctx, node, other, proof.Marshal()); err == nil {
		t.Fatal("a proof counts for another digest")
	}
	// only pending attestations: not yet
	pending := &ots.Timestamp{Msg: digest, Attestations: []ots.Attestation{{Tag: ots.TagPending, Payload: []byte("\x15https://a.example.com"), URI: "https://a.example.com"}}}
	if _, err := CheckOTSProof(ctx, node, digest, pending.Marshal()); !errors.Is(err, errOTSNotYet) {
		t.Fatalf("a pending proof: %v", err)
	}
}

// TestUpgradeOTSAsksOnlyTheCalendarSet: the rest of a proof is asked for
// at the calendar the digest was submitted to, never at an address the
// proof names (it comes from outside).
func TestUpgradeOTSAsksOnlyTheCalendarSet(t *testing.T) {
	var elsewhere, set atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		http.NotFound(w, r)
	}))
	defer other.Close()
	digest := CheckpointDigest(1, []byte("x"))
	full, leaf := proofTo(digest, 900000)
	calendar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		set.Add(1)
		if r.URL.Path != "/timestamp/"+hex.EncodeToString(digest) {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(full.Marshal())
	}))
	defer calendar.Close()
	uri := other.URL
	p := []byte{byte(len(uri))}
	p = append(p, uri...)
	pending := &ots.Timestamp{Msg: digest, Attestations: []ots.Attestation{{Tag: ots.TagPending, Payload: p, URI: uri}}}
	if err := upgradeOTS(context.Background(), calendar.Client(), calendar.URL, pending); err != nil {
		t.Fatal(err)
	}
	if elsewhere.Load() != 0 || set.Load() != 1 {
		t.Fatalf("asked elsewhere %d times, the calendar set %d times", elsewhere.Load(), set.Load())
	}
	if pending.Find(leaf) == nil {
		t.Fatal("the answer was not merged")
	}
}
