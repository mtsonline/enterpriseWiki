package content_forms

import (
	"bufio"
	"compress/zlib"
	"errors"
	"io"
	"os"
	"slices"
)

// The check for active content in PDF files (security review S14). It
// reads the PDF as a sequence of tokens, not as bytes: names are compared
// whole, after decoding #xx escapes (/J#61vaScript is /JavaScript), so a
// name like /JSON is no /JS. Data of streams is skipped, except object
// streams (/Type /ObjStm with /FlateDecode): PDF 1.5 keeps dictionaries
// there, compressed, so they are inflated, within limits, and read the
// same way. This is a basic protection, not a virus scanner: a PDF that
// hides active content in other ways (encryption, other filters) can pass;
// for that the wiki can ask a virus scanner (settings clamd, icap).

// activePDFNames are the names of PDF objects that run code, start
// programs, carry files or send data.
var activePDFNames = []string{"JavaScript", "JS", "Launch", "EmbeddedFile", "EmbeddedFiles", "RichMedia", "XFA", "AA",
	"SubmitForm", "ImportData", "GoToE"}

// Limits of reading object streams: what does not fit is refused, since it
// cannot be checked (fail closed).
const (
	pdfObjStmMax      = 4096     // object streams in one file
	pdfInflateMax     = 16 << 20 // bytes inflated from one object stream
	pdfInflateTotal   = 64 << 20 // bytes inflated from all object streams
	pdfDictLookbehind = 64       // names remembered before a stream keyword
)

// errPDFUncheckable: the PDF goes beyond the limits of the check.
var errPDFUncheckable = errors.New("the PDF cannot be checked within the limits")

// pdfActive reports whether a PDF has active content (or cannot be
// checked within the limits: then also true, with the error).
func pdfActive(f *os.File) (bool, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	sc := &pdfScanner{}
	found, objStms, err := sc.scan(bufio.NewReaderSize(f, 64<<10), true)
	if err != nil || found {
		return true, err
	}
	if len(objStms) > pdfObjStmMax {
		return true, errPDFUncheckable
	}
	budget := int64(pdfInflateTotal)
	for _, off := range objStms {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return true, err
		}
		zr, err := zlib.NewReader(bufio.NewReader(f))
		if err != nil {
			continue // not deflate data where announced: nothing to read
		}
		lim := min(int64(pdfInflateMax), budget)
		lr := &io.LimitedReader{R: zr, N: lim + 1}
		inner := &pdfScanner{}
		found, _, serr := inner.scan(bufio.NewReader(lr), false)
		_ = zr.Close()
		if found {
			return true, nil
		}
		if lr.N <= 0 {
			return true, errPDFUncheckable // more than the limit: a bomb or too big to check
		}
		budget -= lim + 1 - lr.N
		if serr != nil && !errors.Is(serr, io.ErrUnexpectedEOF) && !errors.Is(serr, zlib.ErrChecksum) {
			return true, serr
		}
	}
	return false, nil
}

// pdfScanner reads PDF tokens: names, keywords and stream data.
type pdfScanner struct {
	pos    int64
	recent []string // names since the last "obj" keyword (at most pdfDictLookbehind)
}

// scan reads r to its end. It reports whether an active name was seen and,
// when streams is set, the file offsets where the data of object streams
// with /FlateDecode begins.
func (s *pdfScanner) scan(r *bufio.Reader, streams bool) (bool, []int64, error) {
	var objStms []int64
	read := func() (byte, error) {
		b, err := r.ReadByte()
		if err == nil {
			s.pos++
		}
		return b, err
	}
	var word []byte
	for {
		b, err := read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return false, objStms, nil
			}
			return false, objStms, err
		}
		if b == '/' {
			word = word[:0]
			name, nb, err := s.readName(read)
			if s.active(name) {
				return true, objStms, nil
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					return false, objStms, nil
				}
				return false, objStms, err
			}
			if nb == '/' {
				if err := r.UnreadByte(); err == nil {
					s.pos--
				}
			}
			continue
		}
		if pdfRegular(b) {
			if len(word) < 16 {
				word = append(word, b)
			}
			continue
		}
		switch string(word) {
		case "obj":
			s.recent = s.recent[:0]
		case "stream":
			if !streams {
				break
			}
			// the data begins after the end of the line
			start := s.pos
			if b == '\r' {
				if nb, err := r.Peek(1); err == nil && nb[0] == '\n' {
					_, _ = read()
				}
			}
			if b == '\r' || b == '\n' {
				start = s.pos
			}
			if slices.Contains(s.recent, "ObjStm") && slices.Contains(s.recent, "FlateDecode") {
				objStms = append(objStms, start)
			}
			if err := s.skipStream(read); err != nil {
				if errors.Is(err, io.EOF) {
					return false, objStms, nil
				}
				return false, objStms, err
			}
			s.recent = s.recent[:0]
		}
		word = word[:0]
	}
}

// readName reads a name after "/" with its #xx escapes decoded, and the
// byte that ended it.
func (s *pdfScanner) readName(read func() (byte, error)) (string, byte, error) {
	var name []byte
	for {
		b, err := read()
		if err != nil {
			s.remember(name)
			return string(name), 0, err
		}
		if !pdfRegular(b) {
			s.remember(name)
			return string(name), b, nil
		}
		if b == '#' {
			h1, err1 := read()
			h2, err2 := read()
			hi, ok1 := hexVal(h1)
			lo, ok2 := hexVal(h2)
			if err1 == nil && err2 == nil && ok1 && ok2 {
				b = hi<<4 | lo
			} else {
				b = '#' // not an escape: kept as it is (and the two bytes lost, as names go)
			}
		}
		if len(name) < 128 {
			name = append(name, b)
		}
	}
}

// remember keeps a name for the dictionary before a stream.
func (s *pdfScanner) remember(name []byte) {
	if len(s.recent) < pdfDictLookbehind {
		s.recent = append(s.recent, string(name))
	}
}

// active reports whether name is one of activePDFNames.
func (s *pdfScanner) active(name string) bool {
	return slices.Contains(activePDFNames, name)
}

// skipStream reads up to and including the keyword "endstream".
func (s *pdfScanner) skipStream(read func() (byte, error)) error {
	const end = "endstream"
	matched := 0
	for {
		b, err := read()
		if err != nil {
			return err
		}
		switch {
		case b == end[matched]:
			matched++
			if matched == len(end) {
				return nil
			}
		case b == end[0]:
			matched = 1
		default:
			matched = 0
		}
	}
}

// pdfRegular reports whether b is a regular character of PDF (no white
// space, no delimiter).
func pdfRegular(b byte) bool {
	switch b {
	case 0, '\t', '\n', '\f', '\r', ' ', '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return false
	}
	return true
}

// hexVal is the value of a hexadecimal digit.
func hexVal(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	}
	return 0, false
}
