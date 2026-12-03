package xmlscan

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func scanAll(t *testing.T, s *Scanner) []Token {
	t.Helper()
	var out []Token
	for {
		tok, err := s.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, tok)
	}
}

// Every byte of the input is in exactly one token, in order.
func TestTokensKeepEveryByte(t *testing.T) {
	in := `<?xml version="1.0"?><!DOCTYPE a [<!ENTITY x "y">]><a b="1 > 0" c='d'>t &amp; 1 < 2<![CDATA[x]]y]]><br/><!-- c --></a>tail <`
	var got strings.Builder
	for _, tok := range scanAll(t, NewString(in)) {
		got.Write(tok.Raw)
	}
	if got.String() != in {
		t.Fatalf("got %q", got.String())
	}
}

func TestKindsAndAttributes(t *testing.T) {
	toks := scanAll(t, NewString(`<ac:structured-macro ac:name="toc" x = 'y'/><![CDATA[a]]></p >`))
	if len(toks) != 3 {
		t.Fatalf("tokens: %d", len(toks))
	}
	st := toks[0]
	if st.Kind != StartTag || st.Name != "ac:structured-macro" || !st.SelfClosing || len(st.Attrs) != 2 {
		t.Fatalf("start tag: %+v", st)
	}
	if v, _ := st.Attr("ac:name"); v != "toc" {
		t.Fatalf("ac:name = %q", v)
	}
	if v, _ := st.Attr("x"); v != "y" {
		t.Fatalf("x = %q", v)
	}
	if toks[1].Kind != CDATA || string(toks[1].Data) != "a" {
		t.Fatalf("cdata: %+v", toks[1])
	}
	if toks[2].Kind != EndTag || toks[2].Name != "p" {
		t.Fatalf("end tag: %+v", toks[2])
	}
}

func TestSpacedCDATAEnd(t *testing.T) {
	s := NewString(`<![CDATA[code]] ><p>`)
	s.SpacedCDATAEnd = true
	toks := scanAll(t, s)
	if len(toks) != 2 || toks[0].Kind != CDATA || string(toks[0].Data) != "code" {
		t.Fatalf("%+v", toks)
	}
}

func TestBrokenMarkupIsText(t *testing.T) {
	for _, in := range []string{`<a b="c`, `<![CDATA[open`, `<!-- open`, `a < b`} {
		for _, tok := range scanAll(t, NewString(in)) {
			if tok.Kind != Text {
				t.Fatalf("%q: kind %d", in, tok.Kind)
			}
		}
	}
}

func TestLimit(t *testing.T) {
	s := New(strings.NewReader(strings.Repeat("x", 100)), 10)
	if _, err := s.Next(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

// "]] >" inside code is content, not the end of the section.
func TestSpacedCDATAEndInsideCode(t *testing.T) {
	sc := NewString(`<![CDATA[a[b[0]] > 1]] ></x>`)
	sc.SpacedCDATAEnd = true
	tok, err := sc.Next()
	if err != nil || tok.Kind != CDATA || string(tok.Data) != "a[b[0]] > 1" {
		t.Fatalf("got %q (%v), %v", tok.Data, tok.Kind, err)
	}
}
