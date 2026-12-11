package server_test

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

// pagesPDF makes a PDF with one page per text (Helvetica, plain ASCII).
func pagesPDF(texts ...string) []byte {
	var b bytes.Buffer
	offs := []int{}
	obj := func(s string) { offs = append(offs, b.Len()); b.WriteString(s) }
	b.WriteString("%PDF-1.4\n")
	n := len(texts)
	kids := make([]string, n)
	for i := range texts {
		kids[i] = fmt.Sprintf("%d 0 R", 4+2*i)
	}
	obj("1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n")
	obj(fmt.Sprintf("2 0 obj << /Type /Pages /Kids [%s] /Count %d >> endobj\n", strings.Join(kids, " "), n))
	obj("3 0 obj << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> endobj\n")
	for i, text := range texts {
		var cs bytes.Buffer
		zw := zlib.NewWriter(&cs)
		fmt.Fprintf(zw, "BT /F1 18 Tf 72 720 Td (%s) Tj ET", text)
		_ = zw.Close()
		obj(fmt.Sprintf("%d 0 obj << /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >> endobj\n", 4+2*i, 5+2*i))
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj << /Length %d /Filter /FlateDecode >> stream\n", 5+2*i, cs.Len())
		b.Write(cs.Bytes())
		b.WriteString("\nendstream endobj\n")
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer << /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offs)+1, xref)
	return b.Bytes()
}

// TestPDFBook covers the flip book of a PDF (macro "pdf"): the page count
// and the page images also for a PDF that may leave as a file, the text of
// each page (only for those who may view the file), no text for a
// protected file (view only or with a watermark), and the macro, which
// shows only a PDF the reader may view. It needs poppler-utils (pdfinfo,
// pdftoppm, pdftotext), as the server does.
func TestPDFBook(t *testing.T) {
	for _, tool := range []string{"pdfinfo", "pdftoppm", "pdftotext"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s missing: install poppler-utils (the server needs it for PDF pages)", tool)
		}
	}
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var open, closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Library"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Vault"}}, &closed, 201)
	code, book := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": open.ID, "title": "Annual report"}, "report.pdf", pagesPDF("First page about otters", "Second page about beavers"))
	if code != 201 {
		t.Fatalf("upload %d", code)
	}

	// the page count and the pictures of the pages, on request also for a PDF that may leave
	var info struct {
		Pages int `json:"pages"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/media/%d/view?pages=1", book.ID), nil, &info, 200)
	if info.Pages != 2 {
		t.Fatalf("pages %+v", info)
	}
	c, img, typ := admin.fetch(t, fmt.Sprintf("/api/v1/media/%d/view?pages=1&page=2&w=600", book.ID))
	if c != 200 || typ.Get("Content-Type") != "image/jpeg" || len(img) < 100 {
		t.Fatalf("page image: %d %s %d", c, typ, len(img))
	}
	// without pages=1 the file itself, as before
	if c, b, typ := admin.fetch(t, fmt.Sprintf("/api/v1/media/%d/view", book.ID)); c != 200 || !strings.HasPrefix(typ.Get("Content-Type"), "application/pdf") || !bytes.HasPrefix(b, []byte("%PDF")) {
		t.Fatalf("the PDF itself: %d %s", c, typ)
	}

	// the text of each page
	type pageText struct {
		Page  int    `json:"page"`
		Pages int    `json:"pages"`
		Text  string `json:"text"`
	}
	var p1, p2 pageText
	admin.must("GET", fmt.Sprintf("/api/v1/media/%d/text?page=1", book.ID), nil, &p1, 200)
	admin.must("GET", fmt.Sprintf("/api/v1/media/%d/text?page=2", book.ID), nil, &p2, 200)
	if p1.Text != "First page about otters" || p2.Text != "Second page about beavers" || p1.Pages != 2 || p2.Page != 2 {
		t.Fatalf("text of the pages: %+v %+v", p1, p2)
	}
	for page, want := range map[string]int{"0": 404, "3": 404, "-1": 400, "x": 400} {
		if c := admin.do("GET", fmt.Sprintf("/api/v1/media/%d/text?page=%s", book.ID, page), nil, nil); c != want {
			t.Errorf("page %s: %d, want %d", page, c, want)
		}
	}
	// only a PDF has pages
	_, png := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": open.ID, "title": "Logo"}, "logo.png", testPNG(8, 8))
	if c := admin.do("GET", fmt.Sprintf("/api/v1/media/%d/text?page=1", png.ID), nil, nil); c != 400 {
		t.Fatalf("text of a picture: %d", c)
	}

	// someone who may not view the file gets nothing, a guest neither
	_, secret := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": closed.ID, "title": "Board"}, "board.pdf", pagesPDF("Secret plans of the board"))
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "pia", "password": "Pia-Passw0rd!xy"}, &u, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1}, nil, 201)
	pia := e.client()
	pia.login("pia", "Pia-Passw0rd!xy")
	if c := pia.do("GET", fmt.Sprintf("/api/v1/media/%d/text?page=1", secret.ID), nil, nil); c != 404 && c != 403 {
		t.Fatalf("text of a file pia may not view: %d", c)
	}
	if c := e.client().do("GET", fmt.Sprintf("/api/v1/media/%d/text?page=1", secret.ID), nil, nil); c != 401 && c != 404 && c != 403 {
		t.Fatalf("text for a guest: %d", c)
	}
	var seen pageText
	pia.must("GET", fmt.Sprintf("/api/v1/media/%d/text?page=1", book.ID), nil, &seen, 200)

	// a protected file: only page images, no text (view only, or with a watermark)
	admin.must("PATCH", fmt.Sprintf("/api/v1/media/%d", book.ID), map[string]any{"download": false}, nil, 200)
	if c := pia.do("GET", fmt.Sprintf("/api/v1/media/%d/text?page=1", book.ID), nil, nil); c != 403 {
		t.Fatalf("text of a view-only file: %d", c)
	}
	_, marked := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": open.ID, "title": "Marked",
		"watermark": map[string]any{"mode": "viewer_view", "user": true, "date": true}}, "marked.pdf", pagesPDF("Marked text"))
	if c := admin.do("GET", fmt.Sprintf("/api/v1/media/%d/text?page=1", marked.ID), nil, nil); c != 403 {
		t.Fatalf("text of a file with a watermark: %d", c)
	}
	if c, _, typ := admin.fetch(t, fmt.Sprintf("/api/v1/media/%d/view?pages=1&page=1", marked.ID)); c != 200 || typ.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("page image of a marked file: %d %s", c, typ)
	}

	// the macro: the flip book for those who may view the PDF, a note for the others
	var el elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Reports",
		"body": map[string]any{"format": "markdown", "source": fmt.Sprintf("::pdf{medium=%d page=2}\n\n::pdf{medium=%d}\n", book.ID, secret.ID)}}, &el, 201)
	var v struct {
		HTML string `json:"html"`
	}
	pia.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", el.ID), nil, &v, 200)
	if !strings.Contains(v.HTML, fmt.Sprintf(`data-medium="%d" data-page="2"`, book.ID)) || strings.Contains(v.HTML, fmt.Sprintf(`data-medium="%d"`, secret.ID)) ||
		strings.Contains(v.HTML, "Board") || !strings.Contains(v.HTML, "not available") {
		t.Fatalf("flip books for pia: %s", v.HTML)
	}
	// a view-only PDF: no link to the file in the figure
	if strings.Contains(v.HTML, fmt.Sprintf(`href="/api/v1/media/%d/view"`, book.ID)) {
		t.Fatalf("link to a view-only file: %s", v.HTML)
	}
}
