package wordpress

import (
	"strings"
	"testing"
)

// Shortcodes of plugins many sites use: what has a block in the wiki
// becomes that block, what would load or run something stays a marked
// block, and ordinary text in square brackets stays text.
func TestCommonShortcodesOfPlugins(t *testing.T) {
	body := `Intro

[expand title="More"]hidden <strong>text</strong>[/expand]

[accordion][accordion-item title="One"]first[/accordion-item][accordion-item title="Two"]second[/accordion-item][/accordion]

[one_half]left[/one_half]
[one_half_last]right[/one_half_last]

[one_third]alone in a column[/one_third]

[tabby title="A"]
in a
[tabbyending]

Formula [latex]E = mc^2 < 3[/latex] inline.

[latex]\sum_{i=1}^n i[/latex]

[iframe src="https://video.example.org/embed/1" width="100%"]

[subpages depth="1"]

[pagelist]

[display-posts category="news" posts_per_page="5"]

[xyz-ips snippet="Counter"]

[ics_calendar url="https://cal.example.org/secret-token.ics"]

Write to [cryptx]office@example.org[/cryptx] please.

[note]in a box[/note] and a bare [note] and [sic].

[booking type=1]
`
	m, lines := buildWXR(t, wxrItem("10", "page", "publish", "0", "Page", "page", body, meta("_expiration-date", "1798761600")+meta("_expiration-date-status", "saved")))
	revs := ofKind(lines, "revision")
	if len(revs) != 1 {
		t.Fatalf("revisions: %d", len(revs))
	}
	got := revs[0].Body.Source
	for _, want := range []string{
		":::expand{", "title=More}", "hidden **text**",
		":::accordion\n### One\n\nfirst\n\n---\n\n### Two",
		":::grid{desktop=2}\nleft\n\n---\n\nright\n:::",
		"alone in a column",
		"### A\n\nin a",
		`Formula :math[]{`, `display=inline tex="E = mc^2 < 3"} inline.`,
		`display=block tex="\\sum_{i=1}^n i"}`,
		":::import-missing{address=https://video.example.org/embed/1 embed=page",
		"::children{", "::pagetree{",
		`source="shortcode display-posts"}`,
		`restricted=true source="shortcode xyz-ips"}`,
		`restricted=true source="shortcode ics_calendar"}`,
		"Write to office@example.org please.",
		":::panel{", "in a box",
		`and a bare \[note\] and \[sic\].`,
		`source="shortcode booking"}`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(got, "tabbyending") || strings.Contains(got, "<iframe") {
		t.Errorf("left in the page:\n%s", got)
	}
	if t.Failed() {
		t.Log(got)
	}
	// what the old site embedded is marked, and the import must ask
	if !contains(m.Questions, "embeds") {
		t.Errorf("questions: %v", m.Questions)
	}
	// the date at which the old site would have taken the page back
	found := false
	for _, l := range ofKind(lines, "element") {
		for _, p := range l.Properties {
			found = found || (p.Key == "expires_at" && p.Value == "2027-01-01T00:00:00Z")
		}
	}
	if !found || lost(m, "would have taken a post back") != 1 {
		t.Errorf("date of expiry: %v, losses %+v", found, m.Losses)
	}
	if lost(m, "shortcode ics_calendar (kept as import-missing, shown to editors only)") != 1 {
		t.Errorf("losses: %+v", m.Losses)
	}
}

// A "<" that starts no tag is text: what follows it is still read.
func TestLessThanInTextDoesNotHideShortcodes(t *testing.T) {
	out := markShortcodes(`a < b [toc] and <em>x</em> <`)
	if !strings.Contains(out, `a &lt; b <wp-shortcode`) || !strings.Contains(out, "<em>x</em> &lt;") {
		t.Errorf("%q", out)
	}
}

// Found in a test import into a wiki: the wiki takes no element without a
// title and no tag with a space; both made it refuse the whole post.
func TestTitlesAndTagsFitTheWiki(t *testing.T) {
	m, lines := buildWXR(t, wxrItem("10", "post", "publish", "0", "", "untitled", "text",
		`<category domain="category" nicename="post-formats">`+cdata("Post Formats")+`</category><category domain="post_tag" nicename="x">`+cdata("content περιεχόμενο")+`</category>`))
	for _, l := range ofKind(lines, "revision") {
		if l.Element == "e-10" && l.Title != "(no title)" {
			t.Errorf("title of the revision: %q", l.Title)
		}
	}
	for _, l := range ofKind(lines, "element") {
		if l.Ref == "e-10" && strings.Join(l.Tags, ",") != "Post-Formats,content-περιεχόμενο" {
			t.Errorf("tags: %v", l.Tags)
		}
	}
	if lost(m, "post without a title") != 1 || lost(m, "changed to fit the tags of the wiki") != 2 {
		t.Errorf("losses: %+v", m.Losses)
	}
}
