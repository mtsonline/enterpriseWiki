package main

import (
	"strings"
	"testing"
)

// An issue written as a page goes out as HTML for mail programs (absolute
// addresses, inline styles, no classes of the wiki) with a text part.
func TestEmailHTML(t *testing.T) {
	in := `<h2 id="x" class="ew-h">News</h2><p class="a">Read <a href="/p/7-news">the page</a> and <a href="https://example.com/x">more</a>.</p><p><img src="/api/v1/media/3/view" alt="A picture"></p><ul><li>one</li></ul>`
	out := emailHTML(in, "https://wiki.example.com/")
	for _, want := range []string{`href="https://wiki.example.com/p/7-news"`, `href="https://example.com/x"`, `src="https://wiki.example.com/api/v1/media/3/view"`,
		`<h2 style="font-size:21px`, `alt="A picture"`, `max-width:640px`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	for _, not := range []string{`class=`, `id="x"`} {
		if strings.Contains(out, not) {
			t.Errorf("kept %q in %s", not, out)
		}
	}
}

func TestHTMLText(t *testing.T) {
	in := `<h2>News</h2><p>Read <a href="/p/7-news">the page</a> and <strong>more</strong>.</p><ul><li>one</li><li>two</li></ul><p>End<br>line</p>`
	got := htmlText(in, "https://wiki.example.com")
	want := "News\n\nRead the page (https://wiki.example.com/p/7-news) and more.\n\n- one\n- two\n\nEnd\nline"
	if got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}
