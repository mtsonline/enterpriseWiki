package mail

import (
	"context"
	"errors"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/mail/imaptest"
)

// TestReadMailbox: a mail is marked read only after its handling
// succeeded; a failed handling leaves it (and the ones after it) unread
// for the next run, so nothing is lost.
func TestReadMailbox(t *testing.T) {
	box := imaptest.New(t)
	for _, s := range []string{"one", "two", "three"} {
		box.Add("From: a@example.org\nTo: wiki+x@example.com\nSubject: " + s + "\n\nbody\n")
	}
	s := &Service{}
	cfg := config.Mailbox{IMAPHost: "127.0.0.1", IMAPPort: box.Port(), Security: "none", Username: imaptest.Username, Password: imaptest.Password}
	ctx := context.Background()
	calls := 0
	n, err := s.ReadMailbox(ctx, cfg, func([]byte) error {
		calls++
		if calls == 2 {
			return errors.New("the database is away")
		}
		return nil
	})
	if err == nil || n != 1 || box.Unread() != 2 {
		t.Fatalf("a failed handling: %d handled, %d unread, %v", n, box.Unread(), err)
	}
	if n, err := s.ReadMailbox(ctx, cfg, func([]byte) error { return nil }); err != nil || n != 2 || box.Unread() != 0 {
		t.Fatalf("the next run: %d handled, %d unread, %v", n, box.Unread(), err)
	}
	cfg.Password = "wrong"
	if _, err := s.ReadMailbox(ctx, cfg, func([]byte) error { return nil }); err == nil {
		t.Fatal("a wrong password is no error")
	}
}
