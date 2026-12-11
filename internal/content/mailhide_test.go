package content

import (
	"encoding/base64"
	"strings"
	"testing"
)

func decodeMail(t *testing.T, enc string) string {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatal(err)
	}
	r := []rune(string(b))
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// TestHideMails: no address stays readable in the HTML; links keep their
// text, the browser gets the address back; other markup is unchanged.
func TestHideMails(t *testing.T) {
	in := `<p>Write to <a href="mailto:info@example.com?subject=Hi" rel="x">info@example.com</a> or team.lead@sub.example.org.</p><pre><code>a@b.co</code></pre><p>No mail @ here, a&amp;b</p>`
	out := HideMails(in)
	if strings.Contains(out, "info@example.com") || strings.Contains(out, "team.lead@sub.example.org") || strings.Contains(out, "a@b.co") || strings.Contains(out, "mailto:") {
		t.Fatalf("address readable: %s", out)
	}
	for _, want := range []string{`<a href="#" rel="x" data-ew-mail="`, `>team.lead (at) sub.example.org</span>`, `info (at) example.com</span></a>`, `No mail @ here, a&amp;b`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	// the encoded values are the addresses (and the whole link)
	i := strings.Index(out, `data-ew-mail="`) + len(`data-ew-mail="`)
	if got := decodeMail(t, out[i:i+strings.Index(out[i:], `"`)]); got != "mailto:info@example.com?subject=Hi" {
		t.Errorf("link: %q", got)
	}
	if HideMails("<p>plain</p>") != "<p>plain</p>" {
		t.Error("unchanged HTML is changed")
	}
	if got := HideMailsText("Mail a.b@example.com now"); got != "Mail a.b (at) example.com now" {
		t.Errorf("text: %q", got)
	}
}
