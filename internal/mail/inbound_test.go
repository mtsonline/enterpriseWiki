package mail

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// inboundMail builds a mail to the mailbox wiki@example.com.
func inboundMail(headers, body string) []byte {
	return []byte(strings.ReplaceAll(headers+"\n\n"+body, "\n", "\r\n"))
}

const okResults = "Authentication-Results: mx.example.com; spf=pass smtp.mailfrom=example.org;\n dkim=pass header.d=example.org; dmarc=pass (p=reject) header.from=example.org"

// TestParseInboundSender: only the topmost Authentication-Results of the
// wiki's own server counts, with dmarc=pass for the domain of From.
func TestParseInboundSender(t *testing.T) {
	base := "From: Ada <Ada@Example.org>\nTo: wiki+example.hello+42@example.com\nSubject: Hi\nMessage-ID: <1@example.org>"
	cases := []struct {
		name    string
		headers string
		checked bool
	}{
		{"own server, pass", okResults + "\n" + base, true},
		{"no results", base, false},
		{"other server", strings.Replace(okResults, "mx.example.com", "mx.evil.example", 1) + "\n" + base, false},
		{"forged below the own one", "Authentication-Results: mx.example.com; dmarc=fail header.from=example.org\n" + okResults + "\n" + base, false},
		{"fail", strings.Replace(okResults, "dmarc=pass", "dmarc=fail", 1) + "\n" + base, false},
		{"other domain", strings.Replace(okResults, "header.from=example.org", "header.from=evil.example", 1) + "\n" + base, false},
		{"pass only in a comment", "Authentication-Results: mx.example.com; dmarc=none (dmarc=pass header.from=example.org) header.from=example.org\n" + base, false},
		{"two senders", okResults + "\n" + strings.Replace(base, "From: Ada <Ada@Example.org>", "From: a@example.org, b@example.org", 1), false},
		{"without dmarc", "Authentication-Results: mx.example.com; spf=pass smtp.mailfrom=example.org\n" + base, false},
	}
	for _, c := range cases {
		in, err := ParseInbound(inboundMail(c.headers, "hello"), "wiki@example.com", "mx.example.com")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if in.Checked != c.checked {
			t.Errorf("%s: checked %v, want %v", c.name, in.Checked, c.checked)
		}
	}
	in, _ := ParseInbound(inboundMail(okResults+"\n"+base, "hello"), "wiki@example.com", "")
	if in.Checked {
		t.Error("without an authserv-id no sender is checked")
	}
}

// TestParseInboundAddresses: sub-addresses of the mailbox only, lower
// case, each once; a mail without one is not for plugins.
func TestParseInboundAddresses(t *testing.T) {
	h := "From: a@example.org\nDelivered-To: wiki+example.hello+7@example.com\nTo: WIKI+Example.Hello+42@EXAMPLE.com, other@example.com, wiki+x@evil.example\nCc: wiki+example.hello+42@example.com"
	in, err := ParseInbound(inboundMail(h, "x"), "wiki@example.com", "mx.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"example.hello+7", "example.hello+42"}; !slices.Equal(in.Subs, want) {
		t.Errorf("subs %v, want %v", in.Subs, want)
	}
	if _, err := ParseInbound(inboundMail("From: a@example.org\nTo: wiki@example.com", "x"), "wiki@example.com", ""); !errors.Is(err, ErrNotForPlugins) {
		t.Errorf("mail to the mailbox itself: %v", err)
	}
}

// TestParseInboundContent: text, cleaned HTML, attachments, charsets.
func TestParseInboundContent(t *testing.T) {
	h := "From: a@example.org\nTo: wiki+example.hello@example.com\nSubject: =?ISO-8859-1?Q?Gr=FC=DFe?=\nMIME-Version: 1.0\nContent-Type: multipart/mixed; boundary=b1"
	body := `--b1
Content-Type: multipart/alternative; boundary=b2

--b2
Content-Type: text/plain; charset=ISO-8859-1
Content-Transfer-Encoding: quoted-printable

Gr=FC=DFe
--b2
Content-Type: text/html; charset=utf-8

<p onclick="x()">Hi<script>alert(1)</script><img src="https://tracker.example/x.png"></p>
--b2--
--b1
Content-Type: application/pdf; name="a.pdf"
Content-Disposition: attachment; filename="../a.pdf"
Content-Transfer-Encoding: base64

SGVs
bG8=
--b1--
`
	in, err := ParseInbound(inboundMail(h, body), "wiki@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	if in.Subject != "Grüße" || strings.TrimSpace(in.Text) != "Grüße" {
		t.Errorf("subject %q, text %q", in.Subject, in.Text)
	}
	if strings.Contains(in.HTML, "script") || strings.Contains(in.HTML, "onclick") || strings.Contains(in.HTML, "img") || !strings.Contains(in.HTML, "Hi") {
		t.Errorf("html not cleaned: %q", in.HTML)
	}
	if len(in.Attachments) != 1 || in.Attachments[0].Name != "a.pdf" || string(in.Attachments[0].Data) != "Hello" || in.Attachments[0].ContentType != "application/pdf" {
		t.Errorf("attachments %+v", in.Attachments)
	}
	if !strings.HasSuffix(in.MessageID, "@ewiki.invalid>") {
		t.Errorf("a mail without Message-ID gets one from its content: %q", in.MessageID)
	}
}

// TestParseInboundAutomatic: automatic mails are recognised (no answer).
func TestParseInboundAutomatic(t *testing.T) {
	for _, h := range []string{"Auto-Submitted: auto-replied", "Precedence: bulk", "List-Id: <x.example.org>", "Return-Path: <>", "Content-Type: multipart/report; boundary=x"} {
		in, err := ParseInbound(inboundMail("From: a@example.org\nTo: wiki+example.hello@example.com\n"+h, "x"), "wiki@example.com", "")
		if err != nil {
			t.Fatal(err)
		}
		if !in.Auto {
			t.Errorf("%s: not taken as automatic", h)
		}
	}
	in, _ := ParseInbound(inboundMail("From: a@example.org\nTo: wiki+example.hello@example.com\nAuto-Submitted: no", "x"), "wiki@example.com", "")
	if in.Auto {
		t.Error("Auto-Submitted: no is a person's mail")
	}
}
