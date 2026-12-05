// Package shamir splits a secret into n shares of which any k give it back,
// and fewer than k tell nothing about it (Shamir's secret sharing, 1979,
// over the field GF(2^8) with the polynomial of AES, x^8+x^4+x^3+x+1).
//
// The wiki uses it for the emergency code of the key management (K3c): the
// browser splits the code (web/src/core/shamir.ts, the same method and the
// same text form, checked by shared test vectors) and people keep the
// shares on paper; later the trust store shares data keys the same way.
//
// A share as text: "EWK1-" k "-" x "-" the bytes in Base32 (RFC 4648, no
// padding) in groups of four, "-" and a check of four characters (the
// start of SHA-256 over the text before it). Spaces and case do not
// matter when a share is read back.
package shamir

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// MaxShares is the most shares the field allows (x from 1 to 255).
const MaxShares = 255

// Share is one share: its point x and one byte of y per byte of the secret.
type Share struct {
	K int    // how many shares give the secret back
	X byte   // 1..255
	Y []byte // as long as the secret
}

var expTab, logTab [256]byte

func init() {
	// 3 generates the multiplicative group of GF(2^8) with the AES polynomial
	x := byte(1)
	for i := 0; i < 255; i++ {
		expTab[i] = x
		logTab[x] = byte(i)
		x = mulSlow(x, 3)
	}
	expTab[255] = expTab[0]
}

// mulSlow multiplies in GF(2^8) bit by bit (only to build the tables).
func mulSlow(a, b byte) byte {
	var p byte
	for b != 0 {
		if b&1 != 0 {
			p ^= a
		}
		hi := a & 0x80
		a <<= 1
		if hi != 0 {
			a ^= 0x1b
		}
		b >>= 1
	}
	return p
}

func mul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return expTab[(int(logTab[a])+int(logTab[b]))%255]
}

func div(a, b byte) byte {
	if a == 0 {
		return 0
	}
	return expTab[(int(logTab[a])-int(logTab[b])+255)%255]
}

// Split splits secret into n shares, any k of which give it back. rnd
// gives the random coefficients (crypto/rand.Reader when nil).
func Split(secret []byte, n, k int, rnd io.Reader) ([]Share, error) {
	if k < 2 || k > n || n > MaxShares {
		return nil, fmt.Errorf("shamir: need 2 <= k <= n <= %d", MaxShares)
	}
	if len(secret) == 0 {
		return nil, errors.New("shamir: empty secret")
	}
	if rnd == nil {
		rnd = rand.Reader
	}
	coef := make([]byte, (k-1)*len(secret))
	if _, err := io.ReadFull(rnd, coef); err != nil {
		return nil, err
	}
	shares := make([]Share, n)
	for i := range shares {
		x := byte(i + 1)
		y := make([]byte, len(secret))
		for b, s := range secret {
			// Horner: ((a_{k-1} x + a_{k-2}) x + …) x + s
			acc := byte(0)
			for c := k - 2; c >= 0; c-- {
				acc = mul(acc, x) ^ coef[c*len(secret)+b]
			}
			y[b] = mul(acc, x) ^ s
		}
		shares[i] = Share{K: k, X: x, Y: y}
	}
	return shares, nil
}

// Combine gives the secret back from at least k shares of one split.
func Combine(shares []Share) ([]byte, error) {
	if len(shares) == 0 {
		return nil, errors.New("shamir: no shares")
	}
	k, size := shares[0].K, len(shares[0].Y)
	if k < 2 || len(shares) < k {
		return nil, fmt.Errorf("shamir: %d shares are needed", k)
	}
	seen := map[byte]bool{}
	for _, s := range shares {
		if s.K != k || len(s.Y) != size || s.X == 0 || seen[s.X] {
			return nil, errors.New("shamir: the shares do not belong together")
		}
		seen[s.X] = true
	}
	use := shares[:k]
	secret := make([]byte, size)
	for i, si := range use {
		// Lagrange basis at 0: prod x_j / (x_j - x_i), minus is xor
		l := byte(1)
		for j, sj := range use {
			if i != j {
				l = mul(l, div(sj.X, sj.X^si.X))
			}
		}
		for b := range secret {
			secret[b] ^= mul(si.Y[b], l)
		}
	}
	return secret, nil
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// check is the start of SHA-256 over the text of a share before it.
func check(head string) string {
	sum := sha256.Sum256([]byte(head))
	return b32.EncodeToString(sum[:])[:4]
}

// String is the share as text.
func (s Share) String() string {
	data := b32.EncodeToString(s.Y)
	var groups []string
	for len(data) > 4 {
		groups = append(groups, data[:4])
		data = data[4:]
	}
	groups = append(groups, data)
	head := fmt.Sprintf("EWK1-%d-%d-%s", s.K, s.X, strings.Join(groups, "-"))
	return head + "-" + check(head)
}

// Parse reads a share written by String (spaces and case do not matter).
func Parse(text string) (Share, error) {
	t := strings.ToUpper(strings.Join(strings.Fields(text), ""))
	parts := strings.Split(t, "-")
	if len(parts) < 5 || parts[0] != "EWK1" {
		return Share{}, errors.New("shamir: not a share")
	}
	head := strings.Join(parts[:len(parts)-1], "-")
	if check(head) != parts[len(parts)-1] {
		return Share{}, errors.New("shamir: the share is mistyped (check does not fit)")
	}
	k, err1 := strconv.Atoi(parts[1])
	x, err2 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || k < 2 || k > MaxShares || x < 1 || x > MaxShares {
		return Share{}, errors.New("shamir: not a share")
	}
	y, err := b32.DecodeString(strings.Join(parts[3:len(parts)-1], ""))
	if err != nil || len(y) == 0 {
		return Share{}, errors.New("shamir: not a share")
	}
	return Share{K: k, X: byte(x), Y: y}, nil
}
