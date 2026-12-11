package chat_nextcloud

import (
	"regexp"
	"strings"
	"testing"
)

// TestSignature: the signature of the bot API (HMAC-SHA256 over random
// value and text, in hex) is checked in constant time, and a short random
// value or an empty secret never passes.
func TestSignature(t *testing.T) {
	secret := []byte("secret")
	random := strings.Repeat("a", 64)
	body := []byte(`{"type":"Create"}`)
	sig := sign(secret, random, string(body))
	// the value of `echo -n "$random$body" | openssl dgst -sha256 -hmac secret`
	if sig != "3a7748ff8bb1dcf1665306c1778d82eab06cd71eb25f6eb70bb7392b15163099" {
		t.Fatalf("signature %q", sig)
	}
	if !verify(secret, random, strings.ToUpper(sig), body) {
		t.Fatal("a valid signature (any case) was refused")
	}
	for _, c := range []struct {
		name        string
		secret      []byte
		random, sig string
		body        []byte
	}{
		{"other body", secret, random, sig, []byte(`{"type":"Join"}`)},
		{"other random", secret, strings.Repeat("b", 64), sig, body},
		{"other secret", []byte("other"), random, sig, body},
		{"no secret", nil, random, sign(nil, random, string(body)), body},
		{"short random", secret, "abc", sign(secret, "abc", string(body)), body},
		{"empty signature", secret, random, "", body},
	} {
		if verify(c.secret, c.random, c.sig, c.body) {
			t.Errorf("%s: accepted", c.name)
		}
	}
}

// TestActivityText: only chat messages carry text (the content is JSON).
func TestActivityText(t *testing.T) {
	var a activity
	a.Type, a.Object.Type, a.Object.Content = "Create", "Note", `{"message":"/wiki search plan","parameters":{}}`
	if a.text() != "/wiki search plan" {
		t.Fatalf("text %q", a.text())
	}
	a.Object.Content = "not json"
	if a.text() != "" {
		t.Fatal("broken content gave text")
	}
	a.Type, a.Object.Content = "Join", `{"message":"x"}`
	if a.text() != "" {
		t.Fatal("a join gave text")
	}
}

// TestCheckBase: https only, http only when allowed on purpose.
func TestCheckBase(t *testing.T) {
	for base, ok := range map[string]bool{
		"https://cloud.example.com": true, "https://cloud.example.com/nc": true,
		"http://cloud.example.com": false, "ftp://cloud.example.com": false, "cloud.example.com": false,
		"https://cloud.example.com/?x=1": false, "https://cloud example.com": false,
	} {
		if (checkBase(base, false) == nil) != ok {
			t.Errorf("%s: want ok=%v", base, ok)
		}
	}
	if checkBase("http://nextcloud.test", true) != nil {
		t.Error("http with insecure_http refused")
	}
}

// TestCodes: codes are long enough, readable, and their form (case, dash)
// does not matter.
func TestCodes(t *testing.T) {
	re := regexp.MustCompile(`^[A-HJ-NP-Z2-9]{5}-[A-HJ-NP-Z2-9]{5}$`)
	seen := map[string]bool{}
	for range 200 {
		c := newCode()
		if !re.MatchString(c) || seen[c] {
			t.Fatalf("code %q", c)
		}
		seen[c] = true
	}
	if codeHash("abcde-fghjk") != codeHash(" ABCDEFGHJK ") {
		t.Fatal("the form of a code matters")
	}
}

// TestOneLine: titles stay one line and bring no Markdown links of their own.
func TestOneLine(t *testing.T) {
	if got := oneLine("A [link](javascript:x)\n**bold** `code`"); got != "A (link)(javascript:x) bold 'code'" {
		t.Fatalf("%q", got)
	}
	if got := cut("äöü", 2); got != "äö" {
		t.Fatalf("%q", got)
	}
}
