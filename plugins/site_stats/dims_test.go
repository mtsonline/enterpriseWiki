package site_stats

import (
	"strings"
	"testing"
)

// TestReferrerDomain: only the well-formed domain of another site is
// kept, never the wiki's own, an address with a path or anything odd.
func TestReferrerDomain(t *testing.T) {
	base := "https://wiki.example.org"
	for ref, want := range map[string]string{
		"news.example.com":                "news.example.com",
		"WWW.Example.COM":                 "example.com",
		"wiki.example.org":                "",
		"www.wiki.example.org":            "",
		"example.com/path":                "",
		"evil.example/<script>":           "",
		"localhost":                       "",
		"127.0.0.1":                       "",
		"-bad.example.com":                "",
		strings.Repeat("a.", 130) + "com": "",
		"":                                "",
	} {
		if got := referrerDomain(ref, base); got != want {
			t.Errorf("referrerDomain(%q) = %q, want %q", ref, got, want)
		}
	}
}

// TestDeviceOf sorts common browser names.
func TestDeviceOf(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Mobile/15E148":      "phone",
		"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 Mobile Safari": "phone",
		"Mozilla/5.0 (Linux; Android 15; SM-X910) AppleWebKit/537.36 Safari/537.36": "tablet",
		"Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X)":                             "tablet",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/159.0": "desktop",
		"": "desktop",
	} {
		if got := deviceOf(ua); got != want {
			t.Errorf("deviceOf(%q) = %q, want %q", ua, got, want)
		}
	}
}

// TestTerm makes search terms comparable and short.
func TestTerm(t *testing.T) {
	if got := term("  Holiday \t PLAN\n"); got != "holiday plan" {
		t.Errorf("term: %q", got)
	}
	if got := term("a\u0000b"); got != "a b" {
		t.Errorf("control characters: %q", got)
	}
	if got := []rune(term(strings.Repeat("ä", 300))); len(got) != maxTerm {
		t.Errorf("length: %d", len(got))
	}
}

// TestIsBot finds programs that name themselves, and none at all.
func TestIsBot(t *testing.T) {
	for ua, want := range map[string]bool{
		"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)": true,
		"curl/8.11.0": true,
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 HeadlessChrome/159.0": true,
		"": true,
		"Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0": false,
	} {
		if got := isBot(ua); got != want {
			t.Errorf("isBot(%q) = %v", ua, got)
		}
	}
}
