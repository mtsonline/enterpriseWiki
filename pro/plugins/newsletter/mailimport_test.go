package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadEML: the HTML part of an e-mail with its subject (encoded
// words, another character set, quoted-printable), attachments and
// embedded pictures counted; the text part when there is no HTML; files
// that are no e-mail, and nesting beyond the limit, are refused.
func TestReadEML(t *testing.T) {
	mail := "Subject: =?ISO-8859-1?Q?Gr=FC=DFe_aus_dem_B=FCro?=\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=outer\r\n\r\n" +
		"--outer\r\nContent-Type: multipart/related; boundary=rel\r\n\r\n" +
		"--rel\r\nContent-Type: multipart/alternative; boundary=alt\r\n\r\n" +
		"--alt\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nHello team\r\n" +
		"--alt\r\nContent-Type: text/html; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n<p>Gr=FC=DFe, <b>Team</b></p>\r\n" +
		"--alt--\r\n" +
		"--rel\r\nContent-Type: image/png\r\nContent-ID: <logo>\r\nContent-Transfer-Encoding: base64\r\n\r\niVBORw0KGgo=\r\n" +
		"--rel--\r\n" +
		"--outer\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=a.pdf\r\n\r\n%PDF\r\n" +
		"--outer--\r\n"
	m, err := readMail([]byte(mail))
	if err != nil || m.Subject != "Grüße aus dem Büro" || m.HTML != "<p>Grüße, <b>Team</b></p>" || m.Skipped != 2 {
		t.Fatalf("a mail with HTML: %+v %v", m, err)
	}
	m, err = readMail([]byte("Subject: Plain\r\n\r\nFirst <line>\r\nsecond\r\n\r\nNext"))
	if err != nil || m.HTML != "<p>First &lt;line&gt;<br>second</p>\n<p>Next</p>\n" {
		t.Fatalf("a plain mail: %+v %v", m, err)
	}
	if _, err := readMail([]byte("hello")); err == nil {
		t.Fatal("a text that is no mail")
	}
	deep := "Subject: Deep\r\nContent-Type: multipart/mixed; boundary=b0\r\n\r\n"
	for i := 1; i <= 7; i++ {
		deep += "--b" + string(rune('0'+i-1)) + "\r\nContent-Type: multipart/mixed; boundary=b" + string(rune('0'+i)) + "\r\n\r\n"
	}
	if _, err := readMail([]byte(deep + "--b7\r\nContent-Type: text/plain\r\n\r\nx\r\n")); err == nil || !strings.Contains(err.Error(), "nested") {
		t.Fatalf("parts nested too deeply: %v", err)
	}
}

// TestReadMSG: an Outlook file (the sample of the library that reads
// compound files, read where Go keeps the module; nothing of it is copied
// into the repository): its subject, its text and its attachments counted.
func TestReadMSG(t *testing.T) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/richardlehane/mscfb").Output()
	if err != nil {
		t.Skip("the module is not at hand:", err)
	}
	data, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(out)), "test", "test.msg"))
	if err != nil {
		t.Skip("the sample is not at hand:", err)
	}
	m, err := readMail(data)
	if err != nil || m.Subject != "test" || m.Skipped != 2 || !strings.HasPrefix(m.HTML, "<p>Test</p>") {
		t.Fatalf("an Outlook file: subject %q, skipped %d, %v", m.Subject, m.Skipped, err)
	}
	// a compound file that is broken is no e-mail
	if _, err := readMail(append(data[:600:600], make([]byte, 100)...)); err == nil {
		t.Fatal("a broken compound file")
	}
}
