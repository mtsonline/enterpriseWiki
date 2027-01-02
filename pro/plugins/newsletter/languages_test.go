package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestVersionFor: a contact gets the version in its language, in its base
// language, else the original; with the wiki's default language the
// version the wiki shows for it.
func TestVersionFor(t *testing.T) {
	c := issueContent{Default: "en", Original: "de", Versions: map[string]issueVersion{"de": {}, "en": {}, "pt-BR": {}}}
	for lang, want := range map[string]string{"": "en", "de": "de", "de-AT": "de", "en": "en", "fr": "de", "pt-BR": "pt-BR", "pt": "de"} {
		if got := c.versionFor(lang); got != want {
			t.Errorf("%q: %q, want %q", lang, got, want)
		}
	}
}

// TestMailParts: a page goes out with one subject, text and HTML for each
// version, the plugin's own words in German or English; a text issue in
// English and German, without HTML.
func TestMailParts(t *testing.T) {
	page := issueContent{Element: 7, Default: "en", Original: "en", Versions: map[string]issueVersion{
		"en": {Subject: "News", Text: "Hello {{person.display_name}}", HTML: "<p>Hello</p>"},
		"de": {Subject: "Neues", Text: "Hallo", HTML: "<p>Hallo</p>"},
		"fr": {Subject: "Nouvelles", Text: "Bonjour", HTML: "<p>Bonjour</p>"}}}
	subject, text, html := mailParts(page, letters{footer: "\n\nExample Ltd"})
	var s, tx, h map[string]string
	for raw, into := range map[string]*map[string]string{string(subject): &s, string(text): &tx, string(html): &h} {
		if err := json.Unmarshal([]byte(raw), into); err != nil {
			t.Fatal(err)
		}
	}
	if len(s) != 3 || s["de"] != "Neues" || s["fr"] != "Nouvelles" {
		t.Fatalf("the subjects: %v", s)
	}
	if !strings.HasPrefix(tx["de"], "Hallo\n\nExample Ltd\n\n--\nUm diesen Newsletter nicht mehr zu erhalten: {{unsubscribe_url}}") ||
		!strings.Contains(tx["fr"], "To receive this newsletter no more: {{unsubscribe_url}}") || !strings.HasPrefix(tx["en"], "Hello {{var.display_name}}") {
		t.Fatalf("the texts: %q", tx)
	}
	if !strings.Contains(h["de"], "<p>Hallo</p>") || !strings.Contains(h["de"], "Um diesen Newsletter") || !strings.Contains(h["fr"], "To receive this newsletter") {
		t.Fatalf("the HTML: %q", h)
	}
	// with the link to the page: at the start, in the language of each
	page.Versions["de"] = issueVersion{Subject: "Neues", Text: "Hallo", HTML: "<p>Hallo</p>", URL: "https://wiki.example.com/news/neues"}
	_, text, html = mailParts(page, letters{webLink: true})
	if !strings.Contains(string(text), `"de":"Im Browser ansehen: https://wiki.example.com/news/neues\n\nHallo`) ||
		!strings.Contains(string(html), `\u003cp\u003e\u003ca href=\"https://wiki.example.com/news/neues\"\u003eIm Browser ansehen\u003c/a\u003e`) ||
		strings.Contains(string(text), "View in the browser") {
		t.Fatalf("the link to the page: %s %s", text, html)
	}
	text1 := issueContent{Subject: "Plain", Text: "Words"}
	subject, text, html = mailParts(text1, letters{webLink: true})
	if string(html) != "" || !strings.Contains(string(subject), `"de":"Plain"`) || !strings.Contains(string(text), `"en":"Words`) {
		t.Fatalf("a text issue: %s %s %s", subject, text, html)
	}
}

// TestPageURL: only an address of the wiki itself becomes a link.
func TestPageURL(t *testing.T) {
	for path, want := range map[string]string{"/news/one": "https://wiki.example.com/news/one", "": "", "//evil.example.com/x": "", "https://evil.example.com": ""} {
		if got := pageURL("https://wiki.example.com/", path); got != want {
			t.Errorf("%q: %q", path, got)
		}
	}
	if pageURL("", "/news") != "" {
		t.Error("without the address of the wiki")
	}
}
