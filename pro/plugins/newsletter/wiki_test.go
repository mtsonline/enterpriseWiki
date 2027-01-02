//go:build wiki

package main

// Tests against a real wiki with this plugin (tests/pro/wiki.sh): the host
// checks the permissions and bodies, the outbox carries mail and audit
// entries in the plugin's transactions, list mail needs the switch of the
// administration.

import (
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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

// upload puts a file into the media library of a category and returns its
// number.
func (w *wiki) upload(category int64, name string, data []byte) int64 {
	w.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	meta, _ := json.Marshal(map[string]any{"category_id": category, "title": name})
	_ = mw.WriteField("meta", string(meta))
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", w.base+"/api/v1/media", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Requested-With", "ewiki")
	res, err := w.hc.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var m struct {
		ID int64 `json:"id"`
	}
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 201 || json.Unmarshal(b, &m) != nil || m.ID <= 0 {
		w.t.Fatalf("upload %s: %d %s", name, res.StatusCode, b)
	}
	return m.ID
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
	return mailFind(t, addr, regexp.MustCompile(`/api/v1/mail/unsubscribe/pro\.newsletter/[0-9]+/[0-9a-f]{32}`))
}

// mailFind waits for a message to addr whose text matches link and
// returns the match.
func mailFind(t *testing.T, addr string, link *regexp.Regexp) string {
	t.Helper()
	dir := os.Getenv("EWIKI_PRO_MAIL_DIR")
	if dir == "" {
		t.Skip("EWIKI_PRO_MAIL_DIR is not set: run tests/pro/wiki.sh")
	}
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
	t.Fatalf("no message for %s with %s", addr, link)
	return ""
}

// TestNewsletterManageView: the page of a newsletter carries the block
// "Manage the newsletter"; its live view shows contacts and issues only
// to who has the permission on this newsletter, and its forms and buttons
// name the newsletter in their params, which the wiki fills into the path.
func TestNewsletterManageView(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	var cat, nl, reader struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Views " + stamp}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Club news", "text": "News of the club."}, &nl, 201)
	// the page shows the block (its HTML for everyone, the live view for
	// signed-in readers)
	var page struct {
		HTML string `json:"html"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", nl.ID), nil, &page, 200)
	if !strings.Contains(page.HTML, "pro.newsletter.manage") {
		t.Fatalf("the page has no block to manage the newsletter: %s", page.HTML)
	}
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)
	admin.must("POST", nlPath+"/contacts", map[string]any{"address": "member@example.com", "name": "Member", "consent": true}, nil, 201)
	var draft struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", nlPath+"/issues", map[string]string{"subject": "Spring", "body": "Hello"}, &draft, 201)

	type viewNode struct {
		Kind     string         `json:"kind"`
		Action   string         `json:"action"`
		Params   map[string]any `json:"params"`
		Children []viewNode     `json:"children"`
	}
	type view struct {
		Tree    viewNode `json:"tree"`
		Actions map[string]struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"actions"`
	}
	var walk func(n viewNode, out map[string]map[string]any)
	walk = func(n viewNode, out map[string]map[string]any) {
		if n.Action != "" {
			out[n.Action] = n.Params
		}
		for _, c := range n.Children {
			walk(c, out)
		}
	}
	viewPath := "/api/v1/plugins/views/pro.newsletter/manage?params=" + url.QueryEscape(fmt.Sprintf(`{"element":%d,"index":1}`, nl.ID))
	var v view
	admin.must("GET", viewPath, nil, &v, 200)
	named := map[string]map[string]any{}
	walk(v.Tree, named)
	id := fmt.Sprint(nl.ID)
	// "New issue" makes a page (pro.newsletter.issues.page); only a
	// newsletter of plain text offers a subject and a text (issues.add)
	for _, a := range []string{"pro.newsletter.contacts.add", "pro.newsletter.contacts.remove", "pro.newsletter.issues.page",
		"pro.newsletter.issues.update", "pro.newsletter.issues.test", "pro.newsletter.issues.remove", "pro.newsletter.issues.send",
		"pro.newsletter.issues.schedule"} {
		if named[a] == nil || named[a]["newsletter"] != id {
			t.Errorf("the view has no %s for the newsletter: %v", a, named[a])
		}
		if v.Actions[a].Path == "" {
			t.Errorf("the view does not tell how to call %s", a)
		}
	}
	if named["pro.newsletter.issues.update"]["issue"] != fmt.Sprint(draft.ID) {
		t.Errorf("the form of the draft names another issue: %v", named["pro.newsletter.issues.update"])
	}
	if named["pro.newsletter.issues.add"] != nil {
		t.Errorf("a newsletter of pages offers a text issue: %v", named["pro.newsletter.issues.add"])
	}
	admin.must("PUT", nlPath+"/settings", map[string]any{"text_only": true}, nil, 204)
	var tv view
	admin.must("GET", viewPath, nil, &tv, 200)
	textOnly := map[string]map[string]any{}
	walk(tv.Tree, textOnly)
	if textOnly["pro.newsletter.issues.add"]["newsletter"] != id || textOnly["pro.newsletter.issues.page"] != nil || tv.Actions["pro.newsletter.issues.add"].Path == "" {
		t.Errorf("a newsletter of plain text: %v", textOnly)
	}
	admin.must("PUT", nlPath+"/settings", map[string]any{"text_only": false}, nil, 204)
	// the form adds a contact through the path the wiki fills (as the
	// browser does, internal/uitree and web/src/core/actionpath.ts)
	admin.must("POST", "/api/v1/x/pro.newsletter/"+strings.Replace(v.Actions["pro.newsletter.contacts.add"].Path, "{newsletter}", id, 1),
		map[string]any{"address": "second@example.com", "consent": true}, nil, 201)

	// a reader of the page sees no contacts and no issues, and cannot
	// reach them through the actions either
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "reader" + stamp, "password": "Reader-Pw-123456789", "display_name": "Reader"}, &reader, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "user", "subject_id": reader.ID, "preset": "reader"}, nil, 201)
	r := signIn(t, "reader"+stamp, "Reader-Pw-123456789")
	var rv view
	r.must("GET", viewPath, nil, &rv, 200)
	seen := map[string]map[string]any{}
	walk(rv.Tree, seen)
	if len(seen) != 0 || len(rv.Actions) != 0 {
		t.Fatalf("a reader sees actions of the newsletter: %v %v", seen, rv.Actions)
	}
	if b, _ := json.Marshal(rv.Tree); strings.Contains(string(b), "member@example.com") || strings.Contains(string(b), "Spring") {
		t.Fatalf("a reader sees data of the newsletter: %s", b)
	}
	if st, _ := r.do("GET", nlPath+"/contacts", nil); st != 403 {
		t.Fatalf("a reader lists the contacts: %d", st)
	}
}

// guest is a client of the wiki under test that is not signed in.
func guest(t *testing.T) *wiki {
	t.Helper()
	base := os.Getenv("EWIKI_PRO_URL")
	if base == "" {
		t.Skip("EWIKI_PRO_URL is not set: run tests/pro/wiki.sh")
	}
	jar, _ := cookiejar.New(nil)
	return &wiki{t: t, base: base, hc: &http.Client{Jar: jar, Timeout: 60 * time.Second}}
}

// TestNewsletterSignUp: a guest signs up with the block of a page, gets
// an e-mail with a link and becomes a contact only with the button of the
// confirmation page (double opt-in). The answers do not tell whether an
// address is a contact already.
func TestNewsletterSignUp(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	var cat, nl, page struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Sign-up " + stamp}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Open news", "text": "For everyone."}, &nl, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "Join us " + stamp,
		"body": map[string]string{"format": "markdown", "source": fmt.Sprintf(`::pro.newsletter.signup{newsletter="%d" about="Monthly news of the club." consent_text="Yes, send me the club news." privacy="We keep only your address." privacy_url="/app/help"}`+"\n", nl.ID)}}, &page, 201)
	// the legal notes of this block, shown with the form
	var shown struct {
		HTML string `json:"html"`
	}
	guest(t).must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &shown, 200)
	for _, want := range []string{"Monthly news of the club.", ">Yes, send me the club news.", "We keep only your address.", `href="/app/help"`} {
		if !strings.Contains(shown.HTML, want) {
			t.Fatalf("the block lacks %q: %s", want, shown.HTML)
		}
	}
	// the footer of the newsletter ends the e-mail of a sign-up
	admin.must("PUT", fmt.Sprintf("%s/newsletters/%d/settings", x, nl.ID), map[string]string{"footer": "Example Club, 1 Example Street"}, nil, 204)
	// and a welcome e-mail goes to who confirms (the footer stays)
	admin.must("PUT", fmt.Sprintf("%s/newsletters/%d/settings", x, nl.ID), map[string]string{
		"welcome_subject": "Welcome, {{person.display_name}}", "welcome_body": "Welcome to the club, {{person.display_name}} ({{person.email}})."}, nil, 204)
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)
	g := guest(t)
	form := "/api/v1/plugins/forms/pro.newsletter/signup"
	addr := "guest-" + stamp + "@example.com"
	signUp := map[string]any{"element": page.ID, "index": 1, "lang": "en", "fields": map[string]any{"address": addr, "name": "Guest", "consent": true}}

	// without e-mail to other addresses the plugin cannot send the link:
	// the sign-up fails and nothing is kept
	if st, _ := g.do("POST", form, signUp); st < 400 {
		t.Fatalf("a sign-up without e-mail to other addresses: %d", st)
	}
	admin.must("PUT", "/api/v1/admin/plugins/sdk/pro.newsletter/options", map[string]any{"mail_external": true}, nil, 200)
	// consent is required
	if st, _ := g.do("POST", form, map[string]any{"element": page.ID, "index": 1, "fields": map[string]any{"address": addr}}); st != 400 {
		t.Fatalf("a sign-up without consent: %d", st)
	}
	var done struct {
		Message string `json:"message"`
	}
	g.must("POST", form, signUp, &done, 200)
	if !strings.Contains(done.Message, "confirm") {
		t.Fatalf("the answer: %q", done.Message)
	}
	var list struct {
		Contacts []struct {
			Address     string `json:"address"`
			Source      string `json:"source"`
			Consent     string `json:"consent"`
			ConfirmedAt string `json:"confirmed_at"`
		} `json:"contacts"`
		Active       int               `json:"active"`
		ConsentTexts map[string]string `json:"consent_texts"`
	}
	admin.must("GET", nlPath+"/contacts", nil, &list, 200)
	if list.Active != 0 {
		t.Fatalf("a sign-up is a contact before it is confirmed: %+v", list)
	}
	link := mailFind(t, addr, regexp.MustCompile(`/app/confirm/pro\.newsletter/signup\?token=[0-9a-f]{64}`))
	mailFind(t, addr, regexp.MustCompile(`Example Club, 1 Example Street`))
	token := link[strings.Index(link, "token=")+len("token="):]

	// the confirmation page: opening it changes nothing, the button does
	confirm := "/api/v1/plugins/confirm/pro.newsletter/signup"
	g.must("GET", confirm, nil, nil, 200)
	var res struct {
		Confirmed bool `json:"confirmed"`
	}
	g.must("POST", confirm, map[string]any{"token": token}, &res, 200)
	if !res.Confirmed {
		t.Fatal("the sign-up was not confirmed")
	}
	admin.must("GET", nlPath+"/contacts", nil, &list, 200)
	if list.Active != 1 || list.Contacts[0].Address != addr {
		t.Fatalf("the confirmed contact: %+v", list)
	}
	mailFind(t, addr, regexp.MustCompile(`Welcome to the club, Guest \(`+regexp.QuoteMeta(addr)+`\)\.`))
	// the proof: a sign-up, confirmed, with the block's own consent text
	if c := list.Contacts[0]; c.Source != "signup" || c.ConfirmedAt == "" || !strings.HasPrefix(c.Consent, "custom-") ||
		list.ConsentTexts[c.Consent] != "Yes, send me the club news." {
		t.Fatalf("the proof of the consent: %+v", list)
	}
	// a link counts once
	g.must("POST", confirm, map[string]any{"token": token}, &res, 200)
	if res.Confirmed {
		t.Fatal("a link was confirmed twice")
	}
	// signing up again with an address that is a contact: the same answer,
	// and still one contact
	g.must("POST", form, signUp, &done, 200)
	admin.must("GET", nlPath+"/contacts", nil, &list, 200)
	if list.Active != 1 {
		t.Fatalf("a second sign-up of a contact: %+v", list)
	}
	// the proof of the consent names the page of the block, as the person
	// saw it (the wiki tells the plugin)
	if st, b := admin.do("GET", nlPath+"/contacts/export", nil); st != 200 || !strings.Contains(string(b), ",Join us "+stamp+",") {
		t.Fatalf("the page of the sign-up in the export: %d %s", st, b)
	}
	// the newsletter of the block is chosen from a list: only the
	// newsletters the person manages; saving a page checks it again
	var inst struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
	}
	offered := func(w *wiki) bool {
		w.must("GET", "/api/v1/instances?type=pro.newsletter.newsletter&permission=pro.newsletter.manage&limit=200", nil, &inst, 200)
		return slices.ContainsFunc(inst.Items, func(i struct {
			ID int64 `json:"id"`
		}) bool {
			return i.ID == nl.ID
		})
	}
	if !offered(admin) {
		t.Fatalf("the newsletter is not offered to choose: %+v", inst)
	}
	// a page that is no newsletter is refused as the newsletter of a block
	if st, b := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "Fake " + stamp,
		"body": map[string]string{"format": "markdown", "source": fmt.Sprintf("::pro.newsletter.signup{newsletter=\"%d\"}\n", page.ID)}}); st != 403 {
		t.Fatalf("a block for a page that is no newsletter: %d %s", st, b)
	}
	// an editor of the category who does not manage the newsletter: the
	// list is empty, a new block is refused, the page stays editable
	var editor struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "editor" + stamp, "password": "Editor-Pw-123456789", "display_name": "Editor"}, &editor, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "user", "subject_id": editor.ID, "preset": "editor"}, nil, 201)
	ed := signIn(t, "editor"+stamp, "Editor-Pw-123456789")
	if offered(ed) {
		t.Fatalf("the newsletter is offered to an editor who does not manage it: %+v", inst)
	}
	if st, b := ed.do("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "Other " + stamp,
		"body": map[string]string{"format": "markdown", "source": fmt.Sprintf("::pro.newsletter.signup{newsletter=\"%d\"}\n", nl.ID)}}); st != 403 {
		t.Fatalf("a block for a newsletter the editor does not manage: %d %s", st, b)
	}
	source := fmt.Sprintf(`::pro.newsletter.signup{newsletter="%d" about="Monthly news of the club." consent_text="Yes, send me the club news." privacy="We keep only your address." privacy_url="/app/help"}`+"\n", nl.ID)
	ed.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"lang": "en", "title": "Join us now " + stamp,
		"body": map[string]string{"format": "markdown", "source": "A new line.\n\n" + source}}, nil, 200)
	if st, b := admin.do("GET", "/api/v1/instances?type=pro.newsletter.issue&permission=pro.newsletter.manage", nil); st != 400 {
		t.Fatalf("a permission of another type: %d %s", st, b)
	}
}

// TestNewsletterAudience: people and groups of the wiki receive an issue:
// their addresses become contacts when it is sent, except one that left
// the newsletter before.
func TestNewsletterAudience(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	var cat, nl, grp, ana, ben, role, roleGrp struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Audience " + stamp}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Staff news", "text": "Inside news."}, &nl, 201)
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Staff " + stamp}, &grp, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ana" + stamp, "password": "Ana-Pw-1234567890", "display_name": "Ana", "email": "ana" + stamp + "@example.com"}, &ana, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ben" + stamp, "password": "Ben-Pw-1234567890", "display_name": "Ben", "email": "ben" + stamp + "@example.com"}, &ben, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/groups/%d/members/%d", grp.ID, ana.ID), nil, nil, 204)
	// a role: Cai has it directly, Dora through a group
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Readers " + stamp, "permissions": []string{}}, &role, 201)
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Reading club " + stamp, "roles": []int64{role.ID}}, &roleGrp, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "cai" + stamp, "password": "Cai-Pw-1234567890", "display_name": "Cai", "email": "cai" + stamp + "@example.com", "roles": []int64{role.ID}}, nil, 201)
	var dora struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "dora" + stamp, "password": "Dora-Pw-1234567890", "display_name": "Dora", "email": "dora" + stamp + "@example.com"}, &dora, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/groups/%d/members/%d", roleGrp.ID, dora.ID), nil, nil, 204)

	admin.must("POST", nlPath+"/audience", map[string]string{"kind": "role", "name": "Readers " + stamp}, nil, 201)
	if st, _ := admin.do("POST", nlPath+"/audience", map[string]string{"kind": "role", "name": "Nobody " + stamp}); st != 404 {
		t.Fatalf("an unknown role: %d", st)
	}
	admin.must("POST", nlPath+"/audience", map[string]string{"kind": "group", "name": "Staff " + stamp}, nil, 201)
	admin.must("POST", nlPath+"/audience", map[string]string{"kind": "person", "name": "ben" + stamp + "@example.com"}, nil, 201)
	if st, _ := admin.do("POST", nlPath+"/audience", map[string]string{"kind": "group", "name": "Nobody " + stamp}); st != 404 {
		t.Fatalf("an unknown group: %d", st)
	}
	var aud struct {
		Audience []struct {
			Kind  string `json:"kind"`
			ID    int64  `json:"id"`
			Label string `json:"label"`
		} `json:"audience"`
	}
	admin.must("GET", nlPath+"/audience", nil, &aud, 200)
	if len(aud.Audience) != 3 {
		t.Fatalf("the audience: %+v", aud)
	}
	// Ben left this newsletter once: he stays out
	admin.must("POST", nlPath+"/contacts", map[string]any{"address": "ben" + stamp + "@example.com", "consent": true}, nil, 201)
	var list struct {
		Contacts []struct {
			ID      int64  `json:"id"`
			Address string `json:"address"`
			Source  string `json:"source"`
		} `json:"contacts"`
		Active int `json:"active"`
	}
	admin.must("GET", nlPath+"/contacts", nil, &list, 200)
	admin.must("DELETE", fmt.Sprintf("%s/contacts/%d", nlPath, list.Contacts[0].ID), nil, nil, 204)

	var is struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", nlPath+"/issues", map[string]string{"subject": "Staff issue", "body": "Hello staff"}, &is, 201)
	admin.must("PUT", "/api/v1/admin/plugins/sdk/pro.newsletter/options", map[string]any{"mail_bulk": true}, nil, 200)
	var sent struct {
		Sent int `json:"sent"`
	}
	admin.must("POST", fmt.Sprintf("%s/issues/%d/send", nlPath, is.ID), nil, &sent, 200)
	if sent.Sent != 3 {
		t.Fatalf("sent to %d, want 3 (Ana, Cai, Dora)", sent.Sent)
	}
	admin.must("GET", nlPath+"/contacts", nil, &list, 200)
	got := map[string]string{}
	for _, c := range list.Contacts {
		got[c.Address] = c.Source
	}
	if list.Active != 3 || got["ana"+stamp+"@example.com"] != "wiki" || got["cai"+stamp+"@example.com"] != "wiki" || got["dora"+stamp+"@example.com"] != "wiki" {
		t.Fatalf("the contacts after sending: %+v", list)
	}
	admin.must("DELETE", fmt.Sprintf("%s/audience/group/%d", nlPath, grp.ID), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("%s/audience/group/%d", nlPath, grp.ID), nil, nil, 404)
	admin.must("DELETE", fmt.Sprintf("%s/audience/role/%d", nlPath, role.ID), nil, nil, 204)
}

// TestNewsletterImportExport: contacts of an old newsletter come in as CSV
// and as vCards; one that left stays out, one already there stays as it
// is, bad lines are named; the export brings them back with the proof of
// consent and is recorded.
func TestNewsletterImportExport(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	var cat, nl struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Import " + stamp}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Old news", "text": "Moved here."}, &nl, 201)
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)
	addr := func(n string) string { return n + stamp + "@example.com" }

	// Cleo left once, Dora is a contact already
	var c struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", nlPath+"/contacts", map[string]any{"address": addr("cleo"), "consent": true}, &c, 201)
	admin.must("DELETE", fmt.Sprintf("%s/contacts/%d", nlPath, c.ID), nil, nil, 204)
	admin.must("POST", nlPath+"/contacts", map[string]any{"address": addr("dora"), "name": "Dora", "consent": true}, nil, 201)

	if st, _ := admin.do("POST", nlPath+"/contacts/import", map[string]any{"format": "csv", "data": "email\n" + addr("x"), "consent": false}); st != 400 {
		t.Fatalf("an import without consent: %d", st)
	}
	if st, _ := admin.do("POST", nlPath+"/contacts/import", map[string]any{"format": "csv", "data": "who;what\na;b", "consent": true}); st != 400 {
		t.Fatalf("an import without a column of addresses: %d", st)
	}
	csvData := "\ufeffName;E-Mail\n" +
		"Ana;" + strings.ToUpper(addr("ana")) + "\n" +
		"Cleo;" + addr("cleo") + "\n" +
		"Dora again;" + addr("dora") + "\n" +
		"Ana twice;" + addr("ana") + "\n" +
		"No address;not-an-address\n" +
		"\n" +
		"\"=SUM(A1)\";" + addr("eve") + "\n"
	var rep struct {
		Added, Existing, Left int
		Invalid               []int `json:"invalid"`
		InvalidCount          int   `json:"invalid_count"`
	}
	admin.must("POST", nlPath+"/contacts/import", map[string]any{"format": "csv", "data": csvData, "consent": true}, &rep, 200)
	if rep.Added != 2 || rep.Existing != 2 || rep.Left != 1 || rep.InvalidCount != 1 || len(rep.Invalid) != 1 || rep.Invalid[0] != 6 {
		t.Fatalf("the report of the CSV import: %+v", rep)
	}
	// again: nothing new (an import may be repeated, e.g. in parts)
	admin.must("POST", nlPath+"/contacts/import", map[string]any{"format": "csv", "data": csvData, "consent": true}, &rep, 200)
	if rep.Added != 0 || rep.Left != 1 {
		t.Fatalf("the second import: %+v", rep)
	}
	vcards := "BEGIN:VCARD\r\nVERSION:4.0\r\nFN:Finn\\, the\r\n  second\r\nitem1.EMAIL;TYPE=work:" + addr("finn") + "\r\nEMAIL:" + addr("finn-private") + "\r\nEND:VCARD\r\n" +
		"BEGIN:VCARD\r\nVERSION:3.0\r\nFN:No mail\r\nEND:VCARD\r\n"
	admin.must("POST", nlPath+"/contacts/import", map[string]any{"format": "vcard", "data": vcards, "consent": true}, &rep, 200)
	if rep.Added != 1 || rep.InvalidCount != 1 {
		t.Fatalf("the report of the vCard import: %+v", rep)
	}

	// the file itself (the file field of the block): the wiki checks it
	// before the plugin; a file that is no text never reaches it
	file := func(name, typ string, data []byte) map[string]any {
		return map[string]any{"format": "csv", "consent": true, "file": map[string]string{"name": name, "type": typ, "data": base64.StdEncoding.EncodeToString(data)}}
	}
	admin.must("POST", nlPath+"/contacts/import", file("list.csv", "text/csv", []byte("\uFEFFemail,name\n"+addr("hana")+",Hana\n")), &rep, 200)
	if rep.Added != 1 {
		t.Fatalf("the import of a file: %+v", rep)
	}
	// an Excel file (its first sheet, as a table)
	xl := file("list.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", xlsxOf(t, [][]any{{"Name", "E-Mail"}, {"Ivo", addr("ivo")}}))
	xl["format"] = "xlsx"
	admin.must("POST", nlPath+"/contacts/import", xl, &rep, 200)
	if rep.Added != 1 {
		t.Fatalf("the import of an Excel file: %+v", rep)
	}
	for name, f := range map[string]map[string]any{
		"an Excel file as text": {"format": "xlsx", "consent": true, "data": "email\n" + addr("x")},
		"an image as CSV":       file("list.csv", "text/csv", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")),
		"a program":             file("run.exe", "application/x-msdownload", []byte("MZ\x90\x00")),
		"text and file":         {"format": "csv", "consent": true, "data": "email\n" + addr("ivy"), "file": file("a.csv", "text/csv", []byte("email\n"))["file"]},
	} {
		if st, b := admin.do("POST", nlPath+"/contacts/import", f); st != 400 {
			t.Fatalf("%s: %d %s", name, st, b)
		}
	}

	// an import larger than the wiki's limit for calls of plugins (1 MB):
	// the action's own limit (pro.newsletter.import_kb), up to the ceiling
	big := map[string]any{"format": "csv", "consent": true, "data": "email,note\n" + addr("gus") + "," + strings.Repeat("x", 2<<20) + "\n"}
	admin.must("POST", nlPath+"/contacts/import", big, &rep, 200)
	if rep.Added != 1 {
		t.Fatalf("the large import: %+v", rep)
	}
	// the plugin's limits are expert settings of the wiki, with its texts
	var lim struct {
		Limits []struct {
			Key    string            `json:"key"`
			Group  string            `json:"group"`
			Active bool              `json:"active"`
			Labels map[string]string `json:"labels"`
		} `json:"limits"`
	}
	admin.must("GET", "/api/v1/admin/limits", nil, &lim, 200)
	listed := false
	for _, l := range lim.Limits {
		if l.Key == "pro.newsletter.import_kb" {
			listed = l.Group == "pro.newsletter" && l.Active && l.Labels["de"] == "Größe eines Imports von Kontakten"
		}
	}
	if !listed {
		t.Fatalf("the limit of the import among the expert settings: %+v", lim)
	}
	for _, limit := range []map[string]any{{"pro.newsletter.import_kb": 1024}, {"core.plugins.sdk_body_max_kb": 1024}} {
		admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": limit}, nil, 200)
		if st, b := admin.do("POST", nlPath+"/contacts/import", big); st != 413 {
			t.Fatalf("an import above %v: %d %s", limit, st, b)
		}
		for k := range limit {
			limit[k] = nil
		}
		admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": limit}, nil, 200)
	}

	var list struct {
		Contacts []struct {
			Address string `json:"address"`
			Name    string `json:"name"`
		} `json:"contacts"`
		Active int `json:"active"`
	}
	admin.must("GET", nlPath+"/contacts", nil, &list, 200)
	names := map[string]string{}
	for _, c := range list.Contacts {
		names[c.Address] = c.Name
	}
	if list.Active != 7 || names[addr("ivo")] != "Ivo" || names[addr("hana")] != "Hana" || names[addr("ana")] != "Ana" || names[addr("dora")] != "Dora" || names[addr("finn")] != "Finn, the second" || names[addr("eve")] != "=SUM(A1)" {
		t.Fatalf("the contacts after the imports: %+v", list)
	}
	if _, ok := names[addr("cleo")]; ok {
		t.Fatal("an address that left came back with the import")
	}

	st, body := admin.do("GET", nlPath+"/contacts/export", nil)
	if st != 200 {
		t.Fatalf("export: %d %s", st, body)
	}
	recs, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil || len(recs) != 8 || strings.Join(recs[0], ",") != "email,name,source,consent,added_at,confirmed_at,page_title,page_path,language" {
		t.Fatalf("the export: %v %q", err, body)
	}
	for _, r := range recs[1:] {
		if r[0] == addr("eve") && r[1] != "'=SUM(A1)" {
			t.Fatalf("a name that a spreadsheet would read as a formula: %q", r[1])
		}
		if r[0] == addr("ana") && (r[3] != "import-1" || r[5] == "") {
			t.Fatalf("the proof of consent of an imported contact: %q", r)
		}
	}
	var log struct {
		Entries []struct {
			Action string `json:"action"`
		} `json:"entries"`
	}
	// the outbox of the plugin hands the entry to the wiki soon after
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		admin.must("GET", "/api/v1/admin/audit/search?action=pro.newsletter.contacts.export", nil, &log, 200)
		if len(log.Entries) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the export is not in the audit log")
		}
	}
}

// TestNewsletterContent: placeholders for each contact (with the name
// fallback), the checks before sending, tests to people of the wiki, one
// line for subjects and names, and settings that change only what is
// given.
func TestNewsletterContent(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	var cat, nl, cleo struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Content " + stamp}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Personal news", "text": "For you."}, &nl, 201)
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)
	addr := func(n string) string { return n + stamp + "@example.com" }

	// settings: what is left out stays
	admin.must("PUT", nlPath+"/settings", map[string]string{"footer": "Example Ltd"}, nil, 204)
	admin.must("PUT", nlPath+"/settings", map[string]string{"name_fallback": "dear reader"}, nil, 204)
	var set struct {
		Footer       string `json:"footer"`
		NameFallback string `json:"name_fallback"`
	}
	admin.must("GET", nlPath+"/settings", nil, &set, 200)
	if set.Footer != "Example Ltd" || set.NameFallback != "dear reader" {
		t.Fatalf("the settings: %+v", set)
	}
	for _, bad := range []map[string]string{{"welcome_subject": "Only a subject"}, {"name_fallback": "two\nlines"}} {
		if st, _ := admin.do("PUT", nlPath+"/settings", bad); st != 400 {
			t.Fatalf("settings %v: %d", bad, st)
		}
	}

	// a name is one line, whatever the source brings
	var rep struct {
		Added int `json:"added"`
	}
	admin.must("POST", nlPath+"/contacts/import", map[string]any{"format": "csv", "consent": true,
		"data": "email,name\n" + addr("ana") + ",\"Ana\nBcc: evil@example.com\"\n" + addr("ben") + ",\n"}, &rep, 200)
	if rep.Added != 2 {
		t.Fatalf("the import: %+v", rep)
	}
	var list struct {
		Contacts []struct {
			Address string `json:"address"`
			Name    string `json:"name"`
		} `json:"contacts"`
	}
	admin.must("GET", nlPath+"/contacts", nil, &list, 200)
	for _, c := range list.Contacts {
		if c.Address == addr("ana") && c.Name != "Ana Bcc: evil@example.com" {
			t.Fatalf("a name with a line break: %q", c.Name)
		}
	}

	// a subject is one line, a text within the wiki's limit for e-mail
	if st, _ := admin.do("POST", nlPath+"/issues", map[string]string{"subject": "Two\nlines", "body": "x"}); st != 400 {
		t.Fatalf("a subject with a line break: %d", st)
	}
	if st, _ := admin.do("POST", nlPath+"/issues", map[string]string{"subject": "Long", "body": strings.Repeat("x", 17001)}); st != 400 {
		t.Fatalf("a text above the limit: %d", st)
	}
	var is struct {
		ID int64 `json:"id"`
	}
	body := "Hello {{person.display_name}}, this goes to {{person.email}}. {{unknown}} See http://example.com and [click](javascript:alert(1)) and ![](https://example.com/a.png)."
	admin.must("POST", nlPath+"/issues", map[string]string{"subject": "News for {{person.display_name}}", "body": body}, &is, 201)
	issuePath := fmt.Sprintf("%s/issues/%d", nlPath, is.ID)

	var check struct {
		Problems []struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"problems"`
		WithoutName int `json:"contacts_without_name"`
	}
	admin.must("GET", issuePath+"/check", nil, &check, 200)
	kinds := map[string]string{}
	for _, p := range check.Problems {
		kinds[p.Kind] = p.Text
	}
	if kinds["placeholder"] != "{{unknown}}" || kinds["link-http"] != "http://example.com" || kinds["link-scheme"] == "" || kinds["image"] == "" ||
		len(check.Problems) != 4 || check.WithoutName != 0 {
		t.Fatalf("the check: %+v", check)
	}
	// without a fallback the check counts the contacts without a name
	admin.must("PUT", nlPath+"/settings", map[string]string{"name_fallback": ""}, nil, 204)
	admin.must("GET", issuePath+"/check", nil, &check, 200)
	if check.WithoutName != 1 {
		t.Fatalf("contacts without a name: %+v", check)
	}
	admin.must("PUT", nlPath+"/settings", map[string]string{"name_fallback": "dear reader"}, nil, 204)

	// a test to a person of the wiki, by user name; never to others
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "cleo" + stamp, "password": "Cleo-Pw-1234567890", "display_name": "Cleo", "email": addr("cleo")}, &cleo, 201)
	if st, _ := admin.do("POST", issuePath+"/test-people", map[string]string{"people": "nobody-" + addr("x")}); st != 404 {
		t.Fatalf("a test to an address outside the wiki: %d", st)
	}
	admin.must("POST", issuePath+"/test-people", map[string]string{"people": "cleo" + stamp}, nil, 204)
	mailFind(t, addr("cleo"), regexp.MustCompile(`Hello dear reader, this goes to (\[e-mail address\]|\[E-Mail-Adresse\])\.`))

	// sent: each contact with their own name, or the fallback
	admin.must("PUT", "/api/v1/admin/plugins/sdk/pro.newsletter/options", map[string]any{"mail_bulk": true}, nil, 200)
	admin.must("POST", issuePath+"/send", nil, nil, 200)
	mailFind(t, addr("ana"), regexp.MustCompile(`Hello Ana Bcc: evil@example.com, this goes to `+regexp.QuoteMeta(addr("ana"))))
	mailFind(t, addr("ben"), regexp.MustCompile(`Hello dear reader, this goes to `+regexp.QuoteMeta(addr("ben"))))
}

// TestNewsletterIssuePage: an issue written as a page goes out as HTML
// with a text part, the check reads the page, and once sent the page stays
// as it went out (saving and restoring an old version are refused).
func TestNewsletterIssuePage(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	var cat, nl, cleo struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Pages " + stamp}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Designed news", "text": "For you."}, &nl, 201)
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)
	addr := func(n string) string { return n + stamp + "@example.com" }
	admin.must("PUT", nlPath+"/settings", map[string]any{"footer": "Example Ltd", "name_fallback": "dear reader", "web_link": true}, nil, 204)
	admin.must("POST", nlPath+"/contacts/import", map[string]any{"format": "csv", "consent": true,
		"data": "email,name,language\n" + addr("dora") + ",Dora,\n" + addr("hans") + ",Hans,DE\n" + addr("finn") + ",Finn,fr\n"}, nil, 200)
	var bad struct {
		Added   int   `json:"added"`
		Invalid []int `json:"invalid"`
	}
	admin.must("POST", nlPath+"/contacts/import", map[string]any{"format": "csv", "consent": true,
		"data": "email,language\n" + addr("olga") + ",Deutsch\n"}, &bad, 200)
	if bad.Added != 0 || len(bad.Invalid) != 1 || bad.Invalid[0] != 2 {
		t.Fatalf("an import with a language that is no language tag: %+v", bad)
	}

	if st, _ := admin.do("POST", nlPath+"/issue-pages", map[string]string{"title": "Two\nlines"}); st != 400 {
		t.Fatalf("a title with a line break: %d", st)
	}
	var page struct {
		ID      int64 `json:"id"`
		Element int64 `json:"element"`
	}
	admin.must("POST", nlPath+"/issue-pages", map[string]string{"title": "Page issue " + stamp}, &page, 201)
	if page.ID <= 0 || page.Element <= 0 {
		t.Fatalf("the new issue: %+v", page)
	}
	issuePath := fmt.Sprintf("%s/issues/%d", nlPath, page.ID)
	elementPath := fmt.Sprintf("/api/v1/elements/%d", page.Element)
	// a picture of the media library goes with the e-mail (one from
	// elsewhere the wiki shows as a note already)
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 40, 20))); err != nil {
		t.Fatal(err)
	}
	photo := admin.upload(cat.ID, "photo-"+stamp+".png", pic.Bytes())
	source := fmt.Sprintf("# Hello\n\nDear {{person.display_name}}, read [the site](https://example.com/news).\n\n![A photo](/api/v1/media/%d/view)\n\n:::panel{type=warning}\nMind the date\n:::\n", photo)
	save := func(title string, newsletter int64) (int, []byte) {
		return admin.do("PUT", elementPath, map[string]any{"lang": "en", "title": title,
			"body": map[string]any{"format": "markdown", "source": source, "fields": map[string]any{"newsletter": newsletter, "preview": "Spring at a glance"}}})
	}
	if st, b := save("Designed "+stamp, nl.ID); st != 200 {
		t.Fatalf("saving the page: %d %s", st, b)
	}
	// an issue stays with its newsletter
	if st, _ := save("Designed "+stamp, nl.ID+1000000); st != 400 {
		t.Fatalf("moving the issue to another newsletter: %d", st)
	}

	var check struct {
		Problems []struct {
			Kind string `json:"kind"`
		} `json:"problems"`
	}
	kinds := func() map[string]bool {
		admin.must("GET", issuePath+"/check", nil, &check, 200)
		k := map[string]bool{}
		for _, p := range check.Problems {
			k[p.Kind] = true
		}
		return k
	}
	if k := kinds(); !k["page-image"] || !k["no-html"] || len(k) != 2 {
		t.Fatalf("the check without HTML: %+v", check)
	}
	admin.must("PUT", "/api/v1/admin/plugins/sdk/pro.newsletter/options", map[string]any{"mail_bulk": true, "mail_html": true}, nil, 200)
	if k := kinds(); len(k) != 0 {
		t.Fatalf("the check with HTML, the picture goes with the e-mail: %+v", check)
	}
	// a German version; while it is older than the original, the check
	// names it (its contacts would get the original)
	saveDE := func() {
		admin.must("PUT", elementPath, map[string]any{"lang": "de", "title": "Gestaltet " + stamp,
			"body": map[string]any{"format": "markdown", "source": "# Hallo\n\nLiebe Leserin, lieber Leser {{person.display_name}}.\n", "fields": map[string]any{"newsletter": nl.ID, "preview": "Der Frühling auf einen Blick"}}}, nil, 200)
	}
	saveDE()
	if st, b := save("Designed again "+stamp, nl.ID); st != 200 {
		t.Fatalf("changing the original: %d %s", st, b)
	}
	if k := kinds(); !k["outdated"] || len(k) != 1 {
		t.Fatalf("the check with an outdated translation: %+v", check)
	}

	// a test: the title is the subject, the page the HTML, with a text part
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "cleo" + stamp, "password": "Cleo-Pw-1234567890", "display_name": "Cleo", "email": addr("cleo")}, &cleo, 201)
	admin.must("POST", issuePath+"/test-people", map[string]string{"people": "cleo" + stamp}, nil, 204)
	mailFind(t, addr("cleo"), regexp.MustCompile(`\[Test\] Designed again `+stamp))
	mailFind(t, addr("cleo"), regexp.MustCompile(`<h1 style="font-size: 26px[^>]*>Hello</h1>`))
	// the preview text of the page, hidden at the start of the HTML part
	mailFind(t, addr("cleo"), regexp.MustCompile(`aria-hidden="true">Spring at a glance</div>`))
	// the design of the page as inline styles: the box with its colors
	mailFind(t, addr("cleo"), regexp.MustCompile(`<div[^>]*background-color: ?#fff7d6[^>]*>`))
	mailFind(t, addr("cleo"), regexp.MustCompile(`Dear dear reader, read the site \(https://example\.com/news\)`))

	// sent: each contact with their name, the HTML with the link to leave
	// each in their language: the default and French (no version in it:
	// the original) in English, German in German
	// the German translation is older than the original: it goes out only
	// when the sender confirms it
	if st, b := admin.do("POST", issuePath+"/send", nil); st != 409 || !bytes.Contains(b, []byte("de")) {
		t.Fatalf("sending with an outdated translation: %d %s", st, b)
	}
	admin.must("POST", issuePath+"/send-outdated", map[string]bool{"include_outdated": true}, nil, 200)
	mailFind(t, addr("dora"), regexp.MustCompile(`Dear Dora, read <a href="https://example\.com/news"`))
	mailFind(t, addr("dora"), regexp.MustCompile(`Dear Dora, read the site \(https://example\.com/news\)`))
	// the picture is a part of the message, nothing is loaded from the wiki
	mailFind(t, addr("dora"), regexp.MustCompile(`Content-ID: <m`+strconv.FormatInt(photo, 10)+`@pro\.newsletter>`))
	mailFind(t, addr("dora"), regexp.MustCompile(`src=(3D)?"cid:m`+strconv.FormatInt(photo, 10)+`@pro\.newsletter"`))
	mailFind(t, addr("dora"), regexp.MustCompile(`Designed again `+stamp))
	mailFind(t, addr("finn"), regexp.MustCompile(`Dear Finn, read <a href="https://example\.com/news"`))
	mailFind(t, addr("hans"), regexp.MustCompile(`Gestaltet `+stamp))
	mailFind(t, addr("hans"), regexp.MustCompile(`lieber Leser Hans\.`))
	// each version with its own preview text
	mailFind(t, addr("hans"), regexp.MustCompile(`aria-hidden="true">Der Frühling auf einen Blick</div>`))
	mailFind(t, addr("dora"), regexp.MustCompile(`aria-hidden="true">Spring at a glance</div>`))
	mailFind(t, addr("hans"), regexp.MustCompile(`Um diesen Newsletter nicht mehr zu erhalten`))
	// with the link to the page, in the language of each
	mailFind(t, addr("dora"), regexp.MustCompile(`View in the browser: https?://[^\s]+/`))
	mailFind(t, addr("hans"), regexp.MustCompile(`Im Browser ansehen: https?://[^\s]+/`))

	// the page stays as it went out
	if st, b := save("Changed "+stamp, nl.ID); st != 400 || !bytes.Contains(b, []byte("sent")) {
		t.Fatalf("changing a sent issue: %d %s", st, b)
	}
	if st, b := admin.do("POST", elementPath+"/restore", map[string]any{"lang": "en", "rev": 1}); st != 400 || !bytes.Contains(b, []byte("sent")) {
		t.Fatalf("restoring an old version of a sent issue: %d %s", st, b)
	}
	var issues struct {
		Issues []struct {
			ID       int64  `json:"id"`
			State    string `json:"state"`
			Subject  string `json:"subject"`
			Element  int64  `json:"element"`
			Revision int64  `json:"revision"`
		} `json:"issues"`
	}
	admin.must("GET", nlPath+"/issues", nil, &issues, 200)
	for _, i := range issues.Issues {
		if i.ID == page.ID && (i.State != "sent" || i.Subject != "Designed again "+stamp || i.Element != page.Element || i.Revision != 3) {
			t.Fatalf("the sent issue: %+v", i)
		}
	}
}

// TestNewsletterTemplates: a template is a page of the newsletter; a new
// issue starts with its content and the template stays as it is; the list
// shows the current title; a template stays with its newsletter.
func TestNewsletterTemplates(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	var cat, nl struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Templates " + stamp}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Monthly", "text": "Each month."}, &nl, 201)
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)

	var tpl struct {
		Element int64 `json:"element"`
	}
	admin.must("POST", nlPath+"/templates", map[string]string{"title": "Monthly layout"}, &tpl, 201)
	source := "# This month\n\nDear {{person.display_name}},\n\n:::panel{title=\"News\"}\nWhat happened.\n:::\n"
	save := func(title string, newsletter int64) (int, []byte) {
		return admin.do("PUT", fmt.Sprintf("/api/v1/elements/%d", tpl.Element), map[string]any{"lang": "en", "title": title,
			"body": map[string]any{"format": "markdown", "source": source, "fields": map[string]any{"newsletter": newsletter}}})
	}
	if st, b := save("Monthly layout "+stamp, nl.ID); st != 200 {
		t.Fatalf("saving the template: %d %s", st, b)
	}
	if st, _ := save("Monthly layout", nl.ID+1000000); st != 400 {
		t.Fatalf("moving a template to another newsletter: %d", st)
	}
	var list struct {
		Templates []struct {
			Element int64  `json:"element"`
			Title   string `json:"title"`
		} `json:"templates"`
	}
	admin.must("GET", nlPath+"/templates", nil, &list, 200)
	if len(list.Templates) != 1 || list.Templates[0].Element != tpl.Element || list.Templates[0].Title != "Monthly layout "+stamp {
		t.Fatalf("the templates: %+v", list)
	}

	// a new issue starts with the content of the template
	var issue struct {
		ID      int64 `json:"id"`
		Element int64 `json:"element"`
	}
	admin.must("POST", nlPath+"/issue-pages", map[string]any{"title": "January " + stamp, "template": tpl.Element}, &issue, 201)
	var page struct {
		Body struct {
			Source string `json:"source"`
			Fields struct {
				Newsletter int64 `json:"newsletter"`
			} `json:"fields"`
		} `json:"body"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?edit=1", issue.Element), nil, &page, 200)
	if got := page.Body.Source; got != source || page.Body.Fields.Newsletter != nl.ID {
		t.Fatalf("the issue from the template: %+v", page)
	}
	// only a template of this newsletter
	var other struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Other", "text": "Else."}, &other, 201)
	if st, _ := admin.do("POST", fmt.Sprintf("%s/newsletters/%d/issue-pages", x, other.ID), map[string]any{"title": "Borrowed", "template": tpl.Element}); st != 404 {
		t.Fatalf("a template of another newsletter: %d", st)
	}
	// the choice of the form "New issue" sends the template as text, or
	// nothing for an empty page
	admin.must("POST", nlPath+"/issue-pages", map[string]any{"title": "February " + stamp, "template": strconv.FormatInt(tpl.Element, 10)}, &issue, 201)
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?edit=1", issue.Element), nil, &page, 200)
	if page.Body.Source != source {
		t.Fatalf("the issue from the template chosen in the form: %+v", page)
	}
	admin.must("POST", nlPath+"/issue-pages", map[string]any{"title": "March " + stamp, "template": ""}, nil, 201)
	if st, _ := admin.do("POST", nlPath+"/issue-pages", map[string]any{"title": "April " + stamp, "template": "x1"}); st != 400 {
		t.Fatalf("a template that is no number: %d", st)
	}
	// a newsletter of plain text has no issues as pages
	admin.must("PUT", nlPath+"/settings", map[string]any{"text_only": true}, nil, 204)
	if st, _ := admin.do("POST", nlPath+"/issue-pages", map[string]any{"title": "May " + stamp}); st != 409 {
		t.Fatalf("an issue as a page of a newsletter of plain text: %d", st)
	}
	admin.must("POST", nlPath+"/issues", map[string]string{"subject": "Plain " + stamp, "body": "Only text."}, nil, 201)
	admin.must("PUT", nlPath+"/settings", map[string]any{"text_only": false}, nil, 204)
	// a template from an e-mail: the subject is the title, a picture in it
	// is left out and counted
	eml := "Subject: Spring letter " + stamp + "\r\nContent-Type: multipart/related; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<h2>Spring</h2><p>Dear all</p>\r\n" +
		"--b\r\nContent-Type: image/png\r\nContent-ID: <p1>\r\n\r\nx\r\n--b--\r\n"
	var imported struct {
		Element int64  `json:"element"`
		Title   string `json:"title"`
		Skipped int    `json:"skipped"`
	}
	admin.must("POST", nlPath+"/template-imports", map[string]any{"file": map[string]string{"name": "spring.eml", "type": "message/rfc822",
		"data": base64.StdEncoding.EncodeToString([]byte(eml))}}, &imported, 201)
	if imported.Title != "Spring letter "+stamp || imported.Skipped != 1 {
		t.Fatalf("the imported template: %+v", imported)
	}
	var shown struct {
		HTML string `json:"html"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", imported.Element), nil, &shown, 200)
	if !strings.Contains(shown.HTML, "Dear all") {
		t.Fatalf("the content of the imported template: %s", shown.HTML)
	}
	if st, _ := admin.do("POST", nlPath+"/template-imports", map[string]any{"file": map[string]string{"name": "x.eml", "type": "message/rfc822",
		"data": base64.StdEncoding.EncodeToString([]byte("no mail"))}}); st != 400 {
		t.Fatalf("a file that is no e-mail: %d", st)
	}
	// taken off, the page stays
	admin.must("DELETE", fmt.Sprintf("%s/templates/%d", nlPath, imported.Element), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("%s/templates/%d", nlPath, tpl.Element), nil, nil, 204)
	admin.must("GET", nlPath+"/templates", nil, &list, 200)
	if len(list.Templates) != 0 {
		t.Fatalf("the templates after taking it off: %+v", list)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", tpl.Element), nil, nil, 200)
}

// TestNewsletterScheduled: a planned send goes out at its moment with the
// mandate of the person who planned it (the job scheduled-send); the
// person sees the mandate in the profile; cancelling revokes it; a
// mandate the person revoked stops the send, and the issue keeps why.
func TestNewsletterScheduled(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	var cat, nl struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Planned " + stamp}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Planned news", "text": "Later."}, &nl, 201)
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)
	reader := "later" + stamp + "@example.com"
	admin.must("POST", nlPath+"/contacts", map[string]any{"address": reader, "consent": true}, nil, 201)
	admin.must("PUT", "/api/v1/admin/plugins/sdk/pro.newsletter/options", map[string]any{"mail_bulk": true}, nil, 200)
	draft := func(subject string) string {
		var is struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", nlPath+"/issues", map[string]string{"subject": subject, "body": "Hello later"}, &is, 201)
		return fmt.Sprintf("%s/issues/%d", nlPath, is.ID)
	}
	type mandate struct {
		ID      string            `json:"id"`
		Plugin  string            `json:"plugin"`
		Purpose string            `json:"purpose"`
		Label   map[string]string `json:"label"`
	}
	mandatesFor := func(subject string) []mandate {
		var all, out []mandate
		admin.must("GET", "/api/v1/me/mandates", nil, &all, 200)
		for _, m := range all {
			if m.Plugin == "pro.newsletter" && strings.Contains(m.Label["en"], subject) {
				out = append(out, m)
			}
		}
		return out
	}
	type issueState struct {
		ID            int64  `json:"id"`
		State         string `json:"state"`
		ScheduledAt   string `json:"scheduled_at"`
		ScheduleError string `json:"schedule_error"`
	}
	stateOf := func(path string) issueState {
		var list struct {
			Issues []issueState `json:"issues"`
		}
		admin.must("GET", nlPath+"/issues", nil, &list, 200)
		for _, i := range list.Issues {
			if strings.HasSuffix(path, "/"+strconv.FormatInt(i.ID, 10)) {
				return i
			}
		}
		t.Fatalf("no issue %s", path)
		return issueState{}
	}
	// runJob runs the job by hand and gives its summary (the schedule may
	// run it at the same time: then it is asked again)
	runJob := func(dryRun bool) string {
		for range 60 {
			var run struct {
				Summary string `json:"summary"`
				Error   string `json:"error"`
			}
			st, b := admin.do("POST", "/api/v1/admin/plugins/sdk/pro.newsletter/jobs/scheduled-send/run", map[string]bool{"dry_run": dryRun, "wait": true})
			if st == 409 {
				time.Sleep(500 * time.Millisecond)
				continue
			}
			if st != 200 || json.Unmarshal(b, &run) != nil || run.Error != "" {
				t.Fatalf("the job: %d %s", st, b)
			}
			return run.Summary
		}
		t.Fatal("the job stays busy")
		return ""
	}
	// due waits until the moment of a planned send has passed
	due := func(at time.Time) {
		for time.Now().Before(at) {
			time.Sleep(time.Until(at) + 50*time.Millisecond)
		}
	}

	// the moment: RFC 3339 and in the future
	first := draft("First later " + stamp)
	if st, _ := admin.do("POST", first+"/schedule", map[string]string{"at": "tomorrow"}); st != 400 {
		t.Fatalf("a moment that is no moment: %d", st)
	}
	if st, _ := admin.do("POST", first+"/schedule", map[string]string{"at": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}); st != 400 {
		t.Fatalf("a moment in the past: %d", st)
	}
	if st, _ := admin.do("POST", first+"/schedule", map[string]string{"at": time.Now().AddDate(0, 0, 100).UTC().Format(time.RFC3339)}); st != 400 {
		t.Fatalf("a moment later than a mandate may last: %d", st)
	}
	// planned again, the new moment replaces the old one and its mandate
	admin.must("POST", first+"/schedule", map[string]string{"at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, nil, 200)
	at := time.Now().Add(2 * time.Second).Truncate(time.Second).Add(time.Second)
	admin.must("POST", first+"/schedule", map[string]string{"at": at.UTC().Format(time.RFC3339)}, nil, 200)
	if ms := mandatesFor("First later " + stamp); len(ms) != 1 || ms[0].Label["de"] == "" {
		t.Fatalf("the mandate of the planned send: %+v", ms)
	}
	if s := stateOf(first); s.State != "draft" || s.ScheduledAt != at.UTC().Format(time.RFC3339) {
		t.Fatalf("the planned issue: %+v", s)
	}
	due(at)
	// a trial run sends nothing (the schedule may have sent it meanwhile)
	trial := runJob(true)
	switch s := stateOf(first); {
	case strings.HasPrefix(trial, "1 scheduled issues due") && s.State == "draft":
	case strings.HasPrefix(trial, "0 scheduled issues due") && s.State == "sent":
	default:
		t.Fatalf("a trial run: %q, the issue %+v", trial, s)
	}
	for stateOf(first).State != "sent" {
		runJob(false)
	}
	mailFind(t, reader, regexp.MustCompile(`First later `+stamp))
	if s := stateOf(first); s.ScheduledAt != "" || s.ScheduleError != "" {
		t.Fatalf("the sent issue is no longer planned: %+v", s)
	}
	if ms := mandatesFor("First later " + stamp); len(ms) != 0 {
		t.Fatalf("the mandate after the send: %+v", ms)
	}

	// sent by hand before its moment: the mandate is revoked
	early := draft("Early later " + stamp)
	admin.must("POST", early+"/schedule", map[string]string{"at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, nil, 200)
	admin.must("POST", early+"/send", nil, nil, 200)
	if s := stateOf(early); s.State != "sent" || s.ScheduledAt != "" {
		t.Fatalf("sent by hand: %+v", s)
	}
	if ms := mandatesFor("Early later " + stamp); len(ms) != 0 {
		t.Fatalf("the mandate after sending by hand: %+v", ms)
	}

	// cancelled: stays a draft, the mandate is revoked
	second := draft("Second later " + stamp)
	admin.must("POST", second+"/schedule", map[string]string{"at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, nil, 200)
	admin.must("DELETE", second+"/schedule", nil, nil, 204)
	if st, _ := admin.do("DELETE", second+"/schedule", nil); st != 409 {
		t.Fatalf("cancelling twice: %d", st)
	}
	if s := stateOf(second); s.State != "draft" || s.ScheduledAt != "" {
		t.Fatalf("the cancelled issue: %+v", s)
	}
	if ms := mandatesFor("Second later " + stamp); len(ms) != 0 {
		t.Fatalf("the mandate after cancelling: %+v", ms)
	}
	// a draft that is deleted takes its mandate with it
	admin.must("POST", second+"/schedule", map[string]string{"at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, nil, 200)
	admin.must("DELETE", second, nil, nil, 204)
	if ms := mandatesFor("Second later " + stamp); len(ms) != 0 {
		t.Fatalf("the mandate after deleting the draft: %+v", ms)
	}

	// the person revokes the mandate: nothing goes out, the issue says why
	third := draft("Third later " + stamp)
	at = time.Now().Add(2 * time.Second).Truncate(time.Second).Add(time.Second)
	admin.must("POST", third+"/schedule", map[string]string{"at": at.UTC().Format(time.RFC3339)}, nil, 200)
	ms := mandatesFor("Third later " + stamp)
	if len(ms) != 1 {
		t.Fatalf("the mandate: %+v", ms)
	}
	admin.must("DELETE", "/api/v1/me/mandates/"+ms[0].ID, nil, nil, 204)
	due(at)
	for stateOf(third).ScheduledAt != "" {
		runJob(false)
	}
	if s := stateOf(third); s.State != "draft" || !strings.Contains(s.ScheduleError, "mandate") {
		t.Fatalf("a planned send without its mandate: %+v", s)
	}
}

// TestNewsletterApproval: a newsletter names the workflow that approves
// its issues; without an approval an issue is neither sent nor planned; a
// request starts a case of exactly that workflow, whose step decides;
// with "send right after the approval" the issue goes out in the name of
// the person who asked; a rejection keeps its note; a change after the
// approval needs a new one.
func TestNewsletterApproval(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	var cat, nl, page struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Approved " + stamp}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Approved news", "text": "Checked."}, &nl, 201)
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)
	reader := "approved" + stamp + "@example.com"
	admin.must("POST", nlPath+"/contacts", map[string]any{"address": reader, "consent": true}, nil, 201)
	admin.must("PUT", "/api/v1/admin/plugins/sdk/pro.newsletter/options", map[string]any{"mail_bulk": true}, nil, 200)
	workflow := func(title, decision, note string, off bool) int64 {
		var wf struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "workflow.process", "title": title, "body": map[string]any{
			"description": "", "no_manual": true, "fields": []map[string]any{},
			"triggers": []map[string]any{{"id": "ask", "type": "extension", "title": "Approve {{trigger.data.subject}}", "off": off,
				"extension": map[string]any{"type": "pro.newsletter.approval", "config": map[string]string{}}}},
			"steps": []map[string]any{
				{"id": "decide", "name": "Decide", "type": "extension", "next": "done",
					"extension": map[string]any{"type": "pro.newsletter.decide", "config": map[string]string{"decision": decision, "note": note}}},
				{"id": "done", "name": "Done", "type": "end", "outcome": "success"}}}}, &wf, 201)
		return wf.ID
	}
	draft := func(subject string) string {
		var is struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", nlPath+"/issues", map[string]string{"subject": subject, "body": "Hello, checked"}, &is, 201)
		return fmt.Sprintf("%s/issues/%d", nlPath, is.ID)
	}
	type issueState struct {
		ID          int64  `json:"id"`
		State       string `json:"state"`
		ReviewState string `json:"review_state"`
		ReviewNote  string `json:"review_note"`
	}
	stateOf := func(path string) issueState {
		var list struct {
			Issues []issueState `json:"issues"`
		}
		admin.must("GET", nlPath+"/issues", nil, &list, 200)
		for _, i := range list.Issues {
			if strings.HasSuffix(path, "/"+strconv.FormatInt(i.ID, 10)) {
				return i
			}
		}
		t.Fatalf("no issue %s", path)
		return issueState{}
	}
	// waitFor waits for the worker of the workflows (it asks the trigger
	// every minute) and runs the job of planned sends meanwhile
	waitFor := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(4 * time.Minute); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
			if done() {
				return
			}
			_, _ = admin.do("POST", "/api/v1/admin/plugins/sdk/pro.newsletter/jobs/scheduled-send/run", map[string]bool{"wait": true})
		}
		t.Fatalf("waited in vain for %s", what)
	}

	// the workflow that approves: a workflow the person may see
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "No workflow",
		"body": map[string]string{"format": "markdown", "source": "x"}}, &page, 201)
	if st, _ := admin.do("PUT", nlPath+"/settings", map[string]any{"approval_workflow": page.ID}); st != 400 {
		t.Fatalf("a page that is no workflow: %d", st)
	}
	approve := workflow("Approve "+stamp, "approve", "", false)
	admin.must("PUT", nlPath+"/settings", map[string]any{"approval_workflow": approve}, nil, 204)

	// without an approval: neither sent nor planned
	first := draft("First checked " + stamp)
	if st, b := admin.do("POST", first+"/send", nil); st != 409 || !bytes.Contains(b, []byte("approv")) {
		t.Fatalf("sending without an approval: %d %s", st, b)
	}
	if st, _ := admin.do("POST", first+"/schedule", map[string]string{"at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}); st != 409 {
		t.Fatalf("planning without an approval: %d", st)
	}
	// asked with "send right after": the workflow approves, the issue goes out
	admin.must("POST", first+"/review", map[string]bool{"send": true}, nil, 200)
	if s := stateOf(first); s.ReviewState != "pending" {
		t.Fatalf("the request: %+v", s)
	}
	waitFor("the approved issue to go out", func() bool { return stateOf(first).State == "sent" })
	mailFind(t, reader, regexp.MustCompile(`First checked `+stamp))
	if s := stateOf(first); s.ReviewState != "approved" {
		t.Fatalf("the sent issue: %+v", s)
	}

	// approved without sending; a change afterwards needs a new approval
	second := draft("Second checked " + stamp)
	admin.must("POST", second+"/review", map[string]bool{}, nil, 200)
	waitFor("the approval", func() bool { return stateOf(second).ReviewState == "approved" })
	admin.must("PUT", second, map[string]string{"subject": "Second checked " + stamp, "body": "Changed after the approval"}, nil, 204)
	if st, b := admin.do("POST", second+"/send", nil); st != 409 || !bytes.Contains(b, []byte("changed after it was approved")) {
		t.Fatalf("sending a changed issue: %d %s", st, b)
	}
	// a page that does not exist is no workflow either
	admin.must("PUT", nlPath+"/settings", map[string]any{"approval_workflow": page.ID + 1000000}, nil, 400)

	// another workflow rejects: only the workflow the newsletter names
	// decides, and its note stays with the issue
	reject := workflow("Reject "+stamp, "reject", "Please add the imprint.", false)
	admin.must("PUT", nlPath+"/settings", map[string]any{"approval_workflow": reject}, nil, 204)
	third := draft("Third checked " + stamp)
	admin.must("POST", third+"/review", map[string]bool{}, nil, 200)
	waitFor("the rejection", func() bool { return stateOf(third).ReviewState == "rejected" })
	if s := stateOf(third); s.ReviewNote != "Please add the imprint." || s.State != "draft" {
		t.Fatalf("the rejected issue: %+v", s)
	}
	// a request that waits can be withdrawn, once (a workflow whose
	// trigger is off never decides meanwhile)
	idle := workflow("Idle "+stamp, "approve", "", true)
	admin.must("PUT", nlPath+"/settings", map[string]any{"approval_workflow": idle}, nil, 204)
	admin.must("POST", second+"/review", map[string]bool{}, nil, 200)
	admin.must("DELETE", second+"/review", nil, nil, 204)
	if st, _ := admin.do("DELETE", second+"/review", nil); st != 409 {
		t.Fatalf("withdrawing twice: %d", st)
	}
}

// TestNewsletterDigest: a newsletter makes a draft issue from the new
// pages of a category, in the name of the person who set it up (with a
// mandate); changed and older pages, its own issues and pages made after
// a run are not listed; without new pages no issue is made; a revoked
// mandate stops it and says why; stopped, the mandate is revoked.
func TestNewsletterDigest(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	var cat, src, nl, old struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Digest " + stamp}}, &cat, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Digest source " + stamp}}, &src, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Digest news", "text": "What is new."}, &nl, 201)
	nlPath := fmt.Sprintf("%s/newsletters/%d", x, nl.ID)
	page := func(title string) int64 {
		var p struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": src.ID, "type": "core.html", "title": title,
			"body": map[string]string{"format": "markdown", "source": "Text of " + title}}, &p, 201)
		return p.ID
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": src.ID, "type": "core.html", "title": "Before " + stamp,
		"body": map[string]string{"format": "markdown", "source": "x"}}, &old, 201)
	type digest struct {
		Category int64  `json:"category"`
		Days     int    `json:"days"`
		Until    string `json:"until"`
		Error    string `json:"error"`
	}
	settings := func() digest {
		var s struct {
			Digest digest `json:"digest"`
		}
		admin.must("GET", nlPath+"/settings", nil, &s, 200)
		return s.Digest
	}
	purpose := fmt.Sprintf("digest:%d", nl.ID)
	mandates := func() []string {
		var all []struct {
			ID      string `json:"id"`
			Plugin  string `json:"plugin"`
			Purpose string `json:"purpose"`
		}
		admin.must("GET", "/api/v1/me/mandates", nil, &all, 200)
		var out []string
		for _, m := range all {
			if m.Plugin == "pro.newsletter" && m.Purpose == purpose {
				out = append(out, m.ID)
			}
		}
		return out
	}
	type issue struct {
		ID      int64  `json:"id"`
		Subject string `json:"subject"`
		State   string `json:"state"`
		Element int64  `json:"element"`
	}
	issues := func() []issue {
		var list struct {
			Issues []issue `json:"issues"`
		}
		admin.must("GET", nlPath+"/issues", nil, &list, 200)
		return list.Issues
	}
	run := func() bool {
		var res struct {
			Made bool `json:"made"`
		}
		admin.must("POST", nlPath+"/digest/run", nil, &res, 200)
		return res.Made
	}

	// checked: a category the person may see, every 1 to 31 days
	if st, _ := admin.do("POST", nlPath+"/digest/run", nil); st != 409 {
		t.Fatalf("running a digest that is not set up: %d", st)
	}
	for _, bad := range []map[string]any{{"category": src.ID, "days": 0}, {"category": src.ID, "days": 32}, {"category": 999999999999, "days": 7}} {
		if st, _ := admin.do("PUT", nlPath+"/digest", bad); st != 400 {
			t.Fatalf("a digest %v: %d", bad, st)
		}
	}
	var set struct {
		Until string `json:"until"`
	}
	admin.must("PUT", nlPath+"/digest", map[string]any{"category": src.ID, "days": 7}, &set, 200)
	if until, err := time.Parse(time.RFC3339, set.Until); err != nil || until.Before(time.Now().AddDate(0, 0, 80)) {
		t.Fatalf("the mandate of the digest lasts until %q", set.Until)
	}
	if d := settings(); d.Category != src.ID || d.Days != 7 || d.Until != set.Until || d.Error != "" {
		t.Fatalf("the digest in the settings: %+v", d)
	}
	if ms := mandates(); len(ms) != 1 {
		t.Fatalf("the mandate of the digest: %v", ms)
	}
	// set up again: the mandate is renewed, not added
	admin.must("PUT", nlPath+"/digest", map[string]any{"category": src.ID, "days": 7}, &set, 200)
	if ms := mandates(); len(ms) != 1 {
		t.Fatalf("the mandate after setting it up again: %v", ms)
	}
	// nothing new yet (the page from before does not count, nor a change)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", old.ID), map[string]any{"lang": "en", "title": "Before changed " + stamp,
		"body": map[string]string{"format": "markdown", "source": "y"}}, nil, 200)
	if run() {
		t.Fatal("an issue without new pages")
	}
	// the job is not due yet: its days have not passed
	var job struct {
		Summary string `json:"summary"`
		Error   string `json:"error"`
	}
	for {
		st, b := admin.do("POST", "/api/v1/admin/plugins/sdk/pro.newsletter/jobs/digest/run", map[string]bool{"dry_run": true, "wait": true})
		if st == 409 {
			time.Sleep(500 * time.Millisecond)
			continue
		}
		if st != 200 || json.Unmarshal(b, &job) != nil || job.Error != "" || !strings.Contains(job.Summary, "digests due") {
			t.Fatalf("the job: %d %s", st, b)
		}
		break
	}

	// new pages: one issue lists them as links, a title stays text
	first := page("Spring " + stamp)
	second := page("[Trick](https://example.com) " + stamp)
	if !run() {
		t.Fatal("no issue from new pages")
	}
	var made []issue
	for _, i := range issues() {
		if i.Element != 0 && strings.HasPrefix(i.Subject, "New since ") {
			made = append(made, i)
		}
	}
	if len(made) != 1 || made[0].State != "draft" {
		t.Fatalf("the issues from the wiki: %+v", made)
	}
	var body struct {
		Body struct {
			Source string `json:"source"`
		} `json:"body"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?edit=1", made[0].Element), nil, &body, 200)
	// each page a link with the beginning of its text, the oldest first
	one := fmt.Sprintf("- [Spring %s](/e/%d)\n\n  Text of Spring %s\n\n", stamp, first, stamp)
	two := fmt.Sprintf("- [\\[Trick\\]\\(https\\://example\\.com\\) %s](/e/%d)\n", stamp, second)
	if src := body.Body.Source; !strings.HasPrefix(src, one+two) || strings.Count(src, "\n- ") != 1 {
		t.Fatalf("the issue from the wiki:\n%s\nwants to begin with\n%s", src, one+two)
	}
	// listed once: the next run finds nothing new
	if run() {
		t.Fatal("the same pages again")
	}

	// the person revokes the mandate: it stops and says why
	ms := mandates()
	if len(ms) != 1 {
		t.Fatalf("the mandate: %v", ms)
	}
	admin.must("DELETE", "/api/v1/me/mandates/"+ms[0], nil, nil, 204)
	page("Later " + stamp)
	if st, _ := admin.do("POST", nlPath+"/digest/run", nil); st != 409 {
		t.Fatalf("a digest without its mandate: %d", st)
	}
	if d := settings(); !strings.Contains(d.Error, "mandate") {
		t.Fatalf("why it stopped: %+v", d)
	}
	// set up again, it goes on from where it stopped
	admin.must("PUT", nlPath+"/digest", map[string]any{"category": src.ID, "days": 7}, nil, 200)
	if d := settings(); d.Error != "" {
		t.Fatalf("set up again: %+v", d)
	}
	if !run() {
		t.Fatal("the page from while it stopped")
	}

	// stopped: the mandate is revoked, the issues stay
	admin.must("DELETE", nlPath+"/digest", nil, nil, 204)
	if st, _ := admin.do("DELETE", nlPath+"/digest", nil); st != 409 {
		t.Fatalf("stopping twice: %d", st)
	}
	if ms := mandates(); len(ms) != 0 {
		t.Fatalf("the mandate after stopping: %v", ms)
	}
	if d := settings(); d.Category != 0 {
		t.Fatalf("stopped: %+v", d)
	}
	if n := len(issues()); n < 2 {
		t.Fatalf("the issues after stopping: %d", n)
	}
}

// TestNewsletterPreferences: the page of one's subscriptions. Each issue
// of a newsletter that names the page links to it with a token of the
// contact's address; a guest with that link sees the newsletters of the
// address, leaves one at once and asks to receive it again with a new
// consent (the e-mail with the link to confirm). A token the plugin did
// not make names nothing.
func TestNewsletterPreferences(t *testing.T) {
	admin := signIn(t, os.Getenv("EWIKI_PRO_ADMIN"), os.Getenv("EWIKI_PRO_PASSWORD"))
	stamp := fmt.Sprint(time.Now().UnixNano())
	type ref struct {
		ID int64 `json:"id"`
	}
	var cat, open, prefs, plain, one, two ref
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Subscriptions " + stamp}}, &cat, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open subscriptions " + stamp}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "My subscriptions " + stamp,
		"body": map[string]string{"format": "markdown", "source": "::pro.newsletter.preferences\n"}}, &prefs, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "No block " + stamp,
		"body": map[string]string{"format": "markdown", "source": "Nothing here."}}, &plain, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Garden news " + stamp, "text": "Plants."}, &one, 201)
	admin.must("POST", fmt.Sprintf("%s/newsletters?category=%d", x, cat.ID), map[string]string{"title": "Kitchen news " + stamp, "text": "Food."}, &two, 201)
	onePath, twoPath := fmt.Sprintf("%s/newsletters/%d", x, one.ID), fmt.Sprintf("%s/newsletters/%d", x, two.ID)
	reader := "prefs" + stamp + "@example.com"
	for _, p := range []string{onePath, twoPath} {
		admin.must("POST", p+"/contacts", map[string]any{"address": reader, "consent": true}, nil, 201)
	}
	admin.must("PUT", "/api/v1/admin/plugins/sdk/pro.newsletter/options", map[string]any{"mail_bulk": true, "mail_external": true}, nil, 200)
	// the page: one the person may see, with the block
	for _, bad := range []int64{plain.ID, 999999999} {
		if st, _ := admin.do("PUT", onePath+"/settings", map[string]any{"preferences_page": bad}); st != 400 {
			t.Fatalf("a page of subscriptions %d: %d", bad, st)
		}
	}
	admin.must("PUT", onePath+"/settings", map[string]any{"preferences_page": prefs.ID}, nil, 204)
	var set struct {
		PreferencesPage int64 `json:"preferences_page"`
	}
	admin.must("GET", onePath+"/settings", nil, &set, 200)
	if set.PreferencesPage != prefs.ID {
		t.Fatalf("the setting: %+v", set)
	}
	// an issue links to the page, with the token of the address
	var is ref
	admin.must("POST", onePath+"/issues", map[string]string{"subject": "Seeds " + stamp, "body": "Sow now."}, &is, 201)
	admin.must("POST", fmt.Sprintf("%s/issues/%d/send", onePath, is.ID), nil, nil, 200)
	link := mailFind(t, reader, regexp.MustCompile(fmt.Sprintf(`/e/%d\?t=[A-Za-z0-9_-]{43}`, prefs.ID)))
	token := link[strings.Index(link, "?t=")+3:]

	g := guest(t)
	type node struct {
		Kind     string            `json:"kind"`
		Text     map[string]string `json:"text"`
		Action   string            `json:"action"`
		Params   map[string]string `json:"params"`
		Children []node            `json:"children"`
	}
	view := func(tok string) (texts []string, buttons map[string][]string) {
		t.Helper()
		params := fmt.Sprintf(`{"element": %d, "index": 1, "token": %q}`, prefs.ID, tok)
		if tok == "" {
			params = fmt.Sprintf(`{"element": %d, "index": 1}`, prefs.ID)
		}
		var v struct {
			Tree node `json:"tree"`
		}
		g.must("GET", "/api/v1/plugins/views/pro.newsletter/preferences?lang=en&params="+url.QueryEscape(params), nil, &v, 200)
		buttons = map[string][]string{}
		for _, c := range v.Tree.Children {
			if c.Action != "" {
				if c.Params["token"] != tok {
					t.Fatalf("a button without the token: %+v", c)
				}
				buttons[c.Action] = append(buttons[c.Action], c.Params["newsletter"])
			}
			if c.Text["en"] != "" {
				texts = append(texts, c.Text["en"])
			}
		}
		return texts, buttons
	}
	has := func(texts []string, want string) bool {
		for _, s := range texts {
			if strings.Contains(s, want) {
				return true
			}
		}
		return false
	}
	// without a token or with one the plugin did not make: how to get here
	if texts, buttons := view(""); len(buttons) != 0 || !has(texts, "Open this page with the link") {
		t.Fatalf("the page without a token: %v %v", texts, buttons)
	}
	if texts, buttons := view(strings.Repeat("A", 43)); len(buttons) != 0 || !has(texts, "Open this page with the link") {
		t.Fatalf("the page with a wrong token: %v %v", texts, buttons)
	}
	oneID, twoID := fmt.Sprint(one.ID), fmt.Sprint(two.ID)
	texts, buttons := view(token)
	if !has(texts, "Garden news "+stamp+": you receive it.") || !has(texts, "Kitchen news "+stamp+": you receive it.") ||
		len(buttons["pro.newsletter.preferences.leave"]) != 2 || len(buttons["pro.newsletter.preferences.join"]) != 0 {
		t.Fatalf("the page with the token: %v %v", texts, buttons)
	}
	active := func(p string) int {
		var list struct {
			Active int `json:"active"`
		}
		admin.must("GET", p+"/contacts", nil, &list, 200)
		return list.Active
	}
	// leaving works at once
	if st, _ := g.do("POST", x+"/preferences/leave", map[string]string{"newsletter": oneID, "token": strings.Repeat("A", 43)}); st != 404 {
		t.Fatalf("leaving with a wrong token: %d", st)
	}
	g.must("POST", x+"/preferences/leave", map[string]string{"newsletter": oneID, "token": token}, nil, 204)
	if st, _ := g.do("POST", x+"/preferences/leave", map[string]string{"newsletter": oneID, "token": token}); st != 404 {
		t.Fatalf("leaving twice: %d", st)
	}
	if active(onePath) != 0 || active(twoPath) != 1 {
		t.Fatalf("after leaving: %d %d", active(onePath), active(twoPath))
	}
	texts, buttons = view(token)
	if !has(texts, "Garden news "+stamp+": you left it.") || fmt.Sprint(buttons["pro.newsletter.preferences.join"]) != "["+oneID+"]" ||
		fmt.Sprint(buttons["pro.newsletter.preferences.leave"]) != "["+twoID+"]" {
		t.Fatalf("the page after leaving: %v %v", texts, buttons)
	}
	// joining again: a new consent with the link of an e-mail
	if st, _ := g.do("POST", x+"/preferences/join", map[string]string{"newsletter": twoID, "token": token}); st != 404 {
		t.Fatalf("joining a newsletter one did not leave: %d", st)
	}
	g.must("POST", x+"/preferences/join", map[string]string{"newsletter": oneID, "token": token}, nil, 202)
	mailFind(t, reader, regexp.MustCompile(`Please confirm: Garden news `+stamp))
	if texts, _ := view(token); !has(texts, "Garden news "+stamp+": waiting for your confirmation") || active(onePath) != 0 {
		t.Fatalf("the page after asking to join: %v", texts)
	}
	// after leaving everything the wiki keeps no address: no joining here
	g.must("POST", x+"/preferences/leave", map[string]string{"newsletter": oneID, "token": token}, nil, 204)
	g.must("POST", x+"/preferences/leave", map[string]string{"newsletter": twoID, "token": token}, nil, 204)
	texts, buttons = view(token)
	if len(buttons) != 0 || !has(texts, "sign up on its page") {
		t.Fatalf("the page after leaving everything: %v %v", texts, buttons)
	}
}
