package main

import "testing"

// TestNormalAddress: only a single bare address passes, in lower case.
func TestNormalAddress(t *testing.T) {
	for in, want := range map[string]string{
		"Reader@Example.com":  "reader@example.com",
		" a.b+c@example.com ": "a.b+c@example.com",
	} {
		if got, err := normalAddress(in); err != nil || got != want {
			t.Fatalf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "no address", "Eve <eve@example.com>", "a@example.com, b@example.com", "a@example.com\r\nBcc: c@example.com", "<a@example.com>"} {
		if _, err := normalAddress(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// TestAddressHash: the hash ignores the case of the address.
func TestAddressHash(t *testing.T) {
	if addressHash("A@Example.com") != addressHash("a@example.com") {
		t.Fatal("the hash depends on the case")
	}
}

// TestNormalLang: a language of a contact in the wiki's form; what is no
// language tag is refused.
func TestNormalLang(t *testing.T) {
	for in, want := range map[string]string{"": "", " DE ": "de", "pt-BR": "pt-BR", "PT-br": "pt-br", "gsw": "gsw"} {
		if got, ok := normalLang(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"Deutsch", "de-", "-de", "d", "de_AT", "de-AT-x", "d e"} {
		if _, ok := normalLang(in); ok {
			t.Errorf("%q: accepted", in)
		}
	}
}
