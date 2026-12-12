package server_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestNewsletter: a newsletter goes to its audience in the wiki and to
// external contacts who signed up and confirmed (double opt-in). Sign-up
// tells nobody who is subscribed; confirming needs the token of the mail;
// every recipient gets one message of their own with a one-click
// unsubscribe (RFC 8058); unsubscribing ends all further issues, also for
// people of the wiki. Drafts change, sent issues stay; the permissions
// manage, write and send are separate.
func TestNewsletter(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	users := map[string]int64{}
	for _, n := range []string{"ann", "bob", "wri"} {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Passw0rd!Passw0rd", "display_name": n, "email": n + "@example.com"}, &u, 201)
		users[n] = u.ID
	}
	var role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Writers", "permissions": []string{"content.newsletter.write"}}, &role, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", users["wri"]), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	wri := e.client()
	wri.login("wri", "Passw0rd!Passw0rd")
	ann := e.client()
	ann.login("ann", "Passw0rd!Passw0rd")
	ann.must("GET", "/api/v1/x/content.newsletter/lists", nil, nil, 403)

	type list struct {
		ID             int64 `json:"id"`
		ConsentVersion int   `json:"consent_version"`
	}
	var l list
	// public sign-up needs a consent text
	admin.must("POST", "/api/v1/x/content.newsletter/lists", map[string]any{"name": "News", "public_signup": true}, nil, 400)
	wri.must("POST", "/api/v1/x/content.newsletter/lists", map[string]any{"name": "News"}, nil, 403)
	admin.must("POST", "/api/v1/x/content.newsletter/lists", map[string]any{"name": "News", "from_name": "Example Team", "public_signup": true,
		"consent":  map[string]string{"en": "I want the news.", "de": "Ich möchte die Neuigkeiten."},
		"audience": []map[string]any{{"type": "user", "id": users["ann"]}, {"type": "user", "id": users["bob"]}}}, &l, 201)
	base := fmt.Sprintf("/api/v1/x/content.newsletter/lists/%d", l.ID)

	// sign-up without an account
	guest := e.client()
	if code := guest.do("POST", base+"/subscribe", map[string]any{"email": "ext@example.com", "consent": false}, nil); code != 400 {
		t.Fatalf("sign-up without consent: %d", code)
	}
	guest.must("POST", base+"/subscribe", map[string]any{"email": "ext@example.com", "name": "Ext", "consent": true, "lang": "de"}, nil, 202)
	mails := func(to string) []string {
		t.Helper()
		rows, err := e.app.DB.Query(ctx, `SELECT body_text FROM mail_outbox WHERE $1 = ANY(to_addrs) ORDER BY id`, to)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			out = append(out, s)
		}
		return out
	}
	got := mails("ext@example.com")
	if len(got) != 1 || !strings.Contains(got[0], "Newsletter „News“") {
		t.Fatalf("confirmation mail: %q", got)
	}
	token := regexp.MustCompile(`/app/newsletter/confirm\?token=([0-9a-f]{64})`).FindStringSubmatch(got[0])
	if token == nil {
		t.Fatalf("no confirmation link: %q", got[0])
	}
	// asking again soon sends nothing more; the answer is the same
	guest.must("POST", base+"/subscribe", map[string]any{"email": "EXT@example.com", "consent": true}, nil, 202)
	if n := len(mails("ext@example.com")); n != 1 {
		t.Fatalf("mails after a second sign-up: %d", n)
	}
	// a list without public sign-up is not found
	var private list
	admin.must("POST", "/api/v1/x/content.newsletter/lists", map[string]any{"name": "Internal", "audience": []map[string]any{{"type": "user", "id": users["ann"]}}}, &private, 201)
	guest.must("POST", fmt.Sprintf("/api/v1/x/content.newsletter/lists/%d/subscribe", private.ID), map[string]any{"email": "x@example.com", "consent": true}, nil, 404)
	// confirming needs the right token, once
	guest.must("POST", "/api/v1/x/content.newsletter/confirm", map[string]any{"token": strings.Repeat("0", 64)}, nil, 404)
	var conf struct {
		Newsletter string `json:"newsletter"`
	}
	guest.must("POST", "/api/v1/x/content.newsletter/confirm", map[string]any{"token": token[1]}, &conf, 200)
	if conf.Newsletter != "News" {
		t.Fatalf("confirmed: %+v", conf)
	}
	guest.must("POST", "/api/v1/x/content.newsletter/confirm", map[string]any{"token": token[1]}, nil, 404)
	var contacts struct {
		Contacts []struct {
			Email          string `json:"email"`
			Status         string `json:"status"`
			ConsentVersion int    `json:"consent_version"`
		} `json:"contacts"`
	}
	wri.must("GET", base+"/contacts", nil, nil, 403)
	admin.must("GET", base+"/contacts", nil, &contacts, 200)
	if len(contacts.Contacts) != 1 || contacts.Contacts[0].Status != "confirmed" || contacts.Contacts[0].ConsentVersion != 1 {
		t.Fatalf("contacts: %+v", contacts)
	}

	// an issue: written by the writer, tried, changed; sending needs "send"
	var issue struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	wri.must("POST", base+"/issues", map[string]any{"subject": "Hello", "body": map[string]any{"format": "html", "source": `<p>See <a href="/e/1">the page</a> <script>x()</script></p>`}}, &issue, 201)
	ipath := fmt.Sprintf("/api/v1/x/content.newsletter/issues/%d", issue.ID)
	wri.must("POST", ipath+"/test", nil, nil, 202)
	if got := mails("wri@example.com"); len(got) != 1 {
		t.Fatalf("test mail: %q", got)
	}
	wri.must("PUT", ipath, map[string]any{"subject": "Hello everybody", "body": map[string]any{"format": "markdown", "source": "See [the page](/e/1)"}}, nil, 200)
	wri.must("POST", ipath+"/send", nil, nil, 403)
	admin.must("POST", ipath+"/send", nil, &issue, 202)
	if issue.Status != "sending" {
		t.Fatalf("status: %+v", issue)
	}
	wri.must("PUT", ipath, map[string]any{"subject": "Too late", "body": map[string]any{"source": "x"}}, nil, 409)
	admin.must("POST", ipath+"/send", nil, nil, 409)
	if err := e.app.Workers.RunOnce(ctx, "content.newsletter.send"); err != nil {
		t.Fatal(err)
	}
	// one message per recipient, each with its own unsubscribe address
	var rows []struct{ to, unsub, html string }
	r, err := e.app.DB.Query(ctx, `SELECT to_addrs[1], list_unsubscribe, body_html FROM mail_outbox WHERE ref=$1 ORDER BY to_addrs[1]`, fmt.Sprintf("newsletter-issue:%d", issue.ID))
	if err != nil {
		t.Fatal(err)
	}
	for r.Next() {
		var x struct{ to, unsub, html string }
		_ = r.Scan(&x.to, &x.unsub, &x.html)
		rows = append(rows, x)
	}
	r.Close()
	var tos []string
	for _, x := range rows {
		tos = append(tos, x.to)
	}
	if !slices.Equal(tos, []string{"ann@example.com", "bob@example.com", "ext@example.com"}) {
		t.Fatalf("recipients: %v", tos)
	}
	if rows[0].unsub == rows[1].unsub || !strings.Contains(rows[0].unsub, "/api/v1/x/content.newsletter/unsubscribe?") {
		t.Fatalf("unsubscribe addresses: %q %q", rows[0].unsub, rows[1].unsub)
	}
	if !strings.Contains(rows[0].html, `/e/1"`) || strings.Contains(rows[0].html, `href="/e/1"`) || strings.Contains(rows[0].html, "<script") {
		t.Fatalf("link in the issue: %s", rows[0].html)
	}
	var st struct {
		Issues []struct {
			Status     string `json:"status"`
			Recipients int    `json:"recipients"`
		} `json:"issues"`
	}
	if err := e.app.Workers.RunOnce(ctx, "content.newsletter.send"); err != nil {
		t.Fatal(err)
	}
	wri.must("GET", base+"/issues", nil, &st, 200)
	if st.Issues[0].Status != "sent" || st.Issues[0].Recipients != 3 {
		t.Fatalf("after sending: %+v", st)
	}
	wri.must("DELETE", ipath, nil, nil, 409) // a sent issue is kept

	// one-click unsubscribe of bob (as a mail program posts it): only with the right token
	u, _ := url.Parse(rows[1].unsub)
	q := u.Query()
	bad := url.Values{"l": q["l"], "h": q["h"], "t": {strings.Repeat("a", 64)}}
	guest.must("POST", "/api/v1/x/content.newsletter/unsubscribe?"+bad.Encode(), nil, nil, 404)
	req, _ := http.NewRequest("POST", e.srv.URL+u.Path+"?"+u.RawQuery, strings.NewReader("List-Unsubscribe=One-Click"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("one-click unsubscribe: %d", res.StatusCode)
	}
	// the external contact unsubscribes too: the contact is gone
	u2, _ := url.Parse(rows[2].unsub)
	guest.must("POST", "/api/v1/x/content.newsletter/unsubscribe?"+u2.RawQuery, nil, nil, 200)
	admin.must("GET", base+"/contacts", nil, &contacts, 200)
	if len(contacts.Contacts) != 0 {
		t.Fatalf("contacts after unsubscribing: %+v", contacts)
	}
	// the next issue reaches only ann
	wri.must("POST", base+"/issues", map[string]any{"subject": "Second", "body": map[string]any{"source": "Again"}}, &issue, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/x/content.newsletter/issues/%d/send", issue.ID), nil, nil, 202)
	if err := e.app.Workers.RunOnce(ctx, "content.newsletter.send"); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = e.app.DB.QueryRow(ctx, `SELECT count(*) FROM mail_outbox WHERE ref=$1`, fmt.Sprintf("newsletter-issue:%d", issue.ID)).Scan(&n)
	if n != 1 || len(mails("bob@example.com")) != 1 {
		t.Fatalf("second issue: %d messages, bob has %d", n, len(mails("bob@example.com")))
	}
	// a new consent text gets a new version
	admin.must("PUT", base, map[string]any{"name": "News", "public_signup": true, "consent": map[string]string{"en": "New text."}}, &l, 200)
	if l.ConsentVersion != 2 {
		t.Fatalf("consent version: %d", l.ConsentVersion)
	}
	admin.must("DELETE", base, nil, nil, 204)
	guest.must("POST", base+"/subscribe", map[string]any{"email": "ext@example.com", "consent": true}, nil, 404)
}

// TestNewsletterDemo: the demo has a newsletter for the staff with a
// draft, and its page shows the block to sign up.
func TestNewsletterDemo(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/demo", nil, nil, 200)
	var lists struct {
		Lists []struct {
			ID           int64 `json:"id"`
			PublicSignup bool  `json:"public_signup"`
		} `json:"lists"`
	}
	admin.must("GET", "/api/v1/x/content.newsletter/lists", nil, &lists, 200)
	if len(lists.Lists) != 1 || !lists.Lists[0].PublicSignup {
		t.Fatalf("newsletter of the demo: %+v", lists)
	}
	var page struct {
		HTML string `json:"html"`
	}
	var id int64
	if err := e.app.DB.QueryRow(context.Background(), `SELECT e.id FROM elements e JOIN demo_objects o ON o.kind='element' AND o.ref=e.id::text
		WHERE e.titles->>'en' = 'Subscribe to the newsletter' OR e.titles->>'de' = 'Newsletter abonnieren' LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", id), nil, &page, 200)
	if !strings.Contains(page.HTML, `data-ew-widget="content.newsletter.signup"`) {
		t.Fatalf("page of the demo: %s", page.HTML)
	}
	// sent by the browser alone (before the application started), the
	// address must never end up in the URL: a POST, and the button waits
	// for the application
	if !strings.Contains(page.HTML, `<form class="ewnl-signup" method="post"`) || !strings.Contains(page.HTML, `type="submit" disabled`) {
		t.Fatalf("the sign-up form works without the application: %s", page.HTML)
	}
}
