package mail

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	netmail "net/mail"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

func TestBuild(t *testing.T) {
	data := Build("wiki@example.com", "Wiki \"Bot\"", "hr@example.com", []string{"a@example.com"}, []string{"b@example.com"},
		"Grüße\r\nBcc: x@evil", "Hallo Ä\n\nsee https://example.com/x?a=1&b=2", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	msg, err := netmail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	subj, _ := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if subj != "Grüße Bcc: x@evil" || msg.Header.Get("Bcc") != "" {
		t.Fatalf("subject %q", subj)
	}
	if msg.Header.Get("Reply-To") != "<hr@example.com>" || msg.Header.Get("Cc") != "<b@example.com>" || msg.Header.Get("Auto-Submitted") != "auto-generated" {
		t.Fatalf("headers %v", msg.Header)
	}
	from, err := netmail.ParseAddress(msg.Header.Get("From"))
	if err != nil || from.Name != `Wiki "Bot"` || from.Address != "wiki@example.com" {
		t.Fatalf("from %v %v", from, err)
	}
	body, _ := io.ReadAll(msg.Body)
	if !strings.Contains(string(body), "Content-Type: text/html") || !strings.Contains(string(body), "Hallo =C3=84") {
		t.Fatalf("body %s", body)
	}
	if !strings.Contains(TextToHTML("a <b>\nhttps://x.org/y"), `a &lt;b&gt;<br><a href="https://x.org/y">`) {
		t.Fatal(TextToHTML("a <b>\nhttps://x.org/y"))
	}
}

func TestAddresses(t *testing.T) {
	for in, ok := range map[string]bool{"a@b.de": true, "Ann <a@b.de>": true, "a@b.de, c@d.de": false, "-x@y.de": false, "nobody": false, "a@b.de\r\nBcc: c@d": false} {
		if _, err := ParseAddress(in); (err == nil) != ok {
			t.Errorf("%q: %v", in, err)
		}
	}
	if got := SplitAddresses("a@b.de; c@d.de,\n e@f.de ,"); len(got) != 3 {
		t.Fatal(got)
	}
	st, err := config.Open(t.TempDir() + "/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(c *config.Config) error {
		c.Mail.From, c.Mail.AllowedFrom = "wiki@example.com", []string{"*@hr.example.com", "boss@example.com"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s := &Service{cfg: st}
	for addr, ok := range map[string]bool{"wiki@example.com": true, "jobs@hr.example.com": true, "BOSS@example.com": true, "x@example.com": false, "a@evilhr.example.com": false, "x@y@hr.example.com": false} {
		if s.SenderAllowed(addr) != ok {
			t.Errorf("%s: %v", addr, !ok)
		}
	}
}

func TestParseBounce(t *testing.T) {
	// no VERP: the X-Ewiki-Message header of the returned message and the DSN recipient
	raw := strings.ReplaceAll(`From: postmaster@example.net
To: bounces@example.com
Subject: Delivery Status Notification (Failure)
Content-Type: multipart/report; report-type=delivery-status; boundary="X"

--X
Content-Type: message/delivery-status

Reporting-MTA: dns; mx

Final-Recipient: rfc822;<a@example.com>
Action: failed
Status: 5.2.2
Diagnostic-Code: smtp; 552 mailbox full,
  please try again

Final-Recipient: rfc822; b@example.com
Action: delivered
Status: 2.0.0

--X
Content-Type: message/rfc822

X-Ewiki-Message: 77.0123456789abcdef
Subject: Hi

body
--X--
`, "\n", "\r\n")
	bs := ParseBounce([]byte(raw))
	if len(bs) != 1 || bs[0].Addr != "a@example.com" || bs[0].MessageID != 77 || bs[0].Tag != "0123456789abcdef" || bs[0].Status != "5.2.2" || !strings.Contains(bs[0].Diagnosis, "please try again") {
		t.Fatalf("%+v", bs)
	}
	// VERP only, plain text bounce
	raw = "From: x@y\r\nTo: bounces+m5r9tfedcba9876543210@example.com\r\nSubject: Undeliverable: Hi\r\n\r\nsorry\r\n"
	bs = ParseBounce([]byte(raw))
	if len(bs) != 1 || bs[0].MessageID != 5 || bs[0].RcptID != 9 || bs[0].Tag != "fedcba9876543210" {
		t.Fatalf("%+v", bs)
	}
	// a VERP address without the mark is no VERP address of the wiki
	if bs := ParseBounce([]byte("From: x@y\r\nTo: bounces+m5r9@example.com\r\nSubject: Undeliverable: Hi\r\n\r\nsorry\r\n")); len(bs) != 0 {
		t.Fatalf("unmarked VERP address: %+v", bs)
	}
	if len(ParseBounce([]byte("From: a@b\r\nSubject: Hello\r\n\r\nnot a bounce"))) != 0 {
		t.Fatal("normal mail treated as bounce")
	}
}

// TestSanitizeHTML: what others write as HTML for an e-mail keeps its text
// and links but loses scripts, styles, images and other link schemes.
func TestSanitizeHTML(t *testing.T) {
	got := SanitizeHTML(`<p onclick="x()">Hi <b>you</b> <a href="https://example.com/a">link</a> <a href="javascript:alert(1)">bad</a></p>` +
		`<img src="https://example.com/pixel.gif"><script>alert(1)</script><style>p{}</style><table><tr><td colspan="2">x</td></tr></table>`)
	for _, gone := range []string{"onclick", "javascript", "<img", "pixel", "<script", "alert(1)", "<style"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q left in %s", gone, got)
		}
	}
	for _, kept := range []string{"<b>you</b>", `href="https://example.com/a"`, `rel="nofollow"`, `<td colspan="2">x</td>`} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q lost in %s", kept, got)
		}
	}
}

// TestSanitizeHTMLDesign: the design of the editor stays (colors, fonts,
// spacing, borders, alignment, widths, tables as columns) and pictures of
// the message itself (cid:); anything that loads from elsewhere, moves a
// part over another or runs code goes.
func TestSanitizeHTMLDesign(t *testing.T) {
	got := SanitizeHTML(`<div style="max-width:640px;margin:0 auto;font-family:Arial, Helvetica, sans-serif;color:#172b4d;background:#ffffff">` +
		`<p style="text-align:center;font-size:18px;line-height:1.6;padding:4px 8px">Hi</p>` +
		`<table role="presentation" width="100%" cellpadding="0" style="border-collapse:collapse"><tr><td valign="top" bgcolor="#fffae6" style="border:1px solid #c1c7d0;width:50%">A</td></tr></table>` +
		`<img src="cid:img-1@newsletter.example.com" alt="Logo" width="120">` +
		`<p style="position:absolute;top:0;z-index:9;color:red">over</p>` +
		`<p style="background:url(https://example.com/t.gif);color:expression(alert(1))">bg</p>` +
		`<img src="https://example.com/pixel.gif"><img src="cid:bad id">` +
		`<p style="transform:rotate(1deg);display:none">hidden</p></div>`)
	for _, kept := range []string{"max-width: 640px", "margin: 0 auto", "font-family: Arial, Helvetica, sans-serif", "text-align: center",
		"line-height: 1.6", "padding: 4px 8px", `role="presentation"`, `width="100%"`, `valign="top"`, `bgcolor="#fffae6"`,
		"border: 1px solid #c1c7d0", "width: 50%", `src="cid:img-1@newsletter.example.com"`, `alt="Logo"`, "color: red"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q lost in %s", kept, got)
		}
	}
	for _, gone := range []string{"position", "z-index", "url(", "expression", "pixel.gif", "cid:bad", "transform", "display"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q left in %s", gone, got)
		}
	}
}

// TestBuildInlinePictures: pictures with a Content-ID go with the text and
// HTML into a multipart/related entity, inline with their Content-ID; other
// files stay attachments around it; a Content-ID that could break the
// header makes the file an attachment.
func TestBuildInlinePictures(t *testing.T) {
	data := string(BuildMessage(BuildInput{From: "wiki@example.com", To: []string{"a@example.com"}, Subject: "S", Text: "Body",
		HTML: `<p><img src="cid:logo@example.com" alt="Logo"></p>`, Now: time.Now(),
		Attachments: []Attachment{{Name: "logo.png", ContentType: "image/png", Data: []byte("\x89PNG"), ContentID: "logo@example.com"},
			{Name: "report.pdf", ContentType: "application/pdf", Data: []byte("%PDF")},
			{Name: "evil.png", ContentType: "image/png", Data: []byte("x"), ContentID: "a>\r\nBcc: x@example.com"}}}))
	for _, want := range []string{"multipart/mixed", `multipart/related; type="multipart/alternative"`, "Content-ID: <logo@example.com>",
		`Content-Disposition: inline; filename=logo.png`, `Content-Disposition: attachment; filename=report.pdf`, `Content-Disposition: attachment; filename=evil.png`} {
		if !strings.Contains(data, want) {
			t.Errorf("%q missing in\n%s", want, data)
		}
	}
	if strings.Contains(data, "Bcc:") || strings.Index(data, "multipart/related") > strings.Index(data, "Content-ID: <logo@example.com>") {
		t.Errorf("the message: %s", data)
	}
	only := string(BuildMessage(BuildInput{From: "wiki@example.com", To: []string{"a@example.com"}, Subject: "S", Text: "Body", Now: time.Now(),
		Attachments: []Attachment{{Name: "logo.png", ContentType: "image/png", Data: []byte("x"), ContentID: "logo@example.com"}}}))
	if strings.Contains(only, "multipart/mixed") || !strings.Contains(only, "multipart/related") {
		t.Errorf("only pictures: %s", only)
	}
}

// TestBuildAttachments: files go into a multipart/mixed entity after the
// text and HTML, base64 and with a safe name; a type of the caller with
// parameters or a multipart type is not taken over.
func TestBuildAttachments(t *testing.T) {
	data := BuildMessage(BuildInput{From: "wiki@example.com", To: []string{"a@example.com"}, Subject: "S", Text: "Body", Now: time.Now(),
		Attachments: []Attachment{{Name: "../Bericht März.pdf", ContentType: "application/pdf", Data: []byte("%PDF-1.7 x")},
			{Name: "evil\r\nBcc: x@example.com", ContentType: "multipart/mixed; boundary=x", Data: []byte("x")}}})
	msg, err := netmail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Bcc") != "" {
		t.Fatal("a header was injected")
	}
	mt, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/mixed" {
		t.Fatalf("type %s %v", mt, err)
	}
	r := multipart.NewReader(msg.Body, params["boundary"])
	var parts []string
	for {
		p, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		ct, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		parts = append(parts, ct+" "+p.FileName())
		if ct == "application/pdf" {
			b, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, p))
			if err != nil || string(b) != "%PDF-1.7 x" {
				t.Fatalf("attachment %q %v", b, err)
			}
		}
	}
	want := []string{"multipart/alternative ", "application/pdf ..Bericht März.pdf", "application/octet-stream evilBcc: x@example.com"}
	if strings.Join(parts, "|") != strings.Join(want, "|") {
		t.Fatalf("parts %q", parts)
	}
}

// TestBounceTag (security review T4): the mark of a bounce belongs to its
// message and recipient and to the wiki's key; another number or key does
// not fit, and no mark fits nothing.
func TestBounceTag(t *testing.T) {
	key, other := []byte("0123456789abcdef0123456789abcdef"), []byte("fedcba9876543210fedcba9876543210")
	tag := bounceTag(key, 7, 3)
	if len(tag) != 16 || !validTag(key, 7, 3, tag) {
		t.Fatalf("own mark: %q", tag)
	}
	for _, c := range []struct {
		key        []byte
		msg, rcpt  int64
		tag, about string
	}{
		{key, 7, 4, tag, "another recipient"},
		{key, 8, 3, tag, "another message"},
		{key, 7, 0, tag, "the header mark of the message"},
		{other, 7, 3, tag, "another key"},
		{key, 7, 3, "", "no mark"},
	} {
		if validTag(c.key, c.msg, c.rcpt, c.tag) {
			t.Errorf("%s fits", c.about)
		}
	}
}

// TestPreheaderHTML: the preview text is escaped plain text on one line of
// at most 200 characters, hidden in the message and from screen readers.
func TestPreheaderHTML(t *testing.T) {
	got := PreheaderHTML("In <b>short</b>\r\nmore")
	if !strings.Contains(got, `aria-hidden="true">In &lt;b&gt;short&lt;/b&gt; more</div>`) || !strings.Contains(got, "display:none") {
		t.Fatalf("the preview text: %s", got)
	}
	if got := PreheaderHTML(strings.Repeat("é", 250)); strings.Count(got, "é") != 200 {
		t.Fatalf("a long preview text: %d characters", strings.Count(got, "é"))
	}
}
