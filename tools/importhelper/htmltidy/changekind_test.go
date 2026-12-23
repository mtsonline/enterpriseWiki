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

func TestChangeContext(t *testing.T) {
	page := `<p>Geheim</p><div data-macro="panel" data-params="{&quot;title&quot;:&quot;Geheim&quot;}"><ul><li>Geheim<ul><li>Geheim</li></ul></li></ul>` +
		`<ul data-type="taskList" class="Geheim"><li data-checked="false"><p>Geheim <a href="https://geheim.example.com/">Geheim</a></p></li></ul></div><geheim title="Geheim">x</geheim>`
	err := fmt.Errorf("the conversion to Markdown changes: %q becomes %q",
		`heim</li></ul></li></ul><ul><li><p><input disabled= type=checkbox></input>Geheim <a href=https://geh`,
		`heim</li></ul></li><li><p><input disabled= type=checkbox></input>Geheim`)
	got := ChangeContext(page, err)
	want := `inside div>ul>li>ul>li | <p></p><div data-macro=panel data-params><ul><li><ul><li> [place] </li></ul></li></ul><ul data-type=taskList class><li data-checked=false><p><a href></a></p></li></ul></div><x title></x>`
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
	if strings.Contains(strings.ToLower(got), "geheim") {
		t.Errorf("the surroundings hold content: %s", got)
	}
	losses := map[string]int{}
	CountContext(losses, page, err)
	CountContext(losses, page, err)
	CountContext(losses, page, errors.New(`the cleaning removes: "</li></ul></li></ul><ul><li>" becomes ""`))
	if len(losses) != 1 || losses[ContextPrefix+want] != 2 {
		t.Errorf("losses %v", losses)
	}
	// what the check leaves out stands between the tags of its piece
	gap := ChangeContext(`<ul><li>a<ul><li>b</li></ul></li></ul><p></p><div><ul data-type="taskList"><li data-checked="true"><p>c</p></li></ul></div>`, err)
	if want := `inside ul>li>ul>li | <ul><li><ul><li> [place] </li></ul></li></ul><p></p><div><ul data-type=taskList><li data-checked=true><p></p></li></ul></div>`; gap != want {
		t.Errorf("\n got %s\nwant %s", gap, want)
	}
	if ChangeContext(page, errors.New(`the conversion to Markdown changes: "<table><tr><td>" becomes ""`)) != "" || ChangeContext(page, errors.New("x")) != "" {
		t.Error("a place that is not in the page gives surroundings")
	}
}
