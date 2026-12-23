package confluence

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"hash/fnv"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// kind says what a value is and therefore what happens to it in the
// anonymized copy. There are two groups:
//
//   - structural kinds are kept, but only when the value has the expected
//     shape (a number, an identifier, a media type …); anything else
//     becomes filler text;
//   - all other kinds are replaced: by a pseudonym that is the same for the
//     same original value (so that links, titles and users still match), or
//     by filler text of the same length.
//
// The default for everything unknown is filler. A value is only kept when a
// rule names it; what the rules do not know is lost rather than leaked.
type kind int

const (
	kFiller kind = iota
	// structural kinds
	kInt
	kBool
	kNumber
	kToken      // value of an enumeration
	kMime       // media type
	kPluginKey  // key or version of a plugin module
	kSchemaName // class, package and property names of the export
	kMacroName
	kParamName
	kParamValue // only booleans and small numbers are kept
	kAttrToken  // layout attribute (width, type, id of a macro …)
	kClass
	kStyle
	// replaced kinds
	kDate
	kTitle
	kLowerTitle
	kFile
	kLowerFile
	kSpaceKey
	kLowerSpaceKey
	kUser
	kGroup
	kEmail
	kUserKey
	kLabel
	kName
	kLowerName
	kURL
	kAnchor
)

// keepShape are the shapes of the structural kinds.
var keepShape = map[kind]*regexp.Regexp{
	kInt:        regexp.MustCompile(`^-?\d{1,19}$`),
	kBool:       regexp.MustCompile(`^(true|false)$`),
	kNumber:     regexp.MustCompile(`^-?\d{1,19}(\.\d{1,12})?$`),
	kToken:      regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,39}$`),
	kMime:       regexp.MustCompile(`^[A-Za-z0-9.+-]{1,60}/[A-Za-z0-9.+-]{1,80}$`),
	kPluginKey:  regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,200}$`),
	kSchemaName: regexp.MustCompile(`^[A-Za-z0-9_.$\[\];-]{0,200}$`),
	kMacroName:  regexp.MustCompile(`^[A-Za-z0-9_.:+-]{1,80}$`),
	kParamName:  regexp.MustCompile(`^[A-Za-z0-9_.:+-]{0,80}$`),
	kParamValue: regexp.MustCompile(`^(true|false|-?\d{1,6})$`),
	kAttrToken:  regexp.MustCompile(`^[A-Za-z0-9_.:%#-]{1,64}$`),
	kClass:      regexp.MustCompile(`^(\s*(confluence[A-Za-z-]*|highlight-[a-z0-9#-]+|wrapped|relative-table|fixed-table|fixed-width|numberingColumn|external-link|nolink|auto-cursor-target|content-wrapper|inline-task-list|placeholder-inline-tasks|aui-[a-z-]+|emoticon[a-z-]*|sortable|sortableHeader|tablesorter[A-Za-z-]*))+\s*$`),
	kStyle:      regexp.MustCompile(`^[A-Za-z0-9#%.,:;()!\s-]{0,400}$`),
}

var dateShape = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}([ T]\d{2}:\d{2}(:\d{2}(\.\d{1,9})?)?)?$`)

// valuer decides what becomes of a value. The anonymizer uses pseudonymizer;
// the analysis passes nil and only reads.
type valuer interface {
	value(k kind, v string) string
}

// pseudonymizer replaces values. Pseudonyms are an HMAC of the original
// with a random key that exists only while the program runs: the same
// original gives the same pseudonym within one copy, and nobody can compute
// the original or compare two copies.
type pseudonymizer struct {
	key       []byte
	keepDates bool
	// seen holds hashes of values for the final check (see leakCheck):
	// stateReplaced for an original that was replaced, stateAllowed for a
	// value that may be in the copy (kept by a rule, or generated). Allowed
	// wins. The map is capped so that huge exports do not exhaust memory;
	// values beyond the cap are not checked.
	seen   map[uint64]uint8
	capped bool
}

const (
	stateReplaced uint8 = 1
	stateAllowed  uint8 = 2
)

const checkCap = 4_000_000

func newPseudonymizer(keepDates bool) (*pseudonymizer, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return &pseudonymizer{key: key, keepDates: keepDates, seen: map[uint64]uint8{}}, nil
}

// fingerprint is the hash under which a value is remembered for the check.
// Short values are not remembered: they say nothing and collide with the
// structure ("1", "ok").
func fingerprint(v string) (uint64, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	if utf8.RuneCountInString(v) < 4 {
		return 0, false
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(v))
	return h.Sum64(), true
}

func (p *pseudonymizer) remember(state uint8, v string) {
	fp, ok := fingerprint(v)
	if !ok {
		return
	}
	old, known := p.seen[fp]
	if !known && len(p.seen) >= checkCap {
		p.capped = true
		return
	}
	p.seen[fp] = max(old, state)
}

// allow remembers a value that stays in the copy on purpose (a word of a
// fixed choice), so that the check does not take it for a leak when the
// same word was replaced at another place.
func (p *pseudonymizer) allow(v string) { p.remember(stateAllowed, v) }

// leaked reports whether v is an original that was replaced and that
// nothing allows in the copy.
func (p *pseudonymizer) leaked(v string) bool {
	fp, ok := fingerprint(v)
	return ok && p.seen[fp] == stateReplaced
}

// replacedCount is the number of distinct replaced values remembered.
func (p *pseudonymizer) replacedCount() int {
	n := 0
	for _, s := range p.seen {
		if s == stateReplaced {
			n++
		}
	}
	return n
}

func (p *pseudonymizer) hex(tag, v string, n int) string {
	m := hmac.New(sha256.New, p.key)
	m.Write([]byte(tag))
	m.Write([]byte{0})
	m.Write([]byte(v))
	return hex.EncodeToString(m.Sum(nil))[:n]
}

func blank(v string) bool { return strings.TrimSpace(v) == "" }

func (p *pseudonymizer) value(k kind, v string) string {
	if blank(v) {
		return v
	}
	out := p.replace(k, v)
	if out != v { // #nosec G409 -- not the check of a secret: was the value replaced?
		p.remember(stateReplaced, v)
	}
	p.remember(stateAllowed, out)
	return out
}

func (p *pseudonymizer) replace(k kind, v string) string {
	if re, ok := keepShape[k]; ok {
		if re.MatchString(v) && (k != kStyle || !strings.Contains(strings.ToLower(v), "url")) {
			return v
		}
		return filler(v)
	}
	low := strings.ToLower(strings.TrimSpace(v))
	switch k {
	case kDate:
		if !dateShape.MatchString(v) {
			return filler(v)
		}
		if p.keepDates {
			return v
		}
		return fixedDate(v)
	case kTitle:
		return "Title " + p.hex("title", low, 10)
	case kLowerTitle:
		return "title " + p.hex("title", low, 10)
	case kFile, kLowerFile:
		name := "file-" + p.hex("file", low, 10)
		if ext := extension(v); ext != "" {
			if k == kLowerFile {
				ext = strings.ToLower(ext)
			}
			name += "." + ext
		}
		return name
	case kSpaceKey:
		return "SP" + strings.ToUpper(p.hex("space", low, 8))
	case kLowerSpaceKey:
		return "sp" + p.hex("space", low, 8)
	case kUser:
		return "user-" + p.hex("user", low, 10)
	case kGroup:
		return "group-" + p.hex("group", low, 10)
	case kEmail:
		return "user-" + p.hex("email", low, 10) + "@example.com"
	case kUserKey:
		n := min(max(len(v), 8), 64)
		return p.hex("userkey", low, n)
	case kLabel:
		return "label-" + p.hex("label", low, 10)
	case kName:
		return "Name " + p.hex("name", low, 10)
	case kLowerName:
		return "name " + p.hex("name", low, 10)
	case kURL:
		return "https://example.com/x"
	case kAnchor:
		return "anchor-" + p.hex("anchor", low, 10)
	}
	return filler(v)
}

const phrase = "lorem ipsum dolor sit amet "

// filler returns text of the same length (in characters) as v that has
// nothing in common with it. White space only stays as it is.
func filler(v string) string {
	if blank(v) {
		return v
	}
	n := utf8.RuneCountInString(v)
	var b strings.Builder
	b.Grow(n)
	for b.Len() < n {
		b.WriteString(phrase)
	}
	out := []byte(b.String()[:n])
	if out[n-1] == ' ' {
		out[n-1] = 'x'
	}
	return string(out)
}

// fixedDate replaces every date by the same day, in the same notation.
func fixedDate(v string) string {
	const fixed = "2000-01-01 00:00:00.000000000"
	out := []byte(v)
	for i := range out {
		if i < len(fixed) && unicode.IsDigit(rune(out[i])) {
			out[i] = fixed[i]
		}
	}
	return string(out)
}

// shapeOf names the shape of a value for the report (never the value).
func shapeOf(v string, cdata bool) string {
	switch {
	case blank(v):
		return "empty"
	case cdata: // strings are written in CDATA, whatever they look like
		return "string"
	case keepShape[kBool].MatchString(v):
		return "bool"
	case keepShape[kInt].MatchString(v):
		return "int"
	case keepShape[kNumber].MatchString(v):
		return "number"
	case dateShape.MatchString(v):
		return "date"
	}
	return "text"
}
