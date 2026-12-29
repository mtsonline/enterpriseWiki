package keys

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Checking OpenTimestamps proofs without an own Bitcoin node: block
// explorers with the Esplora interface (such as blockstream.info and
// mempool.space) give the block headers. An explorer is not trusted:
//
//   - the genesis block must be the one of the chain set;
//   - every header is checked by the wiki itself: its hash (double
//     SHA-256 of the 80 bytes) must be the block hash, and it must carry
//     the proof of work its own difficulty demands; on the main chain the
//     difficulty must also not be below a floor far under the real one;
//   - the block of a proof counts only with otsMinConfirmations headers
//     that follow it, each linked to the one before and with its own
//     proof of work;
//   - with several sources, at least two must answer and every answer
//     must agree (Sources).
//
// Faking a header that passes means producing real Bitcoin blocks; for
// six of them at the difficulty floor the computing work alone costs far
// more than any key log is worth to forge.

// genesis is the hash of block 0 of each chain (as the explorers write it).
var genesis = map[string]string{
	"main":     "000000000019d6689c085ae165831e934ff763ae46a2a6c172b3f1b60a8ce26f",
	"test":     "000000000933ea01ad0ee984209779baaec3ced90fa3f408719526f8d77f4943",
	"testnet4": "00000000da84f2bafbbc53dee25a72ae507ff4914b867c565be350b0da8bf043",
	"signet":   "00000008819873e925422c1ff0f99f7cc9bbb232af63a077a480a3633bee1ef6",
	"regtest":  "0f9188f13cb7b2c71f2a335e3a4fc328bf5beb436012afca590b1a11466e2206",
}

// mainFloor is the largest target a header of the main chain may have:
// difficulty 10^13. The real difficulty passed it in 2019 and has stayed
// far above it.
var mainFloor = new(big.Int).Div(new(big.Int).Lsh(big.NewInt(0xffff), 208), big.NewInt(10_000_000_000_000))

const (
	maxExplorerAnswer = 4096
	explorerTries     = 3
	explorerTimeout   = 10 * time.Second
)

// explorerRetryWait is the first wait before asking an explorer again
// (a variable so that tests need not wait).
var explorerRetryWait = time.Second

// ErrExplorerUnavailable marks an explorer that did not answer after all
// tries: no answer in time, refused for a moment (429) or failed (5xx). It
// says nothing about the chain; a wrong or lying answer is another error.
var ErrExplorerUnavailable = errors.New("explorer not available")

// unavailable wraps the last failure of an explorer that did not answer;
// it is ErrExplorerUnavailable and unwraps to that failure.
type unavailable struct{ err error }

func (u unavailable) Error() string {
	return u.err.Error() + " (" + ErrExplorerUnavailable.Error() + ")"
}
func (u unavailable) Unwrap() error        { return u.err }
func (u unavailable) Is(target error) bool { return target == ErrExplorerUnavailable }

// Explorer reads block headers from one Esplora interface.
type Explorer struct {
	URL    string // e.g. https://blockstream.info/api
	Chain  string
	Client *http.Client
}

// get asks the explorer; a public service that does not answer in time,
// refuses for a moment (429) or fails (5xx) is asked again, at most
// explorerTries times with growing waits. A clear answer (such as 404 for
// a block not mined yet) is never asked again.
func (e *Explorer) get(ctx context.Context, path string) (string, error) {
	var last error
	for try := range explorerTries {
		if try > 0 {
			select {
			case <-ctx.Done():
				return "", unavailable{last}
			case <-time.After(time.Duration(try) * explorerRetryWait):
			}
		}
		body, retry, err := e.getOnce(ctx, path)
		if err == nil || !retry {
			return body, err
		}
		last = err
	}
	return "", unavailable{last}
}

// getOnce asks once and says whether asking again could help.
func (e *Explorer) getOnce(ctx context.Context, path string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, explorerTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.URL+path, nil)
	if err != nil {
		return "", false, err
	}
	res, err := e.Client.Do(req)
	if err != nil {
		return "", true, fmt.Errorf("explorer %s: %w", e.URL, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxExplorerAnswer+1))
	if err != nil {
		return "", true, fmt.Errorf("explorer %s: %w", e.URL, err)
	}
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
		return "", true, fmt.Errorf("explorer %s: status %d", e.URL, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK || len(raw) > maxExplorerAnswer {
		return "", false, fmt.Errorf("explorer %s: status %d", e.URL, res.StatusCode)
	}
	return strings.TrimSpace(string(raw)), false, nil
}

// hashAt returns the hash of the block at height (64 hex digits).
func (e *Explorer) hashAt(ctx context.Context, height uint64) (string, error) {
	h, err := e.get(ctx, "/block-height/"+strconv.FormatUint(height, 10))
	if err != nil {
		return "", err
	}
	if b, err := hex.DecodeString(h); err != nil || len(b) != 32 {
		return "", fmt.Errorf("explorer %s: not a block hash", e.URL)
	}
	return strings.ToLower(h), nil
}

// rawHeader is a parsed 80-byte block header.
type rawHeader struct {
	hash       string // as explorers write it (byte order reversed)
	prev       string
	merkleRoot []byte // byte order of the block
	time       time.Time
}

// headerOf reads the header of block hash and checks it: its hash, its
// proof of work and, on the main chain, the difficulty floor.
func (e *Explorer) headerOf(ctx context.Context, hash string) (rawHeader, error) {
	h, err := e.get(ctx, "/block/"+hash+"/header")
	if err != nil {
		return rawHeader{}, err
	}
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != 80 {
		return rawHeader{}, fmt.Errorf("explorer %s: not a block header", e.URL)
	}
	return checkHeader(b, hash, e.Chain)
}

// checkHeader checks an 80-byte header against the block hash it should
// have and the proof of work its difficulty demands.
func checkHeader(b []byte, hash, chain string) (rawHeader, error) {
	first := sha256.Sum256(b)
	second := sha256.Sum256(first[:])
	id := slices.Clone(second[:])
	slices.Reverse(id)
	if hex.EncodeToString(id) != hash {
		return rawHeader{}, errors.New("bitcoin: the header does not have the hash of its block")
	}
	target, ok := compactTarget(binary.LittleEndian.Uint32(b[72:76]))
	if !ok {
		return rawHeader{}, errors.New("bitcoin: invalid difficulty in a header")
	}
	if new(big.Int).SetBytes(id).Cmp(target) > 0 {
		return rawHeader{}, errors.New("bitcoin: a header without the proof of work its difficulty demands")
	}
	if chain == "main" && target.Cmp(mainFloor) > 0 {
		return rawHeader{}, errors.New("bitcoin: a header with a difficulty far below the main chain's")
	}
	prev := slices.Clone(b[4:36])
	slices.Reverse(prev)
	return rawHeader{hash: hash, prev: hex.EncodeToString(prev), merkleRoot: slices.Clone(b[36:68]),
		time: time.Unix(int64(binary.LittleEndian.Uint32(b[68:72])), 0).UTC()}, nil
}

// compactTarget decodes the difficulty target of a header ("bits").
func compactTarget(bits uint32) (*big.Int, bool) {
	exp := uint(bits >> 24)
	mant := int64(bits & 0x007fffff)
	if bits&0x00800000 != 0 || mant == 0 || exp > 32 {
		return nil, false // negative, zero or larger than 256 bits
	}
	t := big.NewInt(mant)
	if exp <= 3 {
		return t.Rsh(t, 8*(3-exp)), true
	}
	return t.Lsh(t, 8*(exp-3)), true
}

// Check makes sure the explorer answers and serves the chain set.
func (e *Explorer) Check(ctx context.Context) error {
	want, ok := genesis[e.Chain]
	if !ok {
		return fmt.Errorf("bitcoin: unknown chain %q", e.Chain)
	}
	got, err := e.hashAt(ctx, 0)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("explorer %s: serves another chain than %q", e.URL, e.Chain)
	}
	return nil
}

// Header returns the checked header of the block at height; Confirmations
// counts the block and the checked headers that follow it (at most
// otsMinConfirmations).
func (e *Explorer) Header(ctx context.Context, height uint64) (BlockHeader, error) {
	if err := e.Check(ctx); err != nil {
		return BlockHeader{}, err
	}
	hash, err := e.hashAt(ctx, height)
	if err != nil {
		return BlockHeader{}, err
	}
	first, err := e.headerOf(ctx, hash)
	if err != nil {
		return BlockHeader{}, err
	}
	out := BlockHeader{Height: height, Hash: hash, MerkleRoot: first.merkleRoot, Time: first.time, Confirmations: 1}
	prev := hash
	for i := uint64(1); i < otsMinConfirmations; i++ {
		next, err := e.hashAt(ctx, height+i)
		if errors.Is(err, ErrExplorerUnavailable) {
			// no answer says nothing about the chain: never fewer
			// confirmations because a service refused for a moment
			return BlockHeader{}, err
		}
		if err != nil {
			break // not mined yet (or the explorer is behind): fewer confirmations
		}
		h, err := e.headerOf(ctx, next)
		if err != nil {
			return BlockHeader{}, err
		}
		if h.prev != prev {
			return BlockHeader{}, fmt.Errorf("explorer %s: block %d does not follow block %d", e.URL, height+i, height+i-1)
		}
		prev = next
		out.Confirmations++
	}
	return out, nil
}

// HeaderSource gives the checked header of the block at a height on the
// chain set: a Bitcoin node, an explorer, or several of them (Sources).
type HeaderSource interface {
	Check(ctx context.Context) error
	Header(ctx context.Context, height uint64) (BlockHeader, error)
}

// Sources asks several header sources and accepts an answer only when at
// least min(2, number of sources) of them answer and all answers agree.
type Sources []HeaderSource

func (s Sources) need() int { return min(2, len(s)) }

// Check: enough sources answer and serve the chain set.
func (s Sources) Check(ctx context.Context) error {
	var errs []error
	ok := 0
	for _, src := range s {
		if err := src.Check(ctx); err != nil {
			errs = append(errs, err)
			continue
		}
		ok++
	}
	if ok < s.need() {
		return fmt.Errorf("bitcoin: %d of %d sources answer: %w", ok, len(s), errors.Join(errs...))
	}
	return nil
}

// Header asks every source; disagreement is an error, never a choice.
func (s Sources) Header(ctx context.Context, height uint64) (BlockHeader, error) {
	var got []BlockHeader
	var errs []error
	for _, src := range s {
		h, err := src.Header(ctx, height)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		got = append(got, h)
	}
	if len(got) < s.need() {
		return BlockHeader{}, fmt.Errorf("bitcoin: %d of %d sources answer: %w", len(got), len(s), errors.Join(errs...))
	}
	out := got[0]
	for _, h := range got[1:] {
		if h.Hash != out.Hash || !bytes.Equal(h.MerkleRoot, out.MerkleRoot) {
			return BlockHeader{}, fmt.Errorf("bitcoin: the sources disagree about block %d", height)
		}
		out.Confirmations = min(out.Confirmations, h.Confirmations)
	}
	return out, nil
}
