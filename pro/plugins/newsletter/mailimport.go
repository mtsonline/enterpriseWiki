package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"html"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/richardlehane/mscfb"
	"golang.org/x/text/encoding/htmlindex"
)

// Templates from e-mails (decision of 30.12.2026): an e-mail saved as
// .eml (RFC 5322 with MIME) or as an Outlook .msg file becomes a template.
// Its subject is the title; its content is the HTML part, else the text
// part. Pictures embedded in the mail and attachments are left out and
// counted, so the person knows what to add. The wiki scanned the file
// before the plugin got it; the reading here is bounded (parts, depth,
// size) because the file comes from anyone who may write issues.

// Limits of reading an e-mail.
const (
	mailMaxDepth = 5        // nested multipart parts
	mailMaxParts = 200      // parts of one e-mail
	mailMaxBody  = 16 << 20 // bytes of the decoded content kept
)

// mailContent is what a template takes from an e-mail.
type mailContent struct {
	Subject string
	HTML    string // the HTML part, or the text part as HTML
	Skipped int    // attachments and embedded pictures left out
}

var errNotMail = errors.New("the file is not an e-mail (.eml or .msg)")

// readMail reads an .eml or .msg file (by its content: an .msg file is a
// compound file).
func readMail(data []byte) (mailContent, error) {
	if bytes.HasPrefix(data, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) {
		return readMSG(data)
	}
	return readEML(data)
}

// readEML reads an e-mail in the format of RFC 5322 with MIME parts.
func readEML(data []byte) (mailContent, error) {
	m, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		return mailContent{}, errNotMail
	}
	var out mailContent
	dec := mime.WordDecoder{CharsetReader: charsetReader}
	if s, err := dec.DecodeHeader(m.Header.Get("Subject")); err == nil {
		out.Subject = s
	}
	var htmlPart, textPart string
	parts := 0
	var walk func(header map[string][]string, body io.Reader, depth int) error
	walk = func(header map[string][]string, body io.Reader, depth int) error {
		parts++
		if parts > mailMaxParts || depth > mailMaxDepth {
			return errors.New("the e-mail has too many or too deeply nested parts")
		}
		h := mail.Header(header)
		mt, params, err := mime.ParseMediaType(h.Get("Content-Type"))
		if err != nil {
			mt, params = "text/plain", map[string]string{}
		}
		disposition, _, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
		switch {
		case strings.HasPrefix(mt, "multipart/"):
			r := multipart.NewReader(body, params["boundary"])
			for {
				p, err := r.NextRawPart()
				if errors.Is(err, io.EOF) {
					return nil
				}
				if err != nil {
					return errNotMail
				}
				if err := walk(p.Header, p, depth+1); err != nil {
					return err
				}
			}
		case disposition == "attachment" || (mt != "text/html" && mt != "text/plain"):
			out.Skipped++ // an attachment or an embedded picture
			return nil
		}
		text, err := decodePart(body, h.Get("Content-Transfer-Encoding"), params["charset"])
		if err != nil {
			return err
		}
		if mt == "text/html" && htmlPart == "" {
			htmlPart = text
		} else if mt == "text/plain" && textPart == "" {
			textPart = text
		}
		return nil
	}
	if err := walk(m.Header, m.Body, 0); err != nil {
		return mailContent{}, err
	}
	out.HTML = mailHTML(htmlPart, textPart)
	if out.HTML == "" {
		return mailContent{}, errors.New("the e-mail has no text")
	}
	return out, nil
}

// decodePart decodes the transfer encoding and the character set of a
// text part, at most mailMaxBody bytes.
func decodePart(body io.Reader, encoding, charset string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, &skipSpace{r: body})
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	}
	if charset != "" && !strings.EqualFold(charset, "utf-8") && !strings.EqualFold(charset, "us-ascii") {
		r, err := charsetReader(charset, body)
		if err != nil {
			return "", err
		}
		body = r
	}
	raw, err := io.ReadAll(io.LimitReader(body, mailMaxBody+1))
	if err != nil {
		return "", errNotMail
	}
	if len(raw) > mailMaxBody {
		return "", errors.New("the text of the e-mail is too large")
	}
	return strings.ToValidUTF8(string(raw), "\uFFFD"), nil
}

// charsetReader reads a text in a character set of the WHATWG encoding
// standard as UTF-8.
func charsetReader(charset string, r io.Reader) (io.Reader, error) {
	enc, err := htmlindex.Get(charset)
	if err != nil {
		return nil, errors.New("the e-mail uses an unknown character set")
	}
	return enc.NewDecoder().Reader(r), nil
}

// skipSpace drops line breaks and spaces of a Base64 body.
type skipSpace struct{ r io.Reader }

func (s *skipSpace) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	k := 0
	for _, b := range p[:n] {
		if b != '\r' && b != '\n' && b != ' ' && b != '\t' {
			p[k] = b
			k++
		}
	}
	return k, err
}

// mailHTML is the content of a template: the HTML part (the wiki cleans it
// when it shows the page), else the text part as paragraphs.
func mailHTML(htmlPart, textPart string) string {
	if strings.TrimSpace(htmlPart) != "" {
		return htmlPart
	}
	var b strings.Builder
	for _, para := range strings.Split(strings.ReplaceAll(textPart, "\r\n", "\n"), "\n\n") {
		if strings.TrimSpace(para) == "" {
			continue
		}
		b.WriteString("<p>" + strings.ReplaceAll(html.EscapeString(para), "\n", "<br>") + "</p>\n")
	}
	return b.String()
}

// Streams of an Outlook .msg file (MS-OXMSG): the subject and the plain
// text as Unicode strings, the HTML as binary; attachments are storages.
const (
	msgSubject = "__substg1.0_0037001F"
	msgText    = "__substg1.0_1000001F"
	msgHTML    = "__substg1.0_10130102"
)

// readMSG reads an Outlook .msg file (a compound file).
func readMSG(data []byte) (mailContent, error) {
	r, err := mscfb.New(bytes.NewReader(data))
	if err != nil {
		return mailContent{}, errNotMail
	}
	var out mailContent
	var htmlPart, textPart string
	entries := 0
	for {
		f, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return mailContent{}, errNotMail
		}
		if entries++; entries > 10*mailMaxParts {
			return mailContent{}, errors.New("the e-mail has too many parts")
		}
		if len(f.Path) > 0 {
			// inside a storage: an attachment (counted once, by its storage) or a recipient
			if strings.HasPrefix(f.Path[0], "__attach_version1.0_") && len(f.Path) == 1 && f.Name == "__properties_version1.0" {
				out.Skipped++
			}
			continue
		}
		if f.Name != msgSubject && f.Name != msgText && f.Name != msgHTML {
			continue
		}
		if f.Size > mailMaxBody {
			return mailContent{}, errors.New("the text of the e-mail is too large")
		}
		raw, err := io.ReadAll(io.LimitReader(f, mailMaxBody))
		if err != nil {
			return mailContent{}, errNotMail
		}
		switch f.Name {
		case msgSubject:
			out.Subject = utf16String(raw)
		case msgText:
			textPart = utf16String(raw)
		case msgHTML:
			if utf8.Valid(raw) {
				htmlPart = string(raw)
			} else {
				// HTML of an older Outlook in the code page of Windows
				htmlPart = strings.ToValidUTF8(string(raw), "\uFFFD")
			}
		}
	}
	out.HTML = mailHTML(htmlPart, textPart)
	if out.HTML == "" {
		return mailContent{}, errors.New("the e-mail has no text (an Outlook file with only rich text is not read yet)")
	}
	return out, nil
}

// utf16String reads a Unicode string of an .msg file (UTF-16, little
// endian, maybe ending with a zero).
func utf16String(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	for len(u) > 0 && u[len(u)-1] == 0 {
		u = u[:len(u)-1]
	}
	return string(utf16.Decode(u))
}
