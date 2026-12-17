package core_comments

import (
	"strings"
	"testing"
)

// TestFitted: the ids of a comment carry the id of the comment, the links
// and references of its text go with them, other links stay; headings sit
// below the heading of the comments.
func TestFitted(t *testing.T) {
	src := `<h1 id="intro">Intro</h1><h2 id="h-main">Next</h2><h5>Deep</h5>` +
		`<p><a href="#intro">up</a> <a href="#elsewhere">page</a> <a href="https://example.com/#intro">out</a></p>` +
		`<button aria-controls="intro panel">x</button><label for="field">L</label><input id="field">`
	got := fitted(src, 12, "en")
	for _, want := range []string{`<h3 id="c12-intro">Intro</h3>`, `<h4 id="c12-h-main">Next</h4>`, `<h6>Deep</h6>`,
		`href="#c12-intro"`, `href="#elsewhere"`, `href="https://example.com/#intro"`,
		`aria-controls="c12-intro panel"`, `for="c12-field"`, `<input id="c12-field"/>`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s missing: %s", want, got)
		}
	}
	if strings.Contains(got, "<h1") || strings.Contains(got, `id="intro"`) {
		t.Errorf("not fitted: %s", got)
	}
	// what the browser loads by the number of a block on the page
	blocks := `<div class="ew-macro ew-macro--x" data-macro-index="3"><ul><li>a</li></ul>` +
		`<nav class="ew-pager" aria-label="Pages"><ul><li><a href="?mp=3-2" data-macro-page="2" data-macro-index="3" data-element="7">2</a></li></ul></nav></div>` +
		`<div class="ew-source-list" data-source-list data-element="7"><p class="ew-muted">loading</p></div>` +
		`<div class="ew-island" data-island="acme/view" data-element="7"><p>static</p></div>`
	got = fitted(blocks, 12, "de")
	for _, not := range []string{"data-macro-index", "data-element", "data-island", "data-source-list", "ew-pager", "?mp="} {
		if strings.Contains(got, not) {
			t.Errorf("%s left in a comment: %s", not, got)
		}
	}
	for _, want := range []string{"<li>a</li>", "Diese Liste erscheint nur auf Seiten", "<p>static</p>"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s missing: %s", want, got)
		}
	}
}

// TestSplitParts: the texts of the comments come back in their order, and
// a missing one is an error, never a text in the wrong place.
func TestSplitParts(t *testing.T) {
	parts, err := splitParts(`<div data-ewcm-part="1"><p>b</p></div><div data-ewcm-part="0"><p>a</p></div>`, 2)
	if err != nil || parts[0] != "<p>a</p>" || parts[1] != "<p>b</p>" {
		t.Fatalf("%q %v", parts, err)
	}
	if _, err := splitParts(`<div data-ewcm-part="0"><p>a</p></div>`, 2); err == nil {
		t.Fatal("a missing text was not noticed")
	}
}
