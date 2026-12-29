package keys

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// regtestBits is the easiest difficulty (regtest): about every second
// nonce gives a valid proof of work, so the test mines in microseconds.
const regtestBits = 0x207fffff

// mineHeader makes an 80-byte header on top of prev (block-order bytes)
// with merkle root and a valid proof of work, and returns it with its hash
// as explorers write it.
func mineHeader(t *testing.T, prev, merkle []byte, bits uint32) ([]byte, string) {
	t.Helper()
	b := make([]byte, 80)
	binary.LittleEndian.PutUint32(b[0:4], 0x20000000)
	copy(b[4:36], prev)
	copy(b[36:68], merkle)
	binary.LittleEndian.PutUint32(b[68:72], 1700000000)
	binary.LittleEndian.PutUint32(b[72:76], bits)
	target, _ := compactTarget(bits)
	for nonce := uint32(0); nonce < 1<<20; nonce++ {
		binary.LittleEndian.PutUint32(b[76:80], nonce)
		first := sha256.Sum256(b)
		second := sha256.Sum256(first[:])
		id := slices.Clone(second[:])
		slices.Reverse(id)
		if new(big.Int).SetBytes(id).Cmp(target) <= 0 {
			return b, hex.EncodeToString(id)
		}
	}
	t.Fatal("no nonce found")
	return nil, ""
}

// fakeEsplora serves a chain of headers. Only for this unit test;
// TestRealExplorer checks a real proof against real explorers.
type fakeEsplora struct {
	genesis string
	hashes  []string // by height, from 1
	headers map[string][]byte
}

func (f *fakeEsplora) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/block-height/0":
		_, _ = w.Write([]byte(f.genesis))
	case strings.HasPrefix(r.URL.Path, "/block-height/"):
		h, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/block-height/"))
		if h < 1 || h > len(f.hashes) {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(f.hashes[h-1]))
	case strings.HasPrefix(r.URL.Path, "/block/") && strings.HasSuffix(r.URL.Path, "/header"):
		b, ok := f.headers[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/block/"), "/header")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(hex.EncodeToString(b)))
	default:
		http.NotFound(w, r)
	}
}

// chain mines n linked headers; block 1 carries root.
func chain(t *testing.T, n int, root []byte) *fakeEsplora {
	f := &fakeEsplora{genesis: genesis["regtest"], headers: map[string][]byte{}}
	prev := make([]byte, 32)
	for i := 0; i < n; i++ {
		merkle := make([]byte, 32)
		_, _ = rand.Read(merkle) // every chain differs
		if i == 0 {
			merkle = root
		}
		b, hash := mineHeader(t, prev, merkle, regtestBits)
		f.hashes = append(f.hashes, hash)
		f.headers[hash] = b
		id, _ := hex.DecodeString(hash)
		slices.Reverse(id)
		prev = id
	}
	return f
}

func explorerFor(t *testing.T, f http.Handler, chainName string) *Explorer {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &Explorer{URL: srv.URL, Chain: chainName, Client: srv.Client()}
}

// TestExplorer: headers are checked by the wiki itself (hash, proof of
// work, link to the block before, difficulty floor on the main chain,
// genesis of the chain), and several sources must agree.
func TestExplorer(t *testing.T) {
	ctx := context.Background()
	root := make([]byte, 32)
	root[31] = 0x42
	good := chain(t, 7, root)
	e := explorerFor(t, good, "regtest")
	h, err := e.Header(ctx, 1)
	if err != nil || h.Confirmations != 6 || string(h.MerkleRoot) != string(root) || h.Hash != good.hashes[0] {
		t.Fatalf("a good chain: %v %+v", err, h)
	}
	if h, err := e.Header(ctx, 5); err != nil || h.Confirmations != 3 {
		t.Fatalf("near the tip: %v %+v", err, h)
	}

	// a header that does not have its block's hash
	bad := chain(t, 7, root)
	bad.headers[bad.hashes[0]][40] ^= 1
	if _, err := explorerFor(t, bad, "regtest").Header(ctx, 1); err == nil {
		t.Fatal("a changed header counted")
	}
	// a header whose hash does not meet its difficulty (difficulty 1: a
	// random hash meets it with a chance of about 2^-32)
	weak := chain(t, 7, root)
	hb := weak.headers[weak.hashes[0]]
	delete(weak.headers, weak.hashes[0])
	binary.LittleEndian.PutUint32(hb[72:76], 0x1d00ffff)
	first := sha256.Sum256(hb)
	second := sha256.Sum256(first[:])
	id := slices.Clone(second[:])
	slices.Reverse(id)
	weak.hashes[0] = hex.EncodeToString(id)
	weak.headers[weak.hashes[0]] = hb
	if _, err := explorerFor(t, weak, "regtest").Header(ctx, 1); err == nil || !strings.Contains(err.Error(), "proof of work") {
		t.Fatalf("a header without proof of work: %v", err)
	}
	// a following block that does not link to the one before
	other := chain(t, 7, root)
	unlinked := chain(t, 7, root)
	unlinked.hashes[2] = other.hashes[2]
	unlinked.headers[other.hashes[2]] = other.headers[other.hashes[2]]
	if _, err := explorerFor(t, unlinked, "regtest").Header(ctx, 1); err == nil || !strings.Contains(err.Error(), "does not follow") {
		t.Fatalf("an unlinked chain: %v", err)
	}
	// another chain than the one set
	if _, err := explorerFor(t, good, "main").Header(ctx, 1); err == nil || !strings.Contains(err.Error(), "another chain") {
		t.Fatalf("the wrong genesis: %v", err)
	}
	// on the main chain, a header with a regtest difficulty is far too easy
	cheap := chain(t, 7, root)
	cheap.genesis = genesis["main"]
	if _, err := explorerFor(t, cheap, "main").Header(ctx, 1); err == nil || !strings.Contains(err.Error(), "difficulty") {
		t.Fatalf("a cheap header on the main chain: %v", err)
	}

	// several sources: agreement counts, disagreement and silence do not
	twin := explorerFor(t, good, "regtest")
	if h, err := (Sources{e, twin}).Header(ctx, 1); err != nil || h.Confirmations != 6 {
		t.Fatalf("two agreeing sources: %v %+v", err, h)
	}
	liar := explorerFor(t, chain(t, 7, make([]byte, 32)), "regtest")
	if _, err := (Sources{e, liar}).Header(ctx, 1); err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("two disagreeing sources: %v", err)
	}
	silent := explorerFor(t, http.NotFoundHandler(), "regtest")
	if _, err := (Sources{e, silent}).Header(ctx, 1); err == nil {
		t.Fatal("one answer of two counted")
	}
	if _, err := (Sources{e, twin, silent}).Header(ctx, 1); err != nil {
		t.Fatalf("two answers of three: %v", err)
	}
}

// TestExplorerRetry: an explorer that refuses for a moment (429), fails
// (5xx) or does not answer is asked again; a clear 404 is not.
func TestExplorerRetry(t *testing.T) {
	explorerRetryWait = time.Millisecond
	ctx := context.Background()
	root := make([]byte, 32)
	good := chain(t, 7, root)
	var calls atomic.Int32
	flaky := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusBadGateway)
		default:
			good.ServeHTTP(w, r)
		}
	})
	if _, err := explorerFor(t, flaky, "regtest").Header(ctx, 1); err != nil {
		t.Fatalf("after two refusals: %v", err)
	}
	calls.Store(0)
	always := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	if _, err := explorerFor(t, always, "regtest").Header(ctx, 1); err == nil || calls.Load() != explorerTries || !errors.Is(err, ErrExplorerUnavailable) {
		t.Fatalf("always failing: %v after %d calls", err, calls.Load())
	}
	calls.Store(0)
	missing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	})
	if _, err := explorerFor(t, missing, "regtest").Header(ctx, 1); err == nil || calls.Load() != 1 || errors.Is(err, ErrExplorerUnavailable) {
		t.Fatalf("404: %v after %d calls", err, calls.Load())
	}
	// a later block that does not answer (429) is no missing block: the
	// header is not given with fewer confirmations, the explorer is
	// unavailable (seen in the real test, 29.12.2026)
	refuseLater := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/block-height/3" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		good.ServeHTTP(w, r)
	})
	if h, err := explorerFor(t, refuseLater, "regtest").Header(ctx, 1); !errors.Is(err, ErrExplorerUnavailable) {
		t.Fatalf("a later block refused: %v %+v", err, h)
	}
}

// TestOnlyUnavailable: the real test is skipped only when every source
// that failed did not answer; one wrong answer among them fails it.
func TestOnlyUnavailable(t *testing.T) {
	down := unavailable{errors.New("explorer https://a.example.com: status 429")}
	wrong := errors.New("bitcoin: the header does not have the hash of its block")
	both := fmt.Errorf("bitcoin: %d of %d sources answer: %w", 0, 2, errors.Join(down, down))
	mixed := fmt.Errorf("bitcoin: %d of %d sources answer: %w", 0, 2, errors.Join(down, wrong))
	if !onlyUnavailable(both) || onlyUnavailable(mixed) || onlyUnavailable(wrong) {
		t.Fatalf("both %v, mixed %v, wrong %v", onlyUnavailable(both), onlyUnavailable(mixed), onlyUnavailable(wrong))
	}
}
