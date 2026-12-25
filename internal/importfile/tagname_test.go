package importfile

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// what the wiki accepts as a tag (internal/content, NormalizeTags)
var wikiTag = regexp.MustCompile(`^[\p{L}\p{N}_.+#-]{1,50}$`)

func TestTagNameFitsTheWiki(t *testing.T) {
	for in, want := range map[string]string{
		"post formats":             "post-formats",
		"  content   περιεχόμενο ": "content-περιεχόμενο",
		"#news":                    "news",
		"C++ & C#":                 "C++-C#",
		"a/b:c":                    "abc",
		"!!!":                      "",
		"Größe 1.5":                "Größe-1.5",
		strings.Repeat("ab ", 40):  strings.Repeat("ab-", 16) + "ab",
	} {
		got := TagName(in)
		if got != want {
			t.Errorf("TagName(%q) = %q, want %q", in, got, want)
		}
		if got != "" && !wikiTag.MatchString(strings.ToLower(got)) {
			t.Errorf("TagName(%q) = %q is no tag of the wiki", in, got)
		}
	}
}

func TestTagsAreUniqueAndLimited(t *testing.T) {
	names := []string{"News", "news", "post formats", "???"}
	for i := 0; i < 40; i++ {
		names = append(names, fmt.Sprintf("t%d", i))
	}
	tags, renamed, left := Tags(names)
	if len(tags) != MaxTags || tags[0] != "News" || tags[1] != "post-formats" || renamed != 1 || left != 1+40-(MaxTags-2) {
		t.Errorf("%d tags %v, renamed %d, left %d", len(tags), tags[:3], renamed, left)
	}
}
