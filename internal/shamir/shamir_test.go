package shamir

import (
	"bytes"
	"crypto/rand"
	"strings"
	"testing"
)

// vectorSecret and vectorShares are shared with web/tests/unit/shamir.test.ts:
// both sides must read the same shares to the same secret.
var vectorSecret = []byte("enterprise wiki emergency code!!")

var vectorShares = []string{
	"EWK1-3-1-YWHN-IBOS-2AJM-TE6F-ICL4-SC6J-YDC4-3BOS-A7CY-5Q6Z-YDBQ-7REF-IGAQ-RWKU",
	"EWK1-3-2-5FRS-P6NL-NCU7-W5AY-VY5X-XLVZ-HEJP-MO2O-VCVV-KCXI-KBG6-5ICA-46XA-QQW4",
	"EWK1-3-3-JGBY-PGIL-ZDEV-XFFY-Z3N5-XTQZ-3GZF-NW7O-ZAF3-LKSI-WDWY-4AFA-Q4HA-V4YU",
	"EWK1-3-4-C4A7-ELPF-K6ZV-6IAH-ASCX-F3WI-G45W-364N-32AL-K6KF-LLYG-TPP2-VZMQ-Q4VP",
	"EWK1-3-5-W7QV-ETKF-67J7-7QFH-MRS5-FDTI-26N4-2GZN-XYQF-LWPF-XJIA-SHI2-Z34Q-MVJF",
}

// vectorRandom is the fixed "random" of the vector.
func vectorRandom() *bytes.Reader {
	r := make([]byte, 256)
	for i := range r {
		r[i] = byte(i*37 + 11)
	}
	return bytes.NewReader(r)
}

func TestVector(t *testing.T) {
	shares, err := Split(vectorSecret, 5, 3, vectorRandom())
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range shares {
		if s.String() != vectorShares[i] {
			t.Fatalf("share %d: %s, want %s", i+1, s, vectorShares[i])
		}
	}
	// any three, in any order, written with spaces and small letters
	var parsed []Share
	for _, i := range []int{4, 1, 2} {
		s, err := Parse(strings.ToLower(strings.ReplaceAll(vectorShares[i], "-", " - ")))
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, s)
	}
	got, err := Combine(parsed)
	if err != nil || !bytes.Equal(got, vectorSecret) {
		t.Fatalf("combined: %q %v", got, err)
	}
}

// TestSplitCombine: every set of k shares gives the secret back; k-1 do
// not; shares of different splits do not mix.
func TestSplitCombine(t *testing.T) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ n, k int }{{2, 2}, {3, 2}, {5, 3}, {10, 10}, {255, 2}} {
		shares, err := Split(secret, c.n, c.k, nil)
		if err != nil {
			t.Fatal(err)
		}
		// a window of k shares at every start
		for start := 0; start+c.k <= c.n; start += max(1, c.n/7) {
			got, err := Combine(shares[start : start+c.k])
			if err != nil || !bytes.Equal(got, secret) {
				t.Fatalf("n=%d k=%d from %d: %v", c.n, c.k, start, err)
			}
		}
		if _, err := Combine(shares[:c.k-1]); err == nil {
			t.Fatalf("n=%d k=%d: k-1 shares combined", c.n, c.k)
		}
	}
	a, _ := Split(secret, 3, 2, nil)
	b, _ := Split(secret, 3, 3, nil)
	if _, err := Combine([]Share{a[0], b[1], b[2]}); err == nil {
		t.Fatal("shares of two splits combined")
	}
	if _, err := Combine([]Share{a[0], a[0]}); err == nil {
		t.Fatal("the same share twice combined")
	}
	for _, bad := range []struct{ n, k int }{{1, 1}, {3, 1}, {2, 3}, {256, 2}} {
		if _, err := Split(secret, bad.n, bad.k, nil); err == nil {
			t.Fatalf("split n=%d k=%d", bad.n, bad.k)
		}
	}
}

// TestParseFindsMistakes: a mistyped share is noticed by its check.
func TestParseFindsMistakes(t *testing.T) {
	s := vectorShares[0]
	typo := strings.Replace(s, "YWHN", "YWHM", 1)
	if _, err := Parse(typo); err == nil {
		t.Fatal("a mistyped share was read")
	}
	for _, bad := range []string{"", "EWK1", "EWK2-3-1-AAAA-AAAA", "hello"} {
		if _, err := Parse(bad); err == nil {
			t.Fatalf("%q read as a share", bad)
		}
	}
}

// TestFieldTables: the tables multiply like the slow multiplication.
func TestFieldTables(t *testing.T) {
	for a := 0; a < 256; a++ {
		for b := 0; b < 256; b++ {
			if mul(byte(a), byte(b)) != mulSlow(byte(a), byte(b)) {
				t.Fatalf("mul(%d,%d)", a, b)
			}
			if b != 0 && mul(div(byte(a), byte(b)), byte(b)) != byte(a) {
				t.Fatalf("div(%d,%d)", a, b)
			}
		}
	}
}
