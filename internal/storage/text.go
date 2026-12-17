package storage

import (
	"bytes"
	"compress/zlib"
	"context"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/toolrun"
)

// MaxText is the maximum amount of extracted text kept for the search index.
const MaxText = 1 << 20

// ExtractText returns searchable plain text of a stored file (PDF and text
// formats). For PDFs, poppler's pdftotext is used when installed (best
// quality); otherwise a built-in extractor handles common text-based PDFs.
// For other formats it is the text an SDK plugin made of the file, if any
// (SetTextOf).
func (s *Store) ExtractText(ctx context.Context, f *File) string {
	if t := s.extractOwn(ctx, f); t != "" {
		return t
	}
	if of := s.textOf.Load(); of != nil && *of != nil {
		return clip((*of)(ctx, f))
	}
	return ""
}

// TextOfFunc returns text of a file made elsewhere (an SDK plugin), or "".
type TextOfFunc func(ctx context.Context, f *File) string

// SetTextOf sets where ExtractText finds text of formats it cannot read.
func (s *Store) SetTextOf(f TextOfFunc) { s.textOf.Store(&f) }

// extractOwn reads the text of the formats the wiki reads itself.
func (s *Store) extractOwn(ctx context.Context, f *File) string {
	switch {
	case f.Mime == "application/pdf":
		if t := pdftotext(ctx, s.Path(f.Hash)); t != "" {
			return clip(t)
		}
		fh, err := s.Open(f.Hash)
		if err != nil {
			return ""
		}
		defer func() { _ = fh.Close() }()
		b, err := io.ReadAll(io.LimitReader(fh, 64<<20))
		if err != nil {
			return ""
		}
		return clip(PDFText(ctx, b))
	case strings.HasPrefix(f.Mime, "text/") && !strings.Contains(f.Mime, "html"), f.Mime == "application/json":
		fh, err := s.Open(f.Hash)
		if err != nil {
			return ""
		}
		defer func() { _ = fh.Close() }()
		b, _ := io.ReadAll(io.LimitReader(fh, MaxText))
		if !utf8.Valid(b) {
			b = bytes.ToValidUTF8(b, []byte(" "))
		}
		return clip(string(b))
	}
	return ""
}

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > MaxText {
		s = s[:MaxText]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

// pdftotextLimits: an uploaded PDF must not exhaust the server (security
// review N6, N12). More text than the index keeps is cut off.
var pdftotextLimits = toolrun.Limits{Memory: 1 << 30, CPUSeconds: 30, FileBytes: 1 << 20, Output: 4 * MaxText, Timeout: 30 * time.Second}

func pdftotext(ctx context.Context, path string) string {
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		return ""
	}
	out, err := toolrun.Output(ctx, pdftotextLimits, true, bin, "-q", "-enc", "UTF-8", path, "-") // path of a stored file (generated, never starts with "-")
	if err != nil {
		return ""
	}
	return string(out)
}

var (
	streamRe = regexp.MustCompile(`(?s)<<(.*?)>>\s*stream\r?\n`)
	textOpRe = regexp.MustCompile(`(?s)(\((?:\\.|[^\\)])*\)|\[(?:[^\]])*\])\s*(Tj|TJ|'|")`)
	strRe    = regexp.MustCompile(`\((?:\\.|[^\\)])*\)`)
)

// Limits of the fallback extractor (security review N6): an uploaded PDF
// of a few MB could otherwise inflate to gigabytes of text. The text
// collected stops at what the index keeps (with room for the white space
// clip removes), the bytes inflated in all streams together and the
// number of streams are bounded, and a cancelled request stops it.
const (
	pdfMaxStreams   = 2000
	pdfMaxStream    = 8 << 20  // inflated bytes of one stream
	pdfMaxInflated  = 64 << 20 // inflated bytes of all streams
	pdfMaxCollected = 2 * MaxText
)

// PDFText is a small fallback extractor for PDFs with simple (WinAnsi /
// standard encoded) fonts: it inflates FlateDecode streams and collects the
// strings of the text-showing operators Tj, TJ, ' and ", within the limits
// above.
func PDFText(ctx context.Context, b []byte) string {
	var out strings.Builder
	inflated := 0
	idx := streamRe.FindAllSubmatchIndex(b, -1)
	if len(idx) > pdfMaxStreams {
		idx = idx[:pdfMaxStreams]
	}
	for _, m := range idx {
		if ctx.Err() != nil || out.Len() >= pdfMaxCollected || inflated >= pdfMaxInflated {
			break
		}
		dict := string(b[m[2]:m[3]])
		start := m[1]
		end := bytes.Index(b[start:], []byte("endstream"))
		if end < 0 {
			continue
		}
		data := b[start : start+end]
		if strings.Contains(dict, "/FlateDecode") {
			zr, err := zlib.NewReader(bytes.NewReader(data))
			if err != nil {
				continue
			}
			room := min(pdfMaxStream, pdfMaxInflated-inflated)
			dec, _ := io.ReadAll(io.LimitReader(zr, int64(room)))
			_ = zr.Close()
			inflated += len(dec)
			data = dec
		} else if strings.Contains(dict, "/Filter") {
			continue // other filters (images etc.) are not text
		}
		if !bytes.Contains(data, []byte("BT")) {
			continue
		}
		for _, op := range textOpRe.FindAllSubmatch(data, -1) {
			for _, sm := range strRe.FindAll(op[1], -1) {
				out.WriteString(unescapePDF(sm[1 : len(sm)-1]))
			}
			out.WriteByte(' ')
			if out.Len() >= pdfMaxCollected {
				break
			}
		}
		out.WriteByte('\n')
	}
	return out.String()
}

func unescapePDF(s []byte) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b.WriteRune(rune(c)) // Latin-1 / WinAnsi approximation
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r', 't', 'b', 'f':
			b.WriteByte(' ')
		case '(', ')', '\\':
			b.WriteByte(s[i])
		default:
			if s[i] >= '0' && s[i] <= '7' {
				v, n := 0, 0
				for n < 3 && i < len(s) && s[i] >= '0' && s[i] <= '7' {
					v = v*8 + int(s[i]-'0')
					i++
					n++
				}
				i--
				b.WriteRune(rune(v))
			}
		}
	}
	return b.String()
}
