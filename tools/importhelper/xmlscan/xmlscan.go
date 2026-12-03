// Package xmlscan splits XML-like text into tokens without interpreting it.
//
// The import helper reads exports of other systems. Such files are hostile
// input, can be many gigabytes large and are often not well-formed (bodies
// of pages are fragments with undeclared prefixes and HTML entities). The
// scanner therefore never resolves entities or DTDs, never fails on broken
// markup (what is not a tag is text) and keeps the exact bytes of every
// token, so that a caller can copy what it does not change.
package xmlscan

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
)

// Kind is the kind of a token.
type Kind int

// The kinds of tokens.
const (
	Text     Kind = iota // character data between tags, still escaped
	CDATA                // <![CDATA[ ... ]]>
	StartTag             // <name attr="value"> or <name/>
	EndTag               // </name>
	Other                // comment, processing instruction, declaration
)

// ErrTooLarge is returned when one token is larger than the limit.
var ErrTooLarge = errors.New("xmlscan: token larger than the limit")

// Attr is an attribute of a start tag. Value is the raw text between the
// quotes (still escaped).
type Attr struct {
	Name  string
	Value string
}

// Token is one piece of the input.
type Token struct {
	Kind        Kind
	Raw         []byte // the exact bytes of the token
	Name        string // StartTag, EndTag
	Attrs       []Attr // StartTag
	SelfClosing bool   // StartTag ending in "/>"
	Data        []byte // CDATA: the text inside; Text: same as Raw
}

// Attr returns the raw value of an attribute and whether it exists.
func (t *Token) Attr(name string) (string, bool) {
	for _, a := range t.Attrs {
		if a.Name == name {
			return a.Value, true
		}
	}
	return "", false
}

// Scanner reads tokens from a stream.
type Scanner struct {
	r   *bufio.Reader
	buf []byte
	// Max is the largest size of one token in bytes.
	Max int
	// SpacedCDATAEnd also accepts "]] >" as the end of a CDATA section,
	// when a tag or the end of the input follows.
	// Bodies stored inside a CDATA section of an export are written that
	// way, because "]]>" would end the outer section.
	SpacedCDATAEnd bool
}

// New returns a scanner with a limit of max bytes per token.
func New(r io.Reader, max int) *Scanner {
	return &Scanner{r: bufio.NewReaderSize(r, 1<<16), Max: max}
}

// NewString returns a scanner over s; no token can be larger than s.
func NewString(s string) *Scanner {
	return New(strings.NewReader(s), len(s)+1)
}

// Next returns the next token, or io.EOF at the end of the input.
func (s *Scanner) Next() (Token, error) {
	p, err := s.r.Peek(1)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return Token{}, io.EOF
		}
		return Token{}, err
	}
	if p[0] != '<' {
		return s.text()
	}
	p, _ = s.r.Peek(9)
	switch {
	case bytes.HasPrefix(p, []byte("<![CDATA[")):
		return s.cdata()
	case bytes.HasPrefix(p, []byte("<!--")):
		return s.until(Other, "-->")
	case bytes.HasPrefix(p, []byte("<?")):
		return s.until(Other, "?>")
	case bytes.HasPrefix(p, []byte("<!")):
		return s.tag(Other)
	case bytes.HasPrefix(p, []byte("</")):
		return s.tag(EndTag)
	case len(p) >= 2 && nameStart(p[1]):
		return s.tag(StartTag)
	}
	return s.text() // a lone "<" is text
}

func nameStart(c byte) bool {
	return c == '_' || c == ':' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func (s *Scanner) add(c byte) error {
	if len(s.buf) >= s.Max {
		return ErrTooLarge
	}
	s.buf = append(s.buf, c)
	return nil
}

func (s *Scanner) raw() []byte { return append([]byte(nil), s.buf...) }

// text reads up to the next "<". A "<" at the very start belongs to the
// text (Next found that it does not start a tag).
func (s *Scanner) text() (Token, error) {
	s.buf = s.buf[:0]
	for {
		c, err := s.r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return Token{}, err
		}
		if c == '<' && len(s.buf) > 0 {
			_ = s.r.UnreadByte()
			break
		}
		if err := s.add(c); err != nil {
			return Token{}, err
		}
	}
	raw := s.raw()
	return Token{Kind: Text, Raw: raw, Data: raw}, nil
}

// until reads up to and including end. Input that ends before is text.
func (s *Scanner) until(kind Kind, end string) (Token, error) {
	s.buf = s.buf[:0]
	for {
		c, err := s.r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				raw := s.raw()
				return Token{Kind: Text, Raw: raw, Data: raw}, nil
			}
			return Token{}, err
		}
		if err := s.add(c); err != nil {
			return Token{}, err
		}
		if c == end[len(end)-1] && len(s.buf) >= len(end)+2 && bytes.HasSuffix(s.buf, []byte(end)) {
			return Token{Kind: kind, Raw: s.raw()}, nil
		}
	}
}

func (s *Scanner) cdata() (Token, error) {
	const open = "<![CDATA["
	s.buf = s.buf[:0]
	for {
		c, err := s.r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				raw := s.raw()
				return Token{Kind: Text, Raw: raw, Data: raw}, nil
			}
			return Token{}, err
		}
		if err := s.add(c); err != nil {
			return Token{}, err
		}
		if c != '>' || len(s.buf) < len(open)+3 {
			continue
		}
		end := 0
		if bytes.HasSuffix(s.buf, []byte("]]>")) {
			end = 3
		} else if s.SpacedCDATAEnd && len(s.buf) >= len(open)+4 && bytes.HasSuffix(s.buf, []byte("]] >")) {
			// "]] >" can also be content (code such as a[b[0]] > 1). The
			// section of a body is followed by the end tag of its element,
			// so only "]] >" before a tag or the end of the input ends it.
			if next, _ := s.r.Peek(1); len(next) == 0 || next[0] == '<' {
				end = 4
			}
		}
		if end > 0 {
			raw := s.raw()
			return Token{Kind: CDATA, Raw: raw, Data: raw[len(open) : len(raw)-end]}, nil
		}
	}
}

// tag reads up to the ">" that ends a tag or declaration; quotes inside a
// start tag and brackets inside a declaration are skipped.
func (s *Scanner) tag(kind Kind) (Token, error) {
	s.buf = s.buf[:0]
	var quote byte
	depth := 0
	for {
		c, err := s.r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				raw := s.raw()
				return Token{Kind: Text, Raw: raw, Data: raw}, nil
			}
			return Token{}, err
		}
		if err := s.add(c); err != nil {
			return Token{}, err
		}
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case kind == StartTag && (c == '"' || c == '\''):
			quote = c
		case kind == Other && c == '[':
			depth++
		case kind == Other && c == ']' && depth > 0:
			depth--
		case c == '>' && depth == 0:
			t := Token{Kind: kind, Raw: s.raw()}
			switch kind {
			case StartTag:
				t.Name, t.Attrs, t.SelfClosing = parseStart(string(t.Raw))
			case EndTag:
				t.Name = strings.TrimSpace(string(t.Raw[2 : len(t.Raw)-1]))
			}
			return t, nil
		}
	}
}

func space(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// parseStart splits "<name a="1" b='2'/>" into its parts.
func parseStart(raw string) (name string, attrs []Attr, selfClosing bool) {
	in := raw[1 : len(raw)-1]
	if strings.HasSuffix(in, "/") {
		selfClosing = true
		in = in[:len(in)-1]
	}
	i := 0
	for i < len(in) && !space(in[i]) {
		i++
	}
	name = in[:i]
	for {
		for i < len(in) && space(in[i]) {
			i++
		}
		if i >= len(in) {
			return
		}
		start := i
		for i < len(in) && in[i] != '=' && !space(in[i]) {
			i++
		}
		a := Attr{Name: in[start:i]}
		for i < len(in) && space(in[i]) {
			i++
		}
		if i < len(in) && in[i] == '=' {
			i++
			for i < len(in) && space(in[i]) {
				i++
			}
			if i < len(in) && (in[i] == '"' || in[i] == '\'') {
				q := in[i]
				i++
				start = i
				for i < len(in) && in[i] != q {
					i++
				}
				a.Value = in[start:i]
				if i < len(in) {
					i++
				}
			} else {
				start = i
				for i < len(in) && !space(in[i]) {
					i++
				}
				a.Value = in[start:i]
			}
		}
		attrs = append(attrs, a)
	}
}

// Escape escapes text for use as character data or inside double quotes.
func Escape(s string) string {
	if !strings.ContainsAny(s, `&<>"`) {
		return s
	}
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// StartTagBytes builds a start tag; values are raw (already escaped).
func StartTagBytes(name string, attrs []Attr, selfClosing bool) []byte {
	var b bytes.Buffer
	b.WriteByte('<')
	b.WriteString(name)
	for _, a := range attrs {
		b.WriteByte(' ')
		b.WriteString(a.Name)
		b.WriteString(`="`)
		b.WriteString(a.Value)
		b.WriteByte('"')
	}
	if selfClosing {
		b.WriteByte('/')
	}
	b.WriteByte('>')
	return b.Bytes()
}
