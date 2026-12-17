package mail

import (
	"context"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// maxMailsPerRun bounds how many mails one reading of a mailbox handles;
// the rest waits for the next run.
const maxMailsPerRun = 500

// ReadMailbox reads the unread mails of a mailbox via IMAP and hands each
// to handle. Only when handle returns nil is the mail marked read (or
// deleted, box.Delete): a mail whose handling failed stays unread and is
// read again next time, so nothing is lost. Reading stops at the first
// error. It returns the number of mails handled; without a host it does
// nothing.
func (s *Service) ReadMailbox(ctx context.Context, box config.Mailbox, handle func(raw []byte) error) (int, error) {
	if box.IMAPHost == "" {
		return 0, nil
	}
	c, err := dialIMAP(ctx, s.Trust, box.IMAPHost, box.IMAPPort, box.Security, box.CA, box.SkipVerify, 20*time.Second)
	if err != nil {
		return 0, err
	}
	defer c.logout()
	if err := c.login(box.Username, box.Password); err != nil {
		return 0, err
	}
	folder := box.Folder
	if folder == "" {
		folder = "INBOX"
	}
	if err := c.selectFolder(folder); err != nil {
		return 0, err
	}
	uids, err := c.unseen()
	if err != nil {
		return 0, err
	}
	n := 0
	defer func() {
		if box.Delete && n > 0 {
			_ = c.expunge()
		}
	}()
	for i, uid := range uids {
		if i >= maxMailsPerRun || ctx.Err() != nil {
			break
		}
		raw, err := c.fetch(uid)
		if err != nil {
			return n, err
		}
		if err := handle(raw); err != nil {
			return n, err
		}
		if err := c.markSeen(uid, box.Delete); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
