package htmltidy

import (
	"strings"
	"testing"
)

// TestFragment: each form the wiki would change is written in the form it
// keeps; what carries content stays as it is.
func TestFragment(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"the empty line of some editors is a line break",
			"<ul><li>a</li></ul><p>\u00a0</p><ul><li>b</li></ul><p> \u00a0 </p><p>c\u00a0</p><p class=\"x\">\u00a0</p>",
			"<ul><li>a</li></ul><p><br/></p><ul><li>b</li></ul><p><br/></p><p>c\u00a0</p><p class=\"x\">\u00a0</p>"},
		{"a span without attributes carries nothing",
			`<p><span>a <span>b</span></span> <span class="x">c</span></p>`,
			`<p>a b <span class="x">c</span></p>`},
		{"formatting cut into pieces is one",
			`<p><strong>Tit</strong><strong>le</strong> <em>a</em><i>b</i></p>`,
			`<p><strong>Title</strong> <em>ab</em></p>`},
		{"formatting with attributes is not joined",
			`<p><strong class="x">a</strong><strong>b</strong></p>`,
			`<p><strong class="x">a</strong><strong>b</strong></p>`},
		{"a wrapper between two pieces brings them together",
			`<p><strong>a</strong><span><strong>b</strong></span></p>`,
			`<p><strong>ab</strong></p>`},
		{"line breaks at the edges of formatting stand outside",
			`<p><strong><br/>a<br/></strong>b</p>`,
			`<p><br/><strong>a</strong><br/>b</p>`},
		{"formatting around line breaks only is removed",
			`<p>a<strong><br/> <br/></strong>b <em> </em>c</p>`,
			`<p>a<br/> <br/>b  c</p>`},
		{"a block leaves the formatting around it",
			`<strong>a<div data-macro="button"></div>b</strong>`,
			`<strong>a</strong><div data-macro="button"></div><strong>b</strong>`},
		{"a block in wrappers without attributes",
			`<div><span><div data-macro="button"></div></span></div>`,
			`<div data-macro="button"></div>`},
		{"the text of a div is a line of its own",
			`<div>first</div><div>second <em>line</em></div>`,
			`<p>first</p><p>second <em>line</em></p>`},
		{"a div with attributes stays",
			`<div data-macro="panel">a</div>`,
			`<div data-macro="panel">a</div>`},
		{"text and blocks in one div",
			`<div>a<p>b</p> c<ul><li>d</li></ul></div>`,
			`<p>a</p><p>b</p><p> c</p><ul><li>d</li></ul>`},
		{"a list directly in a list belongs to the item before",
			`<ul><li>a</li><ul><li>b</li></ul><li>c</li></ul>`,
			`<ul><li>a<ul><li>b</li></ul></li><li>c</li></ul>`},
		{"a list directly in a list without an item before",
			`<ul><ul><li>b</li></ul></ul>`,
			`<ul><li><ul><li>b</li></ul></li></ul>`},
		{"bold inside bold",
			`<p><strong>a <b>b</b> <em>c <strong>d</strong></em></strong></p>`,
			`<p><strong>a b <em>c d</em></strong></p>`},
		{"bold around italic only is italic around bold",
			`<p><strong><em>a</em></strong> <strong><em>a</em>b</strong></p>`,
			`<p><em><strong>a</strong></em> <strong><em>a</em>b</strong></p>`},
		{"line breaks of preformatted text are newlines",
			"<pre>a<br/>b<span>c</span></pre>",
			"<pre>a\nb<span>c</span></pre>"},
		{"preformatted text is not touched otherwise",
			"<pre><strong>a</strong><strong>b</strong>\n  <span>c</span></pre>",
			"<pre><strong>a</strong><strong>b</strong>\n  <span>c</span></pre>"},
		{"a paragraph without content shows nothing",
			`<p>a</p><p></p><p><br/></p><p class="x"></p>`,
			`<p>a</p><p><br/></p><p class="x"></p>`},
		{"blocks and their parameters stay",
			`<div data-macro="panel" data-params="{&#34;type&#34;:&#34;info&#34;}"><p>a</p><hr/><p>b</p></div>`,
			`<div data-macro="panel" data-params="{&#34;type&#34;:&#34;info&#34;}"><p>a</p><hr/><p>b</p></div>`},
		{"an inline block stays where it is",
			`<p>on <span data-macro="date" data-params="{&#34;value&#34;:&#34;2000-01-01&#34;}"></span></p>`,
			`<p>on <span data-macro="date" data-params="{&#34;value&#34;:&#34;2000-01-01&#34;}"></span></p>`},
	}
	for _, c := range cases {
		got := Fragment(c.in)
		if got != c.want {
			t.Errorf("%s\n  in   %s\n  got  %s\n  want %s", c.name, c.in, got, c.want)
		}
		// tidy HTML is stable
		if again := Fragment(got); again != got {
			t.Errorf("%s: not stable\n  first  %s\n  second %s", c.name, got, again)
		}
	}
}

// TestFragmentKeepsText: no step removes text, whatever the nesting.
func TestFragmentKeepsText(t *testing.T) {
	in := `<div><span>a</span><strong>b<br/><div>c<span>d</span></div>e</strong><ul><ol><li>f</li></ol>g</ul><pre>h<br/>i</pre></div>`
	got := Fragment(in)
	for _, want := range []string{"a", "b", "c", "d", "e", "f", "g", "h\ni"} {
		if !strings.Contains(got, want) {
			t.Errorf("lost %q in %s", want, got)
		}
	}
}
