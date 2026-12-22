package htmltidy

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// The kind of a change. When the wiki would change a page, its check
// names the first difference with a little of the text around it. That
// text is content and never leaves the program. To find the cause one
// needs the markup only: which elements and attributes stand at the
// place before and after. ChangeKind keeps exactly that.

var (
	// the message of the check: what happens, the text before, the text after
	changeMessage = regexp.MustCompile(`(?s)([a-zA-Z ]+): ("(?:[^"\\]|\\.)*") becomes ("(?:[^"\\]|\\.)*")$`)
	// the name of an attribute
	changeAttrName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9:-]{0,30}$`)
	changeName     = regexp.MustCompile(`^</?[A-Za-z][A-Za-z0-9:-]{0,30}`)
	// the name of a block of the wiki or of a macro of the source
	changeBlock = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)
)

// Only names of these lists are written; an element or attribute with
// another name (a page can hold any) becomes "x" or "attr".
var (
	changeElements = words(`a abbr b blockquote br caption cite code col colgroup dd del details div dl dt em figcaption
		figure h1 h2 h3 h4 h5 h6 hr i img input ins kbd label li mark ol p pre q s small span strike strong sub summary sup
		table tbody td tfoot th thead time tr u ul`)
	changeAttributes = words(`align alt checked class colspan data-align data-colour data-macro data-params data-task
		data-checked data-ew-bg data-lines data-type datetime disabled height href id lang name open rel rowspan scope src start style target title type
		width`)
)

func words(list string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(list) {
		set[w] = true
	}
	return set
}

// maxChangeKind limits the length of a kind.
const maxChangeKind = 200

// ChangeKind returns what the check of the wiki says about a change
// without any content: what happens and the elements with the names of
// their attributes around the place, before and after. Text between the
// elements is written as "…". The value of an attribute is kept only
// for the name of a block (data-macro). An error of another form gives
// "" (the caller counts the change without a kind).
func ChangeKind(err error) string {
	if err == nil {
		return ""
	}
	m := changeMessage.FindStringSubmatch(err.Error())
	if m == nil {
		return ""
	}
	before, err1 := strconv.Unquote(m[2])
	after, err2 := strconv.Unquote(m[3])
	if err1 != nil || err2 != nil {
		return ""
	}
	what := m[1]
	if i := strings.LastIndex(what, ": "); i >= 0 {
		what = what[i+2:]
	}
	kind := strings.TrimSpace(what) + ": " + markupOnly(before) + " becomes " + markupOnly(after)
	if len(kind) > maxChangeKind {
		kind = kind[:maxChangeKind]
	}
	return kind + " [first difference: " + runeKind(before, after) + "]"
}

// runeKind names the first place two pieces differ without showing text:
// a letter is "letter", a digit "digit"; any other character is named by
// its code point (U+00A0), because which sign or invisible character it
// is tells the cause and says nothing about the page. "end" is the end
// of the piece. With "…" in front the pieces were cut by the check and
// differ before what it shows.
func runeKind(before, after string) string {
	a, b := []rune(before), []rune(after)
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	name := func(r []rune) string {
		if i >= len(r) {
			return "end"
		}
		switch c := r[i]; {
		case unicode.IsLetter(c):
			return "letter"
		case unicode.IsDigit(c):
			return "digit"
		default:
			return fmt.Sprintf("U+%04X", c)
		}
	}
	// the characters before the place, by their kind, help to tell an
	// entity from a sign: at most three
	lead := ""
	for j := max(0, i-3); j < i; j++ {
		switch c := a[j]; {
		case unicode.IsLetter(c):
			lead += "L"
		case unicode.IsDigit(c):
			lead += "9"
		case c == ' ':
			lead += "_"
		default:
			lead += fmt.Sprintf("(U+%04X)", c)
		}
	}
	return name(a) + " becomes " + name(b) + ", after " + lead
}

// markupOnly writes the tags of a piece of markup with the names of their
// attributes and "…" for everything between them. The check of the wiki
// writes attributes as name=value without quotes; a page writes them with
// quotes. Both are read. A tag the piece ends in is written as far as it
// goes, with "(cut)" in place of its end: the place of a difference is
// often inside a tag.
func markupOnly(s string) string {
	var b strings.Builder
	text := func(t string) {
		if strings.TrimSpace(t) != "" && !strings.HasSuffix(b.String(), "…") {
			b.WriteString("…")
		}
	}
	last := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '<' {
			continue
		}
		name := changeName.FindString(s[i:])
		if name == "" {
			continue
		}
		text(s[last:i])
		open := "<"
		if strings.HasPrefix(name, "</") {
			open = "</"
		}
		if el := strings.ToLower(name[len(open):]); changeElements[el] {
			b.WriteString(open + el)
		} else {
			b.WriteString(open + "x")
		}
		// the attributes up to the end of the tag or of the piece
		end := strings.IndexByte(s[i:], '>')
		rest := s[i+len(name):]
		if end >= 0 {
			rest = s[i+len(name) : i+end]
		}
		for _, word := range strings.Fields(rest) {
			eq := strings.IndexByte(word, '=')
			if eq <= 0 || !changeAttrName.MatchString(word[:eq]) {
				continue // the rest of a value with spaces
			}
			attr := strings.ToLower(word[:eq])
			if !changeAttributes[attr] {
				attr = "attr"
			}
			b.WriteString(" " + attr)
			if v := strings.Trim(word[eq+1:], `"'`); attr == "data-macro" && changeBlock.MatchString(v) {
				b.WriteString("=" + v)
			}
		}
		if end < 0 {
			b.WriteString(" (cut)")
			return b.String()
		}
		b.WriteString(">")
		i += end
		last = i + 1
	}
	text(s[last:])
	return b.String()
}

// ChangePrefix starts the losses that name the kind of a change.
const ChangePrefix = "kind of change (markup only, no content): "

// maxChangeKinds limits the different kinds counted in one import file.
const maxChangeKinds = 150

// CountChange counts the kind of a change among the losses of an import
// file, next to the count of changed pages or comments. Beyond a number
// of different kinds the rest is counted together.
func CountChange(losses map[string]int, err error) {
	kind := ChangeKind(err)
	if kind == "" {
		kind = "not named by the check"
	}
	key := ChangePrefix + kind
	if _, known := losses[key]; !known {
		n := 0
		for k := range losses {
			if strings.HasPrefix(k, ChangePrefix) {
				n++
			}
		}
		if n >= maxChangeKinds {
			key = ChangePrefix + "(further kinds)"
		}
	}
	losses[key]++
}

// strconvUnquote reads a text the check wrote in quotes.
func strconvUnquote(q string) (string, error) { return strconv.Unquote(q) }
