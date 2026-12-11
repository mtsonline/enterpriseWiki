package server_test

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// hiddenMailRe finds an encoded address and an address shown for robots.
var hiddenMailRe = regexp.MustCompile(`data-ew-mail="([A-Za-z0-9+/=]+)"|([A-Za-z0-9._%+\-]+) \(at\) ([A-Za-z0-9.\-]+)`)

// revealMails puts the hidden e-mail addresses of HTML back as plain text,
// as the browser does. Tests of who may see an address check the revealed
// HTML, so an address that is only encoded still counts as visible.
func revealMails(t *testing.T, h string) string {
	t.Helper()
	return hiddenMailRe.ReplaceAllStringFunc(h, func(m string) string {
		p := hiddenMailRe.FindStringSubmatch(m)
		if p[1] == "" {
			return p[2] + "@" + p[3]
		}
		b, err := base64.StdEncoding.DecodeString(p[1])
		if err != nil {
			t.Fatalf("encoded address %q: %v", p[1], err)
		}
		r := []rune(string(b))
		for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
			r[i], r[j] = r[j], r[i]
		}
		return m + ` data-revealed="` + string(r) + `"`
	})
}

// TestHiddenMails: e-mail addresses in pages, in the page for guests and in
// feeds are not readable for robots; the setting ui.plain_emails shows them.
func TestHiddenMails(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var pub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Contact"}}, &pub, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", pub.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d", pub.ID), map[string]any{"feed": "on"}, nil, 200)
	var el elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": pub.ID, "type": "core.html", "title": "Contact us",
		"body": htmlBody(`<p>Write to <a href="mailto:office@example.com">the office</a> or to desk@example.com.</p>`)}, &el, 201)
	page := func() string {
		var v struct {
			HTML string `json:"html"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, &v, 200)
		return v.HTML
	}
	if h := page(); strings.Contains(h, "office@example.com") || strings.Contains(h, "desk@example.com") || !strings.Contains(h, "desk (at) example.com") || !strings.Contains(h, "data-ew-mail=") {
		t.Fatalf("page: %s", h)
	}
	guest := e.client()
	if body, _ := e.guestPage(fmt.Sprintf("/e/%d", el.ID), ""); strings.Contains(body, "@example.com") {
		t.Fatalf("page for guests: %s", body)
	}
	if _, body := guest.raw(fmt.Sprintf("/api/v1/feeds/categories/%d?content=1", pub.ID), nil); strings.Contains(body, "@example.com") || !strings.Contains(body, "desk (at) example.com") {
		t.Fatalf("feed: %s", body)
	}
	// switched off: as written
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"ui": map[string]any{"plain_emails": true}}, nil, 200)
	if h := page(); !strings.Contains(h, `href="mailto:office@example.com"`) || !strings.Contains(h, "desk@example.com") {
		t.Fatalf("plain: %s", h)
	}
}
