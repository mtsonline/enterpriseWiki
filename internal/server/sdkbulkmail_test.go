package server_test

import (
	"context"
	"net/http"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// TestSDKBulkMail: list mail of an SDK plugin (the example notes) through
// ewiki_outbox.bulk_mail: refused until the administrator allows it; then
// one message per subscriber with the address to leave in the text;
// leaving takes one POST without a session or CSRF header (as mail
// programs send it), only with the wiki's mark; GET changes nothing; the
// wiki keeps who left and sends them nothing more, and tells the plugin.
func TestSDKBulkMail(t *testing.T) {
	program := filepath.Join(t.TempDir(), "notes")
	build := exec.Command("go", "build", "-o", program, "./examples/notes")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/notes/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest,
			Grants: []string{"audit.write", "notify.send", "mail.send", "content.read", "users.read", "emails.read"}}}
	})
	t.Cleanup(func() {
		e.app.Instance.SDK.Stop()
		if err := db.ResetForTests(context.Background(), e.app.Instance.Shared); err != nil {
			t.Error(err)
		}
	})
	c := &capture{}
	e.app.Mail.SetTransport(c)
	admin := e.client()
	admin.login("admin", adminPW)
	var sub struct {
		ID int64 `json:"id"`
	}
	ids := map[string]int64{}
	for _, a := range []string{"ann@example.com", "ben@example.com"} {
		admin.must("POST", "/api/v1/x/example.notes/subscribers", map[string]string{"address": a}, &sub, 201)
		ids[a] = sub.ID
	}
	// not allowed yet: the outbox refuses
	admin.must("POST", "/api/v1/x/example.notes/circular", map[string]string{"text": "First"}, nil, 403)
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.notes/options", map[string]bool{"mail_bulk": true}, nil, 200)
	var sent struct {
		Sent int `json:"sent"`
	}
	admin.must("POST", "/api/v1/x/example.notes/circular", map[string]string{"text": "First"}, &sent, 200)
	if sent.Sent != 2 {
		t.Fatalf("sent %d", sent.Sent)
	}
	link := regexp.MustCompile(`/api/v1/mail/unsubscribe/example\.notes/(\d+)/[0-9a-f]{32}`)
	var leave string
	waitFor(t, "the circular", func() bool {
		e.flushMail(t)
		return c.find("ann@example.com", "First") && c.find("ben@example.com", "First")
	})
	m := link.FindStringSubmatch(decodeQP(string(c.lastTo(t, "ann@example.com"))))
	if m == nil || m[1] != itoa(ids["ann@example.com"]) {
		t.Fatalf("no address to leave for ann: %v", m)
	}
	leave = m[0]
	// the outbox never shows the mark, and drops it once delivered
	var list []struct {
		ID int64 `json:"id"`
	}
	admin.must("GET", "/api/v1/admin/mail/outbox?q=ann%40example.com", nil, &list, 200)
	if len(list) == 0 {
		t.Fatal("the circular is not in the outbox")
	}
	var shown struct {
		Body string `json:"body"`
	}
	admin.must("GET", "/api/v1/admin/mail/outbox/"+itoa(list[0].ID), nil, &shown, 200)
	if strings.Contains(shown.Body, leave) || !strings.Contains(shown.Body, "/[hidden]") {
		t.Fatalf("the outbox shows the mark: %s", shown.Body)
	}
	var kept int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM mail_outbox WHERE body_text LIKE '%' || $1 || '%' OR body_html LIKE '%' || $1 || '%'`,
		leave[len(leave)-32:]).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("the mark is kept after delivery: %d %v", kept, err)
	}
	if strings.Contains(string(c.lastTo(t, "ann@example.com")), "ben@example.com") {
		t.Fatal("a subscriber sees another")
	}

	// the address: GET tells, changes nothing; a browser goes to the page
	guest := e.client()
	var state struct {
		Left bool `json:"left"`
	}
	guest.must("GET", leave, nil, &state, 200)
	if state.Left {
		t.Fatal("left before leaving")
	}
	req, _ := http.NewRequest("GET", e.srv.URL+leave, nil)
	req.Header.Set("Accept", "text/html")
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noFollow.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/app/unsubscribe/example.notes/") {
		t.Fatalf("a browser: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	// a wrong mark, another subscription, a plugin that is not there
	wrong := strings.TrimSuffix(leave, leave[len(leave)-4:]) + "0000"
	other := strings.Replace(leave, "/"+itoa(ids["ann@example.com"])+"/", "/"+itoa(ids["ben@example.com"])+"/", 1)
	for _, p := range []string{wrong, other, strings.Replace(leave, "example.notes", "example.other", 1)} {
		guest.must("POST", p, nil, nil, 404)
	}
	// one click as a mail program sends it: no session, no CSRF header
	oneClick := func() int {
		req, _ := http.NewRequest("POST", e.srv.URL+leave, strings.NewReader("List-Unsubscribe=One-Click"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	if code := oneClick(); code != 200 {
		t.Fatalf("one click: %d", code)
	}
	if code := oneClick(); code != 200 { // twice is harmless
		t.Fatalf("one click again: %d", code)
	}
	guest.must("GET", leave, nil, &state, 200)
	if !state.Left {
		t.Fatal("not recorded")
	}
	// the wiki skips who left, whatever the plugin sends: here the plugin
	// has not even heard of it yet, or has (event core.mail.unsubscribed)
	before := c.countTo("ann@example.com")
	admin.must("POST", "/api/v1/x/example.notes/circular", map[string]string{"text": "Second"}, nil, 200)
	waitFor(t, "the second circular", func() bool {
		e.flushMail(t)
		return c.find("ben@example.com", "Second")
	})
	if c.countTo("ann@example.com") != before {
		t.Fatal("list mail to someone who left")
	}
	// the plugin heard of it and no longer sends to ann
	waitFor(t, "the plugin to learn who left", func() bool {
		admin.must("POST", "/api/v1/x/example.notes/circular", map[string]string{"text": "Third"}, &sent, 200)
		return sent.Sent == 1
	})
}

// countTo is the number of captured messages to addr.
func (c *capture) countTo(addr string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, m := range c.msgs {
		for _, r := range m.Recipients {
			if r == addr {
				n++
			}
		}
	}
	return n
}
