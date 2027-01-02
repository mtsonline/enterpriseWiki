package main

import (
	"strings"
	"testing"
)

// TestPreferencesToken: one token per address and key, the same for any
// case of the address, in base64url; another key makes another token.
func TestPreferencesToken(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	a, b := preferencesToken(key, "Ann@Example.com"), preferencesToken(key, "ann@example.com")
	if a != b || len(a) != 43 || strings.ContainsAny(a, "+/=") {
		t.Fatalf("tokens %q and %q", a, b)
	}
	if preferencesToken([]byte(strings.Repeat("x", 32)), "ann@example.com") == a || preferencesToken(key, "bob@example.com") == a {
		t.Fatal("a token does not depend on the key and the address")
	}
	p := preferenceLinks{url: "https://wiki.example.com/e/7", key: key}
	if got := p.link("ann@example.com"); got != "https://wiki.example.com/e/7?t="+a {
		t.Fatalf("the link: %q", got)
	}
}

// TestPreferencesInMail: with a page of subscriptions every e-mail of an
// issue links to it, in its language, as text and as HTML; a test does not.
func TestPreferencesInMail(t *testing.T) {
	page := issueContent{Versions: map[string]issueVersion{"de": {Subject: "S", Text: "T", HTML: "<p>T</p>"}, "en": {Subject: "S", Text: "T", HTML: "<p>T</p>"}}}
	_, text, html := mailParts(page, letters{preferences: true})
	for _, want := range []string{"Ihre Abos verwalten: {{var.preferences_url}}", "Manage your subscriptions: {{var.preferences_url}}",
		`href=\"{{var.preferences_url}}\"\u003eIhre Abos verwalten`, `href=\"{{var.preferences_url}}\"\u003eManage your subscriptions`} {
		if !strings.Contains(string(text)+string(html), want) {
			t.Errorf("the e-mail lacks %q:\n%s\n%s", want, text, html)
		}
	}
	_, text, html = mailParts(page, letters{})
	if strings.Contains(string(text)+string(html), "preferences_url") {
		t.Fatalf("a link without a page of subscriptions: %s %s", text, html)
	}
	if strings.Contains(htmlFooter("", "en", false, false), "preferences_url") {
		t.Fatal("a test links to the page of subscriptions")
	}
}
