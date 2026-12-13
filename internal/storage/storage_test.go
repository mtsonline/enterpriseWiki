package storage

import (
	"bytes"
	"compress/zlib"
	"context"
	"runtime"
	"strings"
	"testing"
)

func TestPDFText(t *testing.T) {
	var cs bytes.Buffer
	zw := zlib.NewWriter(&cs)
	zw.Write([]byte(`BT /F1 12 Tf (Hello \(PDF\) world) Tj [(Split) -200 (Text)] TJ ET`))
	zw.Close()
	pdf := []byte("%PDF-1.4\n4 0 obj << /Length 10 /Filter /FlateDecode >> stream\n")
	pdf = append(pdf, cs.Bytes()...)
	pdf = append(pdf, []byte("\nendstream endobj\n")...)
	got := PDFText(context.Background(), pdf)
	if !strings.Contains(got, "Hello (PDF) world") || !strings.Contains(got, "SplitText") {
		t.Fatalf("%q", got)
	}
}

func TestDetectMime(t *testing.T) {
	cases := map[string]string{
		"a.pdf":  DetectMime([]byte("%PDF-1.7"), "a.pdf"),
		"a.svg":  DetectMime([]byte("<svg xmlns=\"http://www.w3.org/2000/svg\">"), "a.svg"),
		"a.html": DetectMime([]byte("hello"), "a.html"),
		"a.csv":  DetectMime([]byte("a,b\n1,2"), "a.csv"),
	}
	if cases["a.pdf"] != "application/pdf" || strings.Contains(cases["a.svg"], "svg") || strings.Contains(cases["a.html"], "html") || cases["a.csv"] != "text/csv; charset=utf-8" {
		t.Fatalf("%v", cases)
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{"../../etc/passwd": "passwd", `C:\x\y.doc`: "y.doc", "a\x00b": "a_b", "..": "file", "": "file"} {
		if got := CleanName(in); got != want {
			t.Errorf("%q -> %q", in, got)
		}
	}
}

// TestPDFTextBomb (security review N6): a small PDF whose streams inflate
// to masses of text is read within the limits – bounded text, bounded
// memory – and a cancelled request stops it.
func TestPDFTextBomb(t *testing.T) {
	var content bytes.Buffer
	content.WriteString("BT ")
	for content.Len() < 32<<20 {
		content.WriteString("(" + strings.Repeat("x", 200) + ") Tj ")
	}
	content.WriteString("ET")
	var cs bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&cs, zlib.BestCompression)
	zw.Write(content.Bytes())
	zw.Close()
	pdf := []byte("%PDF-1.4\n")
	for i := 0; i < 30; i++ {
		pdf = append(pdf, []byte("4 0 obj << /Length 10 /Filter /FlateDecode >> stream\n")...)
		pdf = append(pdf, cs.Bytes()...)
		pdf = append(pdf, []byte("\nendstream endobj\n")...)
	}
	if len(pdf) > 5<<20 {
		t.Fatalf("the test PDF is %d bytes", len(pdf))
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	got := PDFText(context.Background(), pdf)
	runtime.ReadMemStats(&after)
	if len(got) > pdfMaxCollected+1024 {
		t.Fatalf("collected %d bytes of text, at most %d", len(got), pdfMaxCollected)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 1<<30 {
		t.Fatalf("allocated %d MB", alloc>>20)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := PDFText(ctx, pdf); got != "" {
		t.Fatalf("a cancelled request collected %d bytes", len(got))
	}
}
