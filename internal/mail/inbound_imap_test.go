package mail

import (
	"context"
	"net"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestReadMailboxReal reads e-mail to plugins from a real mail server
// (EWIKI_TEST_IMAP=host:imap-port:smtp-port, a mailbox wiki@example.com
// with the password "secret", e.g. GreenMail): a mail is handed over and
// marked read only when its handling succeeded; a failed handling leaves
// it unread for the next run.
func TestReadMailboxReal(t *testing.T) {
	target := os.Getenv("EWIKI_TEST_IMAP")
	if target == "" {
		t.Skip("EWIKI_TEST_IMAP not set (host:imap-port:smtp-port of a test mail server)")
	}
	parts := strings.Split(target, ":")
	if len(parts) != 3 {
		t.Fatalf("EWIKI_TEST_IMAP %q: want host:imap-port:smtp-port", target)
	}
	imapPort, _ := strconv.Atoi(parts[1])
	msg := "From: Ada <ada@example.org>\r\nTo: wiki+example.hello+7@example.com\r\nSubject: Real mailbox\r\nMessage-ID: <real-" +
		strconv.FormatInt(int64(os.Getpid()), 10) + "@example.org>\r\n\r\nHello from a real server\r\n"
	if err := smtp.SendMail(net.JoinHostPort(parts[0], parts[2]), nil, "ada@example.org", []string{"wiki@example.com"}, []byte(msg)); err != nil {
		t.Fatal(err)
	}
	s := &Service{}
	box := config.Mailbox{IMAPHost: parts[0], IMAPPort: imapPort, Security: "none", Username: "wiki", Password: "secret"}
	ctx := context.Background()
	// the handling fails: nothing is marked read
	failed := 0
	if _, err := s.ReadMailbox(ctx, box, func([]byte) error { failed++; return os.ErrDeadlineExceeded }); err == nil || failed != 1 {
		t.Fatalf("a failed handling: %v after %d mails", err, failed)
	}
	var got []*Inbound
	n, err := s.ReadMailbox(ctx, box, func(raw []byte) error {
		in, err := ParseInbound(raw, "wiki@example.com", "")
		if err != nil {
			return err
		}
		got = append(got, in)
		return nil
	})
	if err != nil || n == 0 {
		t.Fatalf("read %d mails: %v", n, err)
	}
	found := false
	for _, in := range got {
		if in.Subject == "Real mailbox" && len(in.Subs) == 1 && in.Subs[0] == "example.hello+7" && strings.Contains(in.Text, "Hello from a real server") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the mail was not read: %+v", got)
	}
	// marked read: the next run gets nothing more
	if n, err := s.ReadMailbox(ctx, box, func([]byte) error { return nil }); err != nil || n != 0 {
		t.Fatalf("read again: %d %v", n, err)
	}
}
