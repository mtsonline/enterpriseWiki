package importfile

import (
	"strings"
	"unicode"
)

// MaxTags is the number of tags the wiki keeps at one element; MaxTagLen
// the length of one tag in characters.
const (
	MaxTags   = 30
	MaxTagLen = 50
)

// TagName turns a name of the source (a label, a category, a tag with
// spaces or signs) into a tag the wiki accepts: letters, digits and
// _ . + # -, at most MaxTagLen characters. Spaces become "-", other signs
// are left out. It returns "" when nothing is left.
func TagName(name string) string {
	name = strings.TrimPrefix(strings.TrimSpace(name), "#")
	var b strings.Builder
	n, gap := 0, false
	for _, r := range name {
		switch {
		case unicode.IsSpace(r):
			gap = n > 0
			continue
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '_', r == '.', r == '+', r == '#', r == '-':
		default:
			continue
		}
		if gap {
			if n+1 >= MaxTagLen {
				break
			}
			b.WriteByte('-')
			n++
			gap = false
		}
		if n >= MaxTagLen {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// Tags returns the tags for the names of the source: each as TagName
// writes it, each once (the wiki does not tell upper from lower case),
// at most MaxTags. renamed counts the names that had to change, left the
// names that found no place.
func Tags(names []string) (tags []string, renamed, left int) {
	seen := map[string]bool{}
	for _, name := range names {
		tag := TagName(name)
		key := strings.ToLower(tag)
		switch {
		case tag == "":
			left++
			continue
		case seen[key]:
			continue
		case len(tags) == MaxTags:
			left++
			continue
		}
		if tag != strings.TrimSpace(name) {
			renamed++
		}
		seen[key] = true
		tags = append(tags, tag)
	}
	return tags, renamed, left
}
