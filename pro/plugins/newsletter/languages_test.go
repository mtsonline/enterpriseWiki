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
	subject, text, html := mailParts(page, "\n\nExample Ltd")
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
	text1 := issueContent{Subject: "Plain", Text: "Words"}
	subject, text, html = mailParts(text1, "")
	if string(html) != "" || !strings.Contains(string(subject), `"de":"Plain"`) || !strings.Contains(string(text), `"en":"Words`) {
		t.Fatalf("a text issue: %s %s %s", subject, text, html)
	}
}
