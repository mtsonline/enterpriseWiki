package media

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/toolrun"
)

// MaxPageText is the most text of one page that is returned.
const MaxPageText = 256 << 10

// pdfTextLimits: one page of an uploaded PDF must not exhaust the server.
var pdfTextLimits = toolrun.Limits{Memory: 512 << 20, CPUSeconds: 30, FileBytes: 1 << 20, Output: 2 * MaxPageText, Timeout: 30 * time.Second}

// PageText is the text of one page of a PDF.
type PageText struct {
	Page  int    `json:"page"`
	Pages int    `json:"pages"`
	Text  string `json:"text"`
}

// PageText returns the text of one page of a PDF medium: the text version
// of the flip book, so that the page images have a text alternative
// (accessibility). It needs the right to view the medium. A protected PDF
// gives no text (403 "protected"): one that may only be viewed, carries a
// watermark or lies in a category whose files are marked, because its text
// would leave without the restriction or the mark.
func (s *Service) PageText(ctx context.Context, id int64, page int) (*PageText, error) {
	m, perms, err := s.require(ctx, id, View)
	if err != nil {
		return nil, err
	}
	if m.Mime != "application/pdf" {
		return nil, apperr.BadRequest("only a PDF has pages")
	}
	if perms&Download == 0 || (m.Watermark.Mode != "" && m.Watermark.Mode != WMNone) || s.marked(ctx, m.CategoryID) {
		return nil, apperr.New(403, "protected", "the text of this file is protected; it is shown only as page images")
	}
	data, err := s.read(m.hash)
	if err != nil {
		return nil, err
	}
	n, err := pdfPageCount(ctx, s, m.hash, data)
	if err != nil {
		return nil, err
	}
	if page < 1 || page > n {
		return nil, apperr.NotFound("page")
	}
	key := "pagetext|" + m.hash + "|" + strconv.Itoa(page)
	if b, ok := s.files.CacheGet(key); ok {
		return &PageText{Page: page, Pages: n, Text: string(b)}, nil
	}
	bin, err := pdfTool("pdftotext")
	if err != nil {
		return nil, err
	}
	var text string
	err = withTempPDF(data, func(p string) error {
		pg := strconv.Itoa(page)
		out, err := toolrun.Output(ctx, pdfTextLimits, true, bin, "-q", "-enc", "UTF-8", "-f", pg, "-l", pg, p, "-") // numeric arguments, generated temp path
		if err != nil {
			return apperr.BadRequest("cannot read the text of the page")
		}
		text = cleanPageText(string(out))
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.files.CachePut(key, []byte(text))
	return &PageText{Page: page, Pages: n, Text: text}, nil
}

// cleanPageText keeps the paragraphs (blank lines) and joins the lines of
// one paragraph; form feeds and invalid UTF-8 go, and the text is cut at
// MaxPageText.
func cleanPageText(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\f", "\n"), " ")
	var paras []string
	for _, p := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n\n") {
		if p = strings.Join(strings.Fields(p), " "); p != "" {
			paras = append(paras, p)
		}
	}
	out := strings.Join(paras, "\n\n")
	if len(out) > MaxPageText {
		out = out[:MaxPageText]
		for !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
	}
	return out
}
