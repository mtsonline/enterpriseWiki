package main

import (
	"strings"
	"testing"
)

// TestCheckText: each kind of finding, and nothing for a clean text.
func TestCheckText(t *testing.T) {
	if got := checkText("Hello {{person.display_name}}", "See [the news](https://example.com) or mail [us](mailto:news@example.com), {{person.email}}."); len(got) != 0 {
		t.Fatalf("a clean text: %+v", got)
	}
	got := checkText("{{Name}}", "[](https://example.com) [x](ftp://example.com) ![logo](https://example.com/l.png) http://example.com/a {{var.display_name}} {{unsubscribe_url}} {{person.first_name}}")
	want := []string{"placeholder:{{Name}}", "placeholder:{{person.first_name}}", "link-text:[](https://example.com)", "link-scheme:[x](ftp://example.com)",
		"image:![logo](https://example.com/l.png)", "link-http:http://example.com/a"}
	if len(got) != len(want) {
		t.Fatalf("findings: %+v", got)
	}
	for i, p := range got {
		if p.Kind+":"+p.Text != want[i] {
			t.Fatalf("finding %d: %+v, want %s", i, p, want[i])
		}
	}
	// bounded in number and length
	many := checkText("", strings.Repeat("http://example.com/"+strings.Repeat("a", 300)+" ", 80))
	if len(many) != maxProblems || len([]rune(many[0].Text)) != maxProblemText+1 {
		t.Fatalf("bounds: %d findings, %d characters", len(many), len([]rune(many[0].Text)))
	}
}

// TestPlaceholders: the author's placeholders become the wiki's, a test
// shows marks.
func TestPlaceholders(t *testing.T) {
	if got := personalize("Hi {{person.display_name}}, {{person.email}}"); got != "Hi {{var.display_name}}, {{email}}" {
		t.Fatal(got)
	}
	if got := testMarks("Hi {{person.display_name}}, {{person.email}}", "de", ""); got != "Hi [Name], [E-Mail-Adresse]" {
		t.Fatal(got)
	}
	if got := testMarks("Hi {{person.display_name}}", "en", "reader"); got != "Hi reader" {
		t.Fatal(got)
	}
}

// TestCleanName: a name is one line.
func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		" Ana  Example ":                "Ana Example",
		"Ana\r\nBcc: x@example.com":     "Ana Bcc: x@example.com",
		"Ana\tB\u2028C\u0085D\x00E\x7f": "Ana B C D E",
	} {
		if got := cleanName(in); got != want {
			t.Fatalf("%q: %q, want %q", in, got, want)
		}
	}
}
