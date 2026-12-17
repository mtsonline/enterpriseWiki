package mail

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	netmail "net/mail"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/htmlindex"
)

// Inbound is an e-mail to the mailbox of e-mail to plugins, read and
// checked by ParseInbound. Nothing in it is trusted beyond what Checked
// says: the sender chooses every header.
type Inbound struct {
	// Subs are the sub-addresses (after "<mailbox>+", lower case) the
	// mail names in Delivered-To, X-Original-To, To and Cc, each once.
	Subs []string
	// From is the one address of the From header, lower case.
	From string
	// Checked: the topmost Authentication-Results is the wiki's own mail
	// server's (authserv-id) and says dmarc=pass for the domain of From.
	Checked bool
	// AuthResults is that header, for the plugin and the audit log.
	AuthResults string
	// Auto: an automatic mail (Auto-Submitted, Precedence, list, bounce),
	// which never gets an answer.
	Auto        bool
	Subject     string
	Text        string
	HTML        string // cleaned
	Attachments []Attachment
	MessageID   string
	InReplyTo   string
}

const (
	maxInboundAttachments = 20
	maxMIMEDepth          = 5
)

// ErrNotForPlugins: the mail names no sub-address of the mailbox.
var ErrNotForPlugins = errors.New("the mail is sent to no address of a plugin")

// ParseInbound reads a mail of the mailbox address (wiki@example.com),
// checks the sender against the Authentication-Results of the server
// authservID and extracts text, cleaned HTML and attachments. A mail
// without a sub-address of the mailbox gives ErrNotForPlugins.
func ParseInbound(raw []byte, mailbox, authservID string) (*Inbound, error) {
	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("not a mail: %w", err)
	}
	in := &Inbound{Subs: subAddresses(msg.Header, mailbox)}
	if len(in.Subs) == 0 {
		return nil, ErrNotForPlugins
	}
	dec := mime.WordDecoder{CharsetReader: charsetReader}
	if from, err := netmail.ParseAddressList(msg.Header.Get("From")); err == nil && len(from) == 1 {
		in.From = strings.ToLower(from[0].Address)
	}
	in.AuthResults, in.Checked = checkAuthResults(msg.Header["Authentication-Results"], authservID, in.From)
	in.Auto = automatic(msg.Header)
	if s, err := dec.DecodeHeader(msg.Header.Get("Subject")); err == nil {
		in.Subject = cleanLine(s)
	}
	in.MessageID = strings.TrimSpace(msg.Header.Get("Message-Id"))
	if in.MessageID == "" || len(in.MessageID) > 250 {
		// without a usable id the content names the mail, so that a copy
		// read twice is still recognised
		sum := sha256.Sum256(raw)
		in.MessageID = "<" + hex.EncodeToString(sum[:16]) + "@ewiki.invalid>"
	}
	if r := strings.TrimSpace(msg.Header.Get("In-Reply-To")); len(r) <= 250 {
		in.InReplyTo = r
	}
	var html string
	walkParts(msg.Header, msg.Body, 0, func(ct, disp, name string, body []byte) {
		mt, params, _ := mime.ParseMediaType(ct)
		if mt == "" {
			mt = "text/plain"
		}
		attachment := strings.HasPrefix(strings.ToLower(disp), "attachment") || (name != "" && !strings.HasPrefix(mt, "text/"))
		switch {
		case !attachment && mt == "text/plain" && in.Text == "":
			in.Text = toUTF8(body, params["charset"])
		case !attachment && mt == "text/html" && html == "":
			html = toUTF8(body, params["charset"])
		case len(in.Attachments) < maxInboundAttachments:
			// only the last part of a path the sender put in the name
			name = name[strings.LastIndexAny(name, `/\`)+1:]
			in.Attachments = append(in.Attachments, Attachment{Name: attachmentName(name), ContentType: mt, Data: body})
		}
	})
	if html != "" {
		in.HTML = SanitizeHTML(html)
	}
	return in, nil
}

// subAddresses lists the sub-addresses of the mailbox the mail names.
func subAddresses(h netmail.Header, mailbox string) []string {
	at := strings.LastIndex(mailbox, "@")
	if at <= 0 {
		return nil
	}
	local, domain := strings.ToLower(mailbox[:at]), strings.ToLower(mailbox[at+1:])
	var out []string
	seen := map[string]bool{}
	for _, field := range []string{"Delivered-To", "X-Original-To", "To", "Cc"} {
		for _, v := range h[field] {
			list, err := netmail.ParseAddressList(v)
			if err != nil {
				continue
			}
			for _, a := range list {
				addr := strings.ToLower(a.Address)
				i := strings.LastIndex(addr, "@")
				if i <= 0 || addr[i+1:] != domain || !strings.HasPrefix(addr[:i], local+"+") {
					continue
				}
				sub := addr[len(local)+1 : i]
				if sub != "" && !seen[sub] {
					seen[sub] = true
					out = append(out, sub)
				}
			}
		}
	}
	return out
}

// checkAuthResults takes only the topmost Authentication-Results: it must
// come from the wiki's own server (authservID). The server adds its own on
// top and removes ones with its id from outside (RFC 8601, section 5); a
// header further down could come from anyone. The sender counts as checked
// when every dmarc result in it is pass and names the domain of from.
func checkAuthResults(headers []string, authservID, from string) (string, bool) {
	if len(headers) == 0 || authservID == "" || from == "" {
		return "", false
	}
	top := strings.Join(strings.Fields(headers[0]), " ")
	parts := strings.Split(stripComments(top), ";")
	id := strings.Fields(parts[0])
	if len(id) == 0 || !strings.EqualFold(id[0], authservID) {
		return "", false
	}
	domain := from[strings.LastIndex(from, "@")+1:]
	dmarc := 0
	for _, p := range parts[1:] {
		f := strings.Fields(p)
		if len(f) == 0 {
			continue
		}
		method, result, _ := strings.Cut(strings.ToLower(f[0]), "=")
		method, _, _ = strings.Cut(method, "/")
		if method != "dmarc" {
			continue
		}
		dmarc++
		aligned := false
		for _, prop := range f[1:] {
			if k, v, ok := strings.Cut(prop, "="); ok && strings.EqualFold(k, "header.from") && strings.EqualFold(strings.Trim(v, `"`), domain) {
				aligned = true
			}
		}
		if result != "pass" || !aligned {
			return top, false
		}
	}
	return top, dmarc > 0
}

// stripComments removes (comments) of a structured header, also nested
// ones, so that a comment cannot pretend to be a result.
func stripComments(s string) string {
	var b strings.Builder
	depth := 0
	quoted := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			if depth == 0 {
				b.WriteByte(c)
				b.WriteByte(s[i+1])
			}
			i++
		case c == '"' && depth == 0:
			quoted = !quoted
			b.WriteByte(c)
		case c == '(' && !quoted:
			depth++
		case c == ')' && !quoted && depth > 0:
			depth--
		case depth == 0:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// automatic reports an automatic mail (RFC 3834 and common list headers),
// which must never get an automatic answer (no loops, no backscatter).
func automatic(h netmail.Header) bool {
	if v := strings.ToLower(strings.TrimSpace(h.Get("Auto-Submitted"))); v != "" && v != "no" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Precedence"))) {
	case "bulk", "list", "junk", "auto_reply":
		return true
	}
	if h.Get("List-Id") != "" || h.Get("List-Unsubscribe") != "" || h.Get("X-Auto-Response-Suppress") != "" {
		return true
	}
	if rp := strings.TrimSpace(h.Get("Return-Path")); rp == "<>" {
		return true
	}
	mt, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	return mt == "multipart/report"
}

// partHeader is the header of a mail or of one of its parts.
type partHeader interface{ Get(string) string }

// walkParts calls leaf for every part that is not multipart, decoded
// (base64, quoted-printable).
func walkParts(h partHeader, r io.Reader, depth int, leaf func(ct, disp, name string, body []byte)) {
	if depth > maxMIMEDepth {
		return
	}
	ct := h.Get("Content-Type")
	mt, params, _ := mime.ParseMediaType(ct)
	if strings.HasPrefix(mt, "multipart/") {
		mr := multipart.NewReader(r, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				return
			}
			walkParts(p.Header, p, depth+1, leaf)
		}
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding"))) {
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, &newlineSkipper{r: r})
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	}
	body, err := io.ReadAll(r)
	if err != nil {
		return
	}
	disp, dparams, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	name := dparams["filename"]
	if name == "" {
		name = params["name"]
	}
	dec := mime.WordDecoder{CharsetReader: charsetReader}
	if n, err := dec.DecodeHeader(name); err == nil {
		name = n
	}
	leaf(ct, disp, name, body)
}

// newlineSkipper drops line breaks and spaces of base64 bodies.
type newlineSkipper struct{ r io.Reader }

func (n *newlineSkipper) Read(p []byte) (int, error) {
	for {
		k, err := n.r.Read(p)
		j := 0
		for _, c := range p[:k] {
			if c != '\r' && c != '\n' && c != ' ' && c != '\t' {
				p[j] = c
				j++
			}
		}
		if j > 0 || err != nil {
			return j, err
		}
	}
}

// charsetReader converts the charsets of headers to UTF-8.
func charsetReader(charset string, r io.Reader) (io.Reader, error) {
	enc, err := htmlindex.Get(charset)
	if err != nil {
		return nil, err
	}
	return enc.NewDecoder().Reader(r), nil
}

// toUTF8 converts a body to UTF-8; what cannot be read becomes U+FFFD.
func toUTF8(b []byte, charset string) string {
	if charset != "" && !strings.EqualFold(charset, "utf-8") && !strings.EqualFold(charset, "us-ascii") {
		if enc, err := htmlindex.Get(charset); err == nil {
			if out, err := enc.NewDecoder().Bytes(b); err == nil {
				b = out
			}
		}
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

// cleanLine keeps one line of text: no control characters.
func cleanLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	return strings.TrimSpace(s)
}
