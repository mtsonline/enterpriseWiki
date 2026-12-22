package htmltidy

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestChangeKind(t *testing.T) {
	err := fmt.Errorf("the content would change: %w", fmt.Errorf("%s: %q becomes %q", "the conversion to Markdown changes",
		`eheim</p><ul><li><p class="x" title="Geheimer Titel">Geheimer Text <strong>sehr geheim</strong></p><div data-macro="panel" data-params="{&quot;t&quot;:&quot;Geheim&quot;}">Geh`,
		`eheim</p><ul><li>Geheimer Text <strong>sehr "geheim"</strong><div data-macro="Geheim Name">Geh`))
	got := ChangeKind(err)
	want := `the conversion to Markdown changes: …</p><ul><li><p class title>…<strong>…</strong></p><div data-macro=panel data-params>… becomes …</p><ul><li>…<strong>…</strong><div data-macro>… [first difference: U+003C becomes letter, after LL(U+003E)]`
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
	if strings.Contains(strings.ToLower(got), "geheim") {
		t.Errorf("the kind holds content: %s", got)
	}
	// nothing but markup ever comes out, whatever the message holds
	for _, msg := range []string{
		`the cleaning removes: "Geheim <a href=\"https://geheim.example.com/Geheim\" onclick=\"Geheim()\">Geheim" becomes "Geheim Geheim"`,
		`the cleaning removes: "<Geheim" becomes "< Geheim > <b Geheim"`,
		`the cleaning removes: "<span style=\"Geheim\" Geheim>" becomes ""`,
		`the cleaning removes: "<geheim geheim=\"1\">x</geheim>" becomes "x"`,
	} {
		if k := ChangeKind(errors.New(msg)); strings.Contains(strings.ToLower(k), "geheim") || k == "" {
			t.Errorf("%s -> %q", msg, k)
		}
	}
	// the form of the check of the wiki: attributes without quotes, and a
	// tag the piece ends in
	cut := ChangeKind(fmt.Errorf("the cleaning removes: %q becomes %q",
		`Geheim</td><td class=highlight-#f4f5f7 confluenceTd colspan=2>Geheim<br></br></td><td data-ew-bg=#ffffff geheim=Geh`,
		`Geheim</td><td colspan=2>Geheim<br></br></td><td data-ew-bg=#ffffff>Geheim</td><td clas`))
	if want := `the cleaning removes: …</td><td class colspan>…<br></br></td><td data-ew-bg attr (cut) becomes …</td><td colspan>…<br></br></td><td data-ew-bg>…</td><td (cut) [first difference: letter becomes letter, after L_L]`; cut != want {
		t.Errorf("\n got %s\nwant %s", cut, want)
	}
	// which character differs, never the text around it
	if k := ChangeKind(fmt.Errorf("the cleaning removes: %q becomes %q", "Geheim\u00a0Wort", "Geheim Wort")); !strings.HasSuffix(k, "[first difference: U+00A0 becomes U+0020, after LLL]") {
		t.Errorf("%s", k)
	}
	for _, other := range []error{nil, errors.New("Geheim"), errors.New(`x: "a" becomes b`)} {
		if k := ChangeKind(other); k != "" {
			t.Errorf("an error of another form gives %q", k)
		}
	}
	long := ChangeKind(fmt.Errorf("w: %q becomes %q", strings.Repeat("<p><em>", 80), ""))
	if len(long) > maxChangeKind+80 {
		t.Errorf("a long kind is not cut: %d", len(long))
	}
}
