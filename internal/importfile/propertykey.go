package importfile

import (
	"strconv"
	"strings"
	"unicode"
)

// Keys of properties. A source names its properties freely ("Zuständige
// Abteilung", "Owner (IT)"); the wiki addresses a property by a key of
// lower-case letters, digits and "_" that starts with a letter and has at
// most 63 characters. The tool that writes an import file and the import
// of the wiki must build the same key from a name, or a report that lists
// properties by key would not find them. That rule is here.

// maxPropertyKey is the length the wiki allows for a key.
const maxPropertyKey = 63

// builtinPropertyKeys are the keys the wiki keeps for what every element
// has. A property of the source with such a name is another value (the
// "type" a table of the page names is not the type of the element), so
// its key gets the prefix "p_".
var builtinPropertyKeys = map[string]bool{
	"tags": true, "title": true, "type": true, "category": true,
	"created_at": true, "updated_at": true, "created_by": true, "updated_by": true,
}

// plainLetters are letters with marks and the letters they are written
// with in a key. Letters that are not listed and are not a to z become
// "_" like any other character.
var plainLetters = map[rune]string{
	'ä': "ae", 'ö': "oe", 'ü': "ue", 'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'å': "a", 'ð': "d", 'þ': "th", 'ł': "l", 'đ': "d", 'ı': "i",
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ā': "a", 'ă': "a", 'ą': "a",
	'ç': "c", 'ć': "c", 'č': "c", 'ĉ': "c", 'ċ': "c", 'ď': "d",
	'è': "e", 'é': "e", 'ê': "e", 'ë': "e", 'ē': "e", 'ė': "e", 'ę': "e", 'ě': "e",
	'ĝ': "g", 'ğ': "g", 'ġ': "g", 'ģ': "g", 'ĥ': "h",
	'ì': "i", 'í': "i", 'î': "i", 'ï': "i", 'ī': "i", 'į': "i",
	'ĵ': "j", 'ķ': "k", 'ĺ': "l", 'ļ': "l", 'ľ': "l",
	'ñ': "n", 'ń': "n", 'ņ': "n", 'ň': "n",
	'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ō': "o", 'ő': "o",
	'ŕ': "r", 'ř': "r", 'ś': "s", 'ŝ': "s", 'ş': "s", 'š': "s", 'ș': "s",
	'ť': "t", 'ţ': "t", 'ț': "t",
	'ù': "u", 'ú': "u", 'û': "u", 'ū': "u", 'ů': "u", 'ű': "u", 'ų': "u",
	'ŵ': "w", 'ý': "y", 'ÿ': "y", 'ŷ': "y", 'ź': "z", 'ż': "z", 'ž': "z",
}

// PropertyKey returns the key of a property with this name: lower case,
// letters with marks written plainly (ä becomes ae), every run of other
// characters one "_", none at the ends. A key that would start with a
// digit, that is empty, or that the wiki keeps for itself gets the prefix
// "p_". The result always fits the rule of the wiki for keys.
func PropertyKey(name string) string {
	var b strings.Builder
	gap := false
	for _, r := range strings.ToLower(name) {
		s := ""
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			s = string(r)
		case unicode.Is(unicode.Mn, r):
			// a mark written after its letter ("e" and an accent) belongs
			// to the letter before it and does not split the word
			continue
		default:
			s = plainLetters[unicode.ToLower(r)]
		}
		if s == "" {
			gap = b.Len() > 0
			continue
		}
		if gap {
			b.WriteByte('_')
			gap = false
		}
		b.WriteString(s)
	}
	key := b.String()
	if key == "" || key[0] >= '0' && key[0] <= '9' || builtinPropertyKeys[key] {
		key = strings.TrimSuffix("p_"+key, "_")
	}
	if len(key) > maxPropertyKey {
		key = strings.TrimRight(key[:maxPropertyKey], "_")
	}
	return key
}

// SetPropertyKeys gives every property of one element that has no key
// yet its key. Two properties of an element never share a key: the later
// one gets the key of its group and its name, and when that is taken too
// (or it has no group), a number at the end ("status_2"). Properties
// that already have a key keep it, so the function can be called again
// after more properties were added.
func SetPropertyKeys(props []Property) {
	used := map[string]bool{}
	for _, p := range props {
		if p.Key != "" {
			used[p.Key] = true
		}
	}
	for i := range props {
		p := &props[i]
		if p.Key != "" {
			continue
		}
		key := PropertyKey(p.Name)
		if used[key] && p.Group != "" {
			key = PropertyKey(p.Group + " " + p.Name)
		}
		for n, base := 2, key; used[key]; n++ {
			tail := "_" + strconv.Itoa(n)
			key = strings.TrimRight(base[:min(len(base), maxPropertyKey-len(tail))], "_") + tail
		}
		p.Key, used[key] = key, true
	}
}
