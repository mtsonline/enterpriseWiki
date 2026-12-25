package server_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/mail"
)

// TestMailLimits: limits of sending hold e-mail back over the limit, never
// drop it; the administration is warned once per period; a limit per
// source counts only that source, one per sender each sender on its own;
// removing a limit lets the e-mail go. Only managers of e-mail on the main
// site, with a fresh sign-in.
func TestMailLimits(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	if err := e.app.Config.Update(func(c *config.Config) error {
		c.Mail.Transport = "smtp"
		c.Mail.From = "wiki@example.com"
		c.Mail.AllowedFrom = []string{"*@example.com"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c := &capture{}
	e.app.Mail.SetTransport(c)
	ctx := context.Background()
	send := func(source, from string, to ...string) int64 {
		t.Helper()
		id, err := e.app.Mail.Enqueue(ctx, e.app.DB, mail.Message{To: to, From: from, Subject: "limit " + source, Text: "x", Source: source})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	status := func(id int64) (string, string) {
		t.Helper()
		var st, why string
		if err := e.app.DB.QueryRow(ctx, `SELECT status, last_error FROM mail_outbox WHERE id=$1`, id).Scan(&st, &why); err != nil {
			t.Fatal(err)
		}
		return st, why
	}
	notices := func(kind string) int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action=$1`, kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// checked like every input
	for _, bad := range []map[string]any{
		{"scope": "all", "key": "x", "max": 10, "period_seconds": 60},
		{"scope": "sender", "key": "not an address", "max": 10, "period_seconds": 60},
		{"scope": "source", "max": 0, "period_seconds": 60},
		{"scope": "all", "max": 10, "warn_at": 10, "period_seconds": 60},
		{"scope": "all", "max": 10, "period_seconds": 30},
		{"scope": "everything", "max": 10, "period_seconds": 60},
	} {
		admin.must("POST", "/api/v1/admin/mail/limits", bad, nil, 400)
	}
	var lim struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/mail/limits", map[string]any{"scope": "source", "key": "limit.test", "max": 3, "warn_at": 2, "period_seconds": 3600}, &lim, 201)

	// within the limit: sent; the warning comes once
	a := send("limit.test", "", "a@example.com")
	b := send("limit.test", "", "b@example.com")
	e.flushMail(t)
	if st, _ := status(a); st != "sent" {
		t.Fatalf("first message: %s", st)
	}
	if st, _ := status(b); st != "sent" {
		t.Fatalf("second message: %s", st)
	}
	if n := notices("mail.limit.warning"); n != 1 {
		t.Fatalf("warnings: %d", n)
	}
	// two more recipients would pass the limit: held back, not dropped;
	// another source goes on
	held := send("limit.test", "", "c@example.com", "d@example.com")
	other := send("other.source", "", "e@example.com")
	e.flushMail(t)
	if st, why := status(held); st != "queued" || !strings.Contains(why, fmt.Sprintf("limit %d", lim.ID)) || c.find("c@example.com", "") {
		t.Fatalf("over the limit: %s %q", st, why)
	}
	if st, _ := status(other); st != "sent" {
		t.Fatalf("another source: %s", st)
	}
	if n := notices("mail.limit.reached"); n != 1 {
		t.Fatalf("reached: %d", n)
	}
	// still held at the next check, and told only once per period
	if _, err := e.app.DB.Exec(ctx, `UPDATE mail_outbox SET next_attempt_at = now() WHERE id=$1`, held); err != nil {
		t.Fatal(err)
	}
	e.flushMail(t)
	if st, _ := status(held); st != "queued" || notices("mail.limit.reached") != 1 {
		t.Fatalf("held again: %s, told %d times", st, notices("mail.limit.reached"))
	}
	// the list shows the current period
	var list []mail.Limit
	admin.must("GET", "/api/v1/admin/mail/limits", nil, &list, 200)
	if len(list) != 1 || len(list[0].Usage) != 1 || list[0].Usage[0].Count != 2 || list[0].Usage[0].Key != "limit.test" {
		t.Fatalf("list: %+v", list)
	}
	// raised: it goes at its next check
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/mail/limits/%d", lim.ID), map[string]any{"scope": "source", "key": "limit.test", "max": 10, "period_seconds": 3600}, nil, 200)
	if _, err := e.app.DB.Exec(ctx, `UPDATE mail_outbox SET next_attempt_at = now() WHERE id=$1`, held); err != nil {
		t.Fatal(err)
	}
	e.flushMail(t)
	if st, _ := status(held); st != "sent" || !c.find("c@example.com", "") {
		t.Fatalf("after raising the limit: %s", st)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/mail/limits/%d", lim.ID), nil, nil, 204)

	// each sender on its own: one recipient per sender and minute
	admin.must("POST", "/api/v1/admin/mail/limits", map[string]any{"scope": "sender", "max": 1, "period_seconds": 60}, &lim, 201)
	x1 := send("s", "one@example.com", "f@example.com")
	y1 := send("s", "two@example.com", "g@example.com")
	x2 := send("s", "one@example.com", "h@example.com")
	e.flushMail(t)
	if s1, _ := status(x1); s1 != "sent" {
		t.Fatalf("first of one@: %s", s1)
	}
	if s2, _ := status(y1); s2 != "sent" {
		t.Fatalf("first of two@: %s", s2)
	}
	if s3, _ := status(x2); s3 != "queued" {
		t.Fatalf("second of one@: %s", s3)
	}
	// a message with more recipients than a limit ever allows waits, named
	big := send("s", "three@example.com", "i@example.com", "j@example.com")
	e.flushMail(t)
	if st, why := status(big); st != "queued" || !strings.Contains(why, "more than limit") {
		t.Fatalf("too many recipients: %s %q", st, why)
	}
	// removed: what waited goes at its next check
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/mail/limits/%d", lim.ID), nil, nil, 204)
	if _, err := e.app.DB.Exec(ctx, `UPDATE mail_outbox SET next_attempt_at = now() WHERE id IN ($1, $2)`, x2, big); err != nil {
		t.Fatal(err)
	}
	e.flushMail(t)
	if s1, _ := status(x2); s1 != "sent" {
		t.Fatalf("after removing: %s", s1)
	}
	if s2, _ := status(big); s2 != "sent" {
		t.Fatalf("after removing: %s", s2)
	}

	// only managers of e-mail
	member := csUser(t, e, admin, "limitreader", "core.users.list_all")
	member.must("GET", "/api/v1/admin/mail/limits", nil, nil, 403)
	member.must("POST", "/api/v1/admin/mail/limits", map[string]any{"scope": "all", "max": 1, "period_seconds": 60}, nil, 403)
	manager := csUser(t, e, admin, "limitmanager", "core.mail.manage")
	manager.must("POST", "/api/v1/admin/mail/limits", map[string]any{"scope": "all", "max": 1000, "period_seconds": 60}, &lim, 201)
	manager.must("DELETE", fmt.Sprintf("/api/v1/admin/mail/limits/%d", lim.ID), nil, nil, 204)
}

// TestMailLimitsConcurrent: workers that reserve at the same time never pass
// a limit together.
func TestMailLimitsConcurrent(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	if err := e.app.Config.Update(func(c *config.Config) error { c.Mail.Transport = "smtp"; c.Mail.Concurrency = 8; return nil }); err != nil {
		t.Fatal(err)
	}
	c := &capture{}
	e.app.Mail.SetTransport(c)
	admin.must("POST", "/api/v1/admin/mail/limits", map[string]any{"scope": "all", "max": 7, "period_seconds": 3600}, nil, 201)
	ctx := context.Background()
	for i := range 40 {
		if _, err := e.app.Mail.Enqueue(ctx, e.app.DB, mail.Message{To: []string{fmt.Sprintf("r%d@example.com", i)}, Subject: "many", Text: "x", Source: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { _, _ = e.app.Mail.Process(ctx) })
	}
	wg.Wait()
	if n := c.count(); n != 7 {
		t.Fatalf("sent %d, the limit is 7", n)
	}
	var queued int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM mail_outbox WHERE status='queued'`).Scan(&queued); err != nil || queued != 33 {
		t.Fatalf("waiting: %d %v", queued, err)
	}
}
