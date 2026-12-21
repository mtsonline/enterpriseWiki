package server_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/mail"
)

// TestSDKMailSigner: with the confirmed grant mail.sign the example plugin
// can be chosen as the signer of outgoing e-mail (only with a fresh
// sign-in). Its signature is checked by the wiki and sent as
// multipart/signed. A signature with the certificate of another address,
// "retry" and a plugin that does not answer keep the message in the
// outbox, never unsigned; without a certificate the message is held, or
// sent unsigned when the administration chose so. Without the grant the
// plugin cannot be chosen.
func TestSDKMailSigner(t *testing.T) {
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
	ctx := context.Background()

	t.Run("nogrant", func(t *testing.T) {
		e := setupWith(t, func(c *config.Config) {
			c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
		})
		t.Cleanup(e.app.Instance.SDK.Stop)
		admin := e.client()
		admin.login("admin", adminPW)
		var v struct {
			Plugins []string `json:"plugins"`
		}
		admin.must("GET", "/api/v1/admin/mail/signer", nil, &v, 200)
		if len(v.Plugins) != 0 {
			t.Fatalf("a signer without the grant: %v", v.Plugins)
		}
		admin.must("PUT", "/api/v1/admin/mail/signer", map[string]any{"plugin": "example.hello"}, nil, 400)
	})

	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"mail.sign"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"mail": map[string]any{"from": "wiki@example.com", "allowed_from": []string{"*@example.com"}}}, nil, 200)
	c := &capture{}
	e.app.Mail.SetTransport(c)

	var v struct {
		Plugin       string   `json:"plugin"`
		SendUnsigned bool     `json:"send_unsigned"`
		Plugins      []string `json:"plugins"`
		Available    bool     `json:"available"`
	}
	admin.must("GET", "/api/v1/admin/mail/signer", nil, &v, 200)
	if v.Plugin != "" || len(v.Plugins) != 1 || v.Plugins[0] != "example.hello" || !v.Available {
		t.Fatalf("signers: %+v", v)
	}
	// a person who is not an administrator cannot choose
	const pw = "Passw0rd!Passw0rd"
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "mo", "password": pw, "display_name": "Mo", "email": "mo@example.com"}, nil, 201)
	mo := e.client()
	mo.login("mo", pw)
	mo.must("PUT", "/api/v1/admin/mail/signer", map[string]any{"plugin": "example.hello"}, nil, 403)
	admin.must("PUT", "/api/v1/admin/mail/signer", map[string]any{"plugin": "example.hello"}, &v, 200)
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'mail.signer' AND after->>'plugin' = 'example.hello'`).Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("choice in the audit log: %d %v", audited, err)
	}

	send := func(from, to string) int64 {
		t.Helper()
		id, err := e.app.Mail.Enqueue(ctx, e.app.DB, mail.Message{From: from, To: []string{to}, Subject: "Signed by a plugin", Text: "Hello\n\nä ö ü"})
		if err != nil {
			t.Fatal(err)
		}
		e.flushMail(t)
		return id
	}
	sent := func(to string) bool {
		t.Helper()
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, m := range c.msgs {
			for _, r := range m.Recipients {
				if r == to {
					return true
				}
			}
		}
		return false
	}

	// signed by the plugin, checked by the wiki
	send("wiki@example.com", "reader@example.org")
	if got := signerEmails(t, c.lastTo(t, "reader@example.org")); len(got) != 1 || got[0] != "wiki@example.com" {
		t.Fatalf("signed by %v", got)
	}
	// the certificate of another address: refused, held, in the audit log
	send("forged@example.com", "forged@example.org")
	if sent("forged@example.org") {
		t.Fatal("a message with a forged signature was sent")
	}
	var refused int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'mail.signature_refused'`).Scan(&refused); err != nil || refused != 1 {
		t.Fatalf("refused signature in the audit log: %d %v", refused, err)
	}
	// the plugin cannot sign now: held
	send("retry@example.com", "retry@example.org")
	if sent("retry@example.org") {
		t.Fatal("sent although the plugin could not sign")
	}
	// no certificate: held by default, sent unsigned when chosen
	send("nocert@example.com", "nocert@example.org")
	if sent("nocert@example.org") {
		t.Fatal("sent unsigned without the choice")
	}
	admin.must("PUT", "/api/v1/admin/mail/signer", map[string]any{"plugin": "example.hello", "send_unsigned": true}, nil, 200)
	send("nocert@example.com", "nocert2@example.org")
	if msg := c.lastTo(t, "nocert2@example.org"); signerEmails(t, msg) != nil {
		t.Fatal("signed without a certificate")
	}
	var held int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM mail_recipients WHERE status = 'pending' AND addr IN ('forged@example.org', 'retry@example.org', 'nocert@example.org')`).Scan(&held); err != nil || held != 3 {
		t.Fatalf("held messages: %d %v", held, err)
	}

	// the plugin is off: held, never unsigned; the view says so
	e.app.Instance.SDK.Stop()
	send("wiki@example.com", "while-off@example.org")
	if sent("while-off@example.org") {
		t.Fatal("sent unsigned while the signer was off")
	}
	// a chosen plugin that is gone (e.g. uninstalled): held, and the view says so
	if err := e.app.Instance.Config.Base().Update(func(c *config.Config) error {
		c.Plugins.MailSigner = config.MailSignerChoice{Plugin: "example.gone"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", "/api/v1/admin/mail/signer", nil, &v, 200)
	if v.Available || v.Plugin != "example.gone" {
		t.Fatalf("a signer that is gone counts as available: %+v", v)
	}
	send("wiki@example.com", "gone@example.org")
	if sent("gone@example.org") {
		t.Fatal("sent unsigned while the chosen signer is gone")
	}
	// back to the S/MIME plugin of the wiki: unsigned without its certificate
	admin.must("PUT", "/api/v1/admin/mail/signer", map[string]any{"plugin": ""}, nil, 200)
	send("wiki@example.com", "back@example.org")
	if signerEmails(t, c.lastTo(t, "back@example.org")) != nil {
		t.Fatal("signed after the choice was removed")
	}
}
