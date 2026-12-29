package keys

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/keys/ots"
)

// detachedProof splits a proof file (.ots) of a SHA-256 digest into the
// digest and the proof (header: magic, version 1, operation SHA-256).
func detachedProof(t *testing.T, b []byte) ([]byte, []byte) {
	t.Helper()
	magic := []byte("\x00OpenTimestamps\x00\x00Proof\x00\xbf\x89\xe2\xe8\x84\xe8\x92\x94")
	if !bytes.HasPrefix(b, magic) || len(b) < len(magic)+2+32 || b[len(magic)] != 1 || b[len(magic)+1] != ots.OpSHA256 {
		t.Fatal("not a detached proof of a SHA-256 digest")
	}
	rest := b[len(magic)+2:]
	return rest[:32], rest[32:]
}

// TestRealExplorer checks a real, current proof of the Bitcoin main chain
// (the example gdp2q25-2nd.pdf.ots of the OpenTimestamps client, block
// 912095) against the real public explorers (tests/keystores/explorer.sh):
// the headers are checked by the wiki itself, both explorers must agree,
// and the proof does not count for another digest or chain.
func TestRealExplorer(t *testing.T) {
	dir, list := os.Getenv("EWIKI_TEST_OTS_EXAMPLES"), os.Getenv("EWIKI_TEST_EXPLORERS")
	if dir == "" || list == "" {
		t.Skip("EWIKI_TEST_OTS_EXAMPLES or EWIKI_TEST_EXPLORERS not set (tests/keystores/explorer.sh)")
	}
	file, err := os.ReadFile(filepath.Join(dir, "gdp2q25-2nd.pdf.ots"))
	if err != nil {
		t.Fatal(err)
	}
	digest, proof := detachedProof(t, file)
	ctx := context.Background()
	client := &http.Client{Timeout: 30 * time.Second}
	var src Sources
	for _, u := range strings.Fields(list) {
		src = append(src, &Explorer{URL: u, Chain: "main", Client: client})
	}
	// public services refuse runners of the CI now and then: up to three
	// tries a minute apart; if one still does not answer, the test is
	// skipped with a warning (decision of the project owner of
	// 29.12.2026). A wrong or disagreeing answer always fails; the rule
	// that both must agree is tested in full with services built in the
	// tests (bitcoin_explorer_test.go).
	var b BlockHeader
	for try := 1; ; try++ {
		b, err = CheckOTSProof(ctx, src, digest, proof)
		if err == nil || !onlyUnavailable(err) {
			break
		}
		if try == 3 {
			fmt.Printf("::warning title=TestRealExplorer::a public explorer did not answer three times: %v\n", err)
			t.Skipf("WARNING: a public explorer did not answer three times, a minute apart: %v", err)
		}
		t.Logf("try %d: a public explorer did not answer, again in a minute: %v", try, err)
		time.Sleep(time.Minute)
	}
	if err != nil || b.Height != 912095 || b.Confirmations != otsMinConfirmations {
		t.Fatalf("the real proof: %v %+v", err, b)
	}
	if b.Time.Year() != 2025 {
		t.Fatalf("block time %s", b.Time)
	}
	// another digest does not reach the block
	other := bytes.Clone(digest)
	other[0] ^= 1
	if _, err := CheckOTSProof(ctx, src, other, proof); err == nil {
		t.Fatal("the proof counts for another digest")
	}
	// the same explorers asked for another chain refuse
	wrong := Sources{&Explorer{URL: src[0].(*Explorer).URL, Chain: "test", Client: client}}
	if _, err := CheckOTSProof(ctx, wrong, digest, proof); err == nil || !strings.Contains(err.Error(), "another chain") {
		t.Fatalf("the main chain as testnet: %v", err)
	}
}

// onlyUnavailable reports whether err comes only from explorers that did
// not answer: each error joined into it is ErrExplorerUnavailable. One
// wrong answer among them is not unavailability.
func onlyUnavailable(err error) bool {
	if !errors.Is(err, ErrExplorerUnavailable) {
		return false
	}
	for e := err; e != nil; {
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, inner := range j.Unwrap() {
				if !errors.Is(inner, ErrExplorerUnavailable) {
					return false
				}
			}
			return true
		}
		e = errors.Unwrap(e)
	}
	return true
}
