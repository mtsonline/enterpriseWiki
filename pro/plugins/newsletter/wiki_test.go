//go:build wiki

package main

// Tests against a real wiki with this plugin (tests/pro/wiki.sh): the host
// checks the permissions and bodies, the outbox carries mail and audit
// entries in the plugin's transactions, list mail needs the switch of the
// administration.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// wiki is a signed-in client of the wiki under test.
type wiki struct {
	t    *testing.T
	base string
	hc   *http.Client
}

func signIn(t *testing.T, user, password string) *wiki {
	t.Helper()
	base := os.Getenv("EWIKI_PRO_URL")
	if base == "" {
		t.Skip("EWIKI_PRO_URL is not set: run tests/pro/wiki.sh")
	}
	jar, _ := cookiejar.New(nil)
	w := &wiki{t: t, base: base, hc: &http.Client{Jar: jar, Timeout: 60 * time.Second}}
	w.must("POST", "/api/v1/auth/login", map[string]string{"username": user, "password": password}, nil, 200)
	return w
}

// do sends a request and returns the status and the body.
func (w *wiki) do(method, path string, in any) (int, []byte) {
	w.t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, w.base+path, body)
	req.Header.Set("X-Requested-With", "ewiki")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := w.hc.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

// must sends a request and fails unless the status is want.
func (w *wiki) must(method, path string, in, out any, want int) {
	w.t.Helper()
	st, b := w.do(method, path, in)
	if st != want {
		w.t.Fatalf("%s %s: %d %s, want %d", method, path, st, b, want)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			w.t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
}

const x = "/api/v1/x/pro.newsletter"

// TestNewsletterInWiki: a newsletter from its page to a sent issue.
func TestNewsletterInWiki(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	var cat, nl struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Newsletters " + fmt.Sprint(time.Now().UnixNano())}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Team news", "text": "What the team does."}, &nl, 201)
	var page struct {
		Type string `json:"type"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", nl.ID), nil, &page, 200)
	if page.Type != newsletterType {
		t.Fatalf("the page of the newsletter has the type %q", page.Type)
	}
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)

	// the permissions of a newsletter are checked on its page only: a
	// normal page is no newsletter
	var other struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "Not a newsletter",
		"body": map[string]string{"format": "markdown", "source": "x"}}, &other, 201)
	if st, _ := admin.do("GET", fmt.Sprintf("%s/newsletters/%d/contacts", x, other.ID), nil); st != 403 {
		t.Fatalf("contacts of a page that is no newsletter: %d", st)
	}

	// contacts: consent is required, addresses are checked, the same
	// address is the same contact
	if st, _ := admin.do("POST", nlPath+"/contacts", map[string]any{"address": "a@example.com"}); st != 400 {
		t.Fatalf("a contact without consent: %d", st)
	}
	if st, _ := admin.do("POST", nlPath+"/contacts", map[string]any{"address": "Eve <eve@example.com>", "consent": true}); st != 400 {
		t.Fatalf("an address with a name: %d", st)
	}
	var c1, c2 struct {
		ID    int64 `json:"id"`
		Added bool  `json:"added"`
	}
	admin.must("POST", nlPath+"/contacts", map[string]any{"address": "Reader@Example.com", "name": "Reader", "consent": true}, &c1, 201)
	admin.must("POST", nlPath+"/contacts", map[string]any{"address": "reader@example.com", "consent": true}, &c2, 200)
	if c2.ID != c1.ID || c2.Added {
		t.Fatalf("the same address twice: %+v %+v", c1, c2)
	}
	admin.must("POST", nlPath+"/contacts", map[string]any{"address": "second@example.com", "consent": true}, nil, 201)
	var list struct {
		Contacts []contact `json:"contacts"`
		Active   int       `json:"active"`
	}
	admin.must("GET", nlPath+"/contacts?q=reader", nil, &list, 200)
	if list.Active != 2 || len(list.Contacts) != 1 || list.Contacts[0].Address != "reader@example.com" {
		t.Fatalf("contacts: %+v", list)
	}

	// an issue: a draft that changes, a test to oneself
	var is struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", nlPath+"/issues", map[string]string{"subject": "First issue", "body": "Hello"}, &is, 201)
	isPath := fmt.Sprintf("%s/issues/%d", nlPath, is.ID)
	admin.must("PUT", isPath, map[string]string{"subject": "First issue", "body": "Hello again"}, nil, 204)
	admin.must("POST", isPath+"/test", nil, nil, 204)

	// list mail needs the switch of the administration: refused, nothing
	// sent, the draft stays
	if st, b := admin.do("POST", isPath+"/send", nil); st != 403 {
		t.Fatalf("sending without list mail allowed: %d %s", st, b)
	}
	admin.must("PUT", "/api/v1/admin/plugins/sdk/pro.newsletter/options", map[string]any{"mail_bulk": true}, nil, 200)
	var sent struct {
		Sent int `json:"sent"`
	}
	admin.must("POST", isPath+"/send", nil, &sent, 200)
	if sent.Sent != 2 {
		t.Fatalf("sent to %d contacts, want 2", sent.Sent)
	}
	// a sent issue stays as it was sent
	if st, _ := admin.do("PUT", isPath, map[string]string{"subject": "Changed", "body": "x"}); st != 409 {
		t.Fatalf("changing a sent issue: %d", st)
	}
	if st, _ := admin.do("POST", isPath+"/send", nil); st != 409 {
		t.Fatalf("sending a sent issue again: %d", st)
	}
	var issues struct {
		Issues []issue `json:"issues"`
	}
	admin.must("GET", nlPath+"/issues", nil, &issues, 200)
	if len(issues.Issues) != 1 || issues.Issues[0].State != "sent" || issues.Issues[0].Recipients != 2 {
		t.Fatalf("issues: %+v", issues)
	}
	// the wiki's outbox took the list mail: one message per contact
	var outbox []struct {
		Subject string   `json:"subject"`
		To      []string `json:"to"`
	}
	deadline := time.Now().Add(30 * time.Second)
	for n := 0; n < 2 && time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		admin.must("GET", "/api/v1/admin/mail/outbox?q=First%20issue", nil, &outbox, 200)
		n = 0
		for _, m := range outbox {
			if m.Subject == "First issue" {
				n++
			}
		}
	}
	got := 0
	for _, m := range outbox {
		if m.Subject == "First issue" && len(m.To) == 1 && strings.HasSuffix(m.To[0], "@example.com") {
			got++
		}
	}
	if got != 2 {
		t.Fatalf("list mail in the outbox: %+v", outbox)
	}

	// a contact leaves with one click on the address in its message, as a
	// mail program sends it: the wiki tells the plugin, the contact ends
	leave := leaveLink(t, "second@example.com")
	req, _ := http.NewRequest("POST", admin.base+leave, strings.NewReader("List-Unsubscribe=One-Click"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode >= 300 {
		t.Fatalf("leaving with one click: %d", res.StatusCode)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		admin.must("GET", nlPath+"/contacts", nil, &list, 200)
		if list.Active == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the contact did not leave: %+v", list)
		}
	}
	admin.must("GET", nlPath+"/contacts?q=second", nil, &list, 200)
	if len(list.Contacts) != 0 {
		t.Fatalf("the contact that left is still listed: %+v", list)
	}

	// removing a contact keeps only the hash of its address
	admin.must("DELETE", fmt.Sprintf("%s/contacts/%d", nlPath, c1.ID), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("%s/contacts/%d", nlPath, c1.ID), nil, nil, 404)
	admin.must("GET", nlPath+"/contacts", nil, &list, 200)
	if list.Active != 0 {
		t.Fatalf("after removing: %+v", list)
	}

	// a draft can be deleted, a sent issue not
	var draft struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", nlPath+"/issues", map[string]string{"subject": "Second", "body": "x"}, &draft, 201)
	admin.must("DELETE", fmt.Sprintf("%s/issues/%d", nlPath, draft.ID), nil, nil, 204)
	admin.must("DELETE", isPath, nil, nil, 409)
}

// leaveLink waits for a message to addr in the mail directory of the test
// wiki (EWIKI_PRO_MAIL_DIR) and returns the path of its address to leave
// the list.
func leaveLink(t *testing.T, addr string) string {
	t.Helper()
	dir := os.Getenv("EWIKI_PRO_MAIL_DIR")
	if dir == "" {
		t.Skip("EWIKI_PRO_MAIL_DIR is not set: run tests/pro/wiki.sh")
	}
	link := regexp.MustCompile(`/api/v1/mail/unsubscribe/pro\.newsletter/[0-9]+/[0-9a-f]{32}`)
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		files, _ := filepath.Glob(filepath.Join(dir, "*.eml"))
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil || !bytes.Contains(raw, []byte(addr)) {
				continue
			}
			text, _ := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(raw)))
			if m := link.Find(text); m != nil {
				return string(m)
			}
		}
	}
	t.Fatalf("no message with an address to leave for %s", addr)
	return ""
}
