package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/mail/imaptest"
)

// TestSDKInboundMail: e-mail to an SDK plugin (the example's address
// example.hello+{page}), read from the wiki's mailbox via IMAP. Only an
// approved address reaches the plugin; a sender is a person only with
// dmarc=pass from the own mail server and a confirmed address; an answer
// goes only to a checked sender and never to an automatic mail; a copy of
// the same mail is taken once; a failing plugin gets the mail again and,
// after the last attempt, it is kept for the administration. A mail is
// marked read only after the wiki stored its decision.
func TestSDKInboundMail(t *testing.T) {
	ctx := context.Background()
	program := filepath.Join(t.TempDir(), "hello")
	build := exec.Command("go", "build", "-o", program, "./examples/hello")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	box := imaptest.New(t)
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"mail.inbound"}}}
		c.Mail.Inbound = config.Inbound{Address: "wiki@example.com", AuthServID: "mx.example.com",
			Mailbox: config.Mailbox{IMAPHost: "127.0.0.1", IMAPPort: box.Port(), Security: "none", Username: imaptest.Username, Password: imaptest.Password}}
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits["core.plugins.sdk_mail_in_attempts"] = 2
		c.Limits["core.plugins.sdk_mail_in_kb"] = 16
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ada", "password": "Ada-Passw0rd!xy", "display_name": "Ada", "email": "ada@example.org"}, nil, 201)
	var adaID int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username='ada'`).Scan(&adaID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE user_emails SET verified=true WHERE user_id=$1`, adaID); err != nil {
		t.Fatal(err)
	}
	const results = "Authentication-Results: mx.example.com; spf=pass smtp.mailfrom=example.org; dmarc=pass header.from=example.org\n"
	mailTo := func(to, id, subject, extra string) string {
		return extra + fmt.Sprintf("From: Ada <ada@example.org>\nTo: %s\nSubject: %s\nMessage-ID: <%s@example.org>\nContent-Type: text/plain\n\nHello wiki\n", to, subject, id)
	}
	run := func() {
		t.Helper()
		for _, job := range []string{"plugin.mail.fetch", "plugin.mail.deliver"} {
			if err := e.app.Workers.RunOnce(ctx, job); err != nil {
				t.Fatalf("%s: %v", job, err)
			}
		}
	}
	type entry struct {
		ID          int64  `json:"id"`
		Recipient   string `json:"recipient"`
		FromAddress string `json:"from_address"`
		Checked     bool   `json:"checked"`
		Person      bool   `json:"person"`
		Auto        bool   `json:"auto"`
		Status      string `json:"status"`
		Reason      string `json:"reason"`
		Attempts    int    `json:"attempts"`
		Replied     bool   `json:"replied"`
	}
	list := func() map[string]entry {
		t.Helper()
		var out struct {
			Mails []entry `json:"mails"`
		}
		admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/mail", nil, &out, 200)
		m := map[string]entry{}
		for _, x := range out.Mails {
			m[x.Recipient+" "+x.FromAddress+" "+fmt.Sprint(x.ID)] = x
		}
		return m
	}
	find := func(recipient string) []entry {
		var out []entry
		for _, x := range list() {
			if x.Recipient == recipient {
				out = append(out, x)
			}
		}
		return out
	}

	// not approved yet: refused, the content is not kept
	box.Add(results + mailTo("wiki+example.hello+1@example.com", "a1", "Early", ""))
	run()
	if got := find("example.hello+1"); len(got) != 1 || got[0].Status != "refused" || got[0].Reason != "the address is not approved" {
		t.Fatalf("not approved: %+v", got)
	}
	if box.Unread() != 0 {
		t.Fatal("a mail with a stored decision stays unread")
	}
	// only declared addresses can be approved
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/options", map[string]any{"mail_addresses": []string{"example.hello+{other}"}}, nil, 400)
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/options", map[string]any{"mail_addresses": []string{"example.hello+{page}"}}, nil, 200)

	// a checked sender: named as the person, answered once
	box.Add(results + mailTo("wiki+example.hello+42@example.com", "b1", "Hi page", ""))
	// a copy of the same mail (to another address of the mailbox too)
	box.Add(results + mailTo("wiki+example.hello+42@example.com, wiki@example.com", "b1", "Hi page", ""))
	// no Authentication-Results of the own server: no person, no answer
	box.Add(mailTo("wiki+example.hello+43@example.com", "c1", "Unchecked", "Authentication-Results: mx.evil.example; dmarc=pass header.from=example.org\n"))
	// an automatic mail: delivered, never answered
	box.Add(results + mailTo("wiki+example.hello+44@example.com", "d1", "Out of office", "Auto-Submitted: auto-replied\n"))
	// too large (core limit 16 KiB)
	box.Add(results + mailTo("wiki+example.hello+45@example.com", "e1", "Large", "X-Pad: "+strings.Repeat("x", 20000)+"\n"))
	// an address of no plugin: read and left alone
	box.Add(results + mailTo("wiki+other.plugin+1@example.com", "f1", "Elsewhere", ""))
	// a placeholder that is not a valid value: no plugin address
	box.Add(results + mailTo("wiki+example.hello+a.b@example.com", "g1", "Bad value", ""))
	run()
	if box.Unread() != 0 {
		t.Fatalf("%d mails left unread", box.Unread())
	}
	ok := find("example.hello+42")
	if len(ok) != 1 || ok[0].Status != "delivered" || !ok[0].Person || !ok[0].Checked || !ok[0].Replied {
		t.Fatalf("checked sender: %+v", ok)
	}
	if got := find("example.hello+43"); len(got) != 1 || got[0].Status != "delivered" || got[0].Person || got[0].Checked || got[0].Replied {
		t.Fatalf("unchecked sender: %+v", got)
	}
	if got := find("example.hello+44"); len(got) != 1 || got[0].Status != "delivered" || !got[0].Auto || got[0].Replied {
		t.Fatalf("automatic mail: %+v", got)
	}
	if got := find("example.hello+45"); len(got) != 1 || got[0].Status != "refused" || !strings.Contains(got[0].Reason, "larger") {
		t.Fatalf("large mail: %+v", got)
	}
	if got := find("other.plugin+1"); len(got) != 0 {
		t.Fatalf("mail to no plugin listed: %+v", got)
	}
	var stats struct {
		Mails    int64  `json:"mails"`
		LastMail string `json:"last_mail"`
	}
	admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &stats, 200)
	if stats.Mails != 3 || !strings.Contains(stats.LastMail, "example.hello+44@example.com") {
		t.Fatalf("the plugin got %d mails, last %q", stats.Mails, stats.LastMail)
	}
	// the answer: to the checked sender only, automatic, answering the mail
	var replies int
	var inReplyTo string
	var auto bool
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*), max(in_reply_to), bool_and(auto_reply) FROM mail_outbox WHERE source = 'example.hello'`).Scan(&replies, &inReplyTo, &auto); err != nil {
		t.Fatal(err)
	}
	if replies != 1 || inReplyTo != "<b1@example.org>" || !auto {
		t.Fatalf("answers: %d %q %v", replies, inReplyTo, auto)
	}
	// the content goes once the plugin took the mail
	var kept int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM sdk_inbound_mail WHERE payload IS NOT NULL`).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("content kept: %d %v", kept, err)
	}

	// the plugin fails: tried again, then failed and kept
	box.Add(results + mailTo("wiki+example.hello+46@example.com", "h1", "[retry] later", ""))
	run()
	if got := find("example.hello+46"); len(got) != 1 || got[0].Status != "queued" || got[0].Attempts != 1 {
		t.Fatalf("first attempt: %+v", got)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE sdk_inbound_mail SET next_at = now() WHERE status = 'queued'`); err != nil {
		t.Fatal(err)
	}
	run()
	failed := find("example.hello+46")
	if len(failed) != 1 || failed[0].Status != "failed" || failed[0].Attempts != 2 {
		t.Fatalf("last attempt: %+v", failed)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM sdk_inbound_mail WHERE status = 'failed' AND payload IS NOT NULL`).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("a failed mail keeps its content: %d %v", kept, err)
	}
	path := fmt.Sprintf("/api/v1/admin/plugins/sdk/example.hello/mail/%d", failed[0].ID)
	admin.must("POST", path+"/retry", map[string]any{}, nil, 204)
	if got := find("example.hello+46"); got[0].Status != "queued" || got[0].Attempts != 0 {
		t.Fatalf("retried: %+v", got)
	}
	// only failed mails can be retried or discarded
	admin.must("DELETE", path, nil, nil, 404)
	admin.must("POST", fmt.Sprintf("/api/v1/admin/plugins/sdk/example.hello/mail/%d/retry", ok[0].ID), map[string]any{}, nil, 404)
	run()
	if _, err := e.app.DB.Exec(ctx, `UPDATE sdk_inbound_mail SET next_at = now() WHERE status = 'queued'`); err != nil {
		t.Fatal(err)
	}
	run()
	admin.must("DELETE", path, nil, nil, 204)
	if got := find("example.hello+46"); len(got) != 0 {
		t.Fatalf("discarded mail still listed: %+v", got)
	}
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('plugin.mail.received', 'plugin.mail.delivered', 'plugin.mail.failed', 'plugin.mail.retry', 'plugin.mail.discard')`).Scan(&audited); err != nil || audited < 10 {
		t.Fatalf("audit entries: %d %v", audited, err)
	}
	// acting for the sender: only when the person allows it, or the
	// administration trusts the plugin and the person did not say no
	ada := e.client()
	ada.login("ada", "Ada-Passw0rd!xy")
	type acting struct {
		Plugin    string   `json:"plugin"`
		Way       string   `json:"way"`
		Addresses []string `json:"addresses"`
		Act       bool     `json:"act"`
		Trusted   bool     `json:"trusted"`
	}
	var mine struct {
		Plugins []acting `json:"plugins"`
	}
	ada.must("GET", "/api/v1/me/acting", nil, &mine, 200)
	// the example plugin can also be reached in a chat: here only e-mail
	mine.Plugins = slices.DeleteFunc(mine.Plugins, func(p acting) bool { return p.Way != "mail" })
	if len(mine.Plugins) != 1 || mine.Plugins[0].Plugin != "example.hello" || mine.Plugins[0].Way != "mail" || mine.Plugins[0].Act || len(mine.Plugins[0].Addresses) != 1 ||
		mine.Plugins[0].Addresses[0] != "wiki+example.hello+{page}@example.com" {
		t.Fatalf("my plugins for e-mail: %+v", mine.Plugins)
	}
	ada.must("PUT", "/api/v1/me/acting/example.none/mail", map[string]any{"act": true}, nil, 404)
	last := func() string {
		t.Helper()
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &stats, 200)
		return stats.LastMail
	}
	send := func(id, extra string) string {
		t.Helper()
		box.Add(extra + mailTo("wiki+example.hello+50@example.com", id, "Act "+id, ""))
		run()
		return last()
	}
	if got := send("act1", results); strings.Contains(got, "acting for") {
		t.Fatalf("acting without being allowed: %q", got)
	}
	ada.must("PUT", "/api/v1/me/acting/example.hello/mail", map[string]any{"act": true}, nil, 204)
	if got := send("act2", results); !strings.Contains(got, "acting for ada") {
		t.Fatalf("allowed by the person: %q", got)
	}
	// an unchecked sender is never acted for
	if got := send("act3", ""); strings.Contains(got, "acting for") {
		t.Fatalf("acting for an unchecked sender: %q", got)
	}
	// trust of the administration: on for those who did not choose
	ada.must("PUT", "/api/v1/me/acting/example.hello/mail", map[string]any{"act": false}, nil, 204)
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/options", map[string]any{"mail_addresses": []string{"example.hello+{page}"}, "mail_trust": true}, nil, 200)
	if got := send("act4", results); strings.Contains(got, "acting for") {
		t.Fatalf("trust overrides the person's no: %q", got)
	}
	if _, err := e.app.DB.Exec(ctx, `DELETE FROM sdk_act_choices WHERE user_id = $1`, adaID); err != nil {
		t.Fatal(err)
	}
	if got := send("act5", results); !strings.Contains(got, "acting for ada") {
		t.Fatalf("trusted, the person did not choose: %q", got)
	}
	// a disabled account is never acted for
	if _, err := e.app.DB.Exec(ctx, `UPDATE users SET disabled = true WHERE id = $1`, adaID); err != nil {
		t.Fatal(err)
	}
	if got := send("act6", results); strings.Contains(got, "acting for") || strings.Contains(got, "person") {
		t.Fatalf("acting for a disabled account: %q", got)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'plugin.act'`).Scan(&audited); err != nil || audited != 2 {
		t.Fatalf("choices audited: %d %v", audited, err)
	}

	// others than administrators see nothing
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "olli", "password": "Olli-Passw0rd!xy", "display_name": "Olli"}, nil, 201)
	olli := e.client()
	olli.login("olli", "Olli-Passw0rd!xy")
	olli.must("GET", "/api/v1/admin/plugins/sdk/example.hello/mail", nil, nil, 403)
}
