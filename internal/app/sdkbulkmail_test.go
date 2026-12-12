package app

import (
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestFillBulk: the values of a recipient go into the texts; in HTML
// every value is escaped, so a value cannot add markup or a link.
func TestFillBulk(t *testing.T) {
	r := bulkRecipient{Address: "ana@example.com", Subscription: 7, Vars: map[string]string{"name": `<a href="https://evil.example.com">Ana</a>`}}
	leave := "https://wiki.example.com/api/v1/mail/unsubscribe/acme.news/7/" + strings.Repeat("a", 32)
	text := fillBulk("Hi {{var.name}} ({{email}}). Leave: {{unsubscribe_url}} {{unknown}}", r, leave, false)
	if text != `Hi <a href="https://evil.example.com">Ana</a> (ana@example.com). Leave: `+leave+" {{unknown}}" {
		t.Fatalf("text: %s", text)
	}
	html := fillBulk("<p>Hi {{var.name}}</p><a href=\"{{unsubscribe_url}}\">leave</a>", r, leave, true)
	if strings.Contains(html, "evil.example.com\">") || !strings.Contains(html, "&lt;a href=&#34;https://evil.example.com&#34;&gt;") {
		t.Fatalf("html: %s", html)
	}
	// a value is put in once: a placeholder inside a value stays text
	r.Vars["name"] = "{{unsubscribe_url}}"
	if got := fillBulk("{{var.name}}", r, leave, false); got != "{{unsubscribe_url}}" {
		t.Fatalf("placeholder in a value: %s", got)
	}
}

// TestCheckBulkMail: list mail only with the switch, HTML only with its
// own, every text with the address to leave, within the portion.
func TestCheckBulkMail(t *testing.T) {
	ok := outboxBulkMail{Site: "main", Recipients: []bulkRecipient{{Address: "ana@example.com", Subscription: 1}},
		Subject: map[string]string{"en": "News"}, Body: map[string]string{"en": "Hi. " + unsubscribePlaceholder}}
	on := config.SDKPluginOptions{MailBulk: true}
	if err := checkBulkMail(ok, on, 10); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(m *outboxBulkMail, o *config.SDKPluginOptions, portion *int){
		"switch off": func(_ *outboxBulkMail, o *config.SDKPluginOptions, _ *int) { o.MailBulk = false },
		"html not allowed": func(m *outboxBulkMail, _ *config.SDKPluginOptions, _ *int) {
			m.HTML = map[string]string{"en": unsubscribePlaceholder}
		},
		"no leave in text": func(m *outboxBulkMail, _ *config.SDKPluginOptions, _ *int) { m.Body = map[string]string{"en": "Hi"} },
		"no leave in html": func(m *outboxBulkMail, o *config.SDKPluginOptions, _ *int) {
			o.MailHTML = true
			m.HTML = map[string]string{"en": "<p>Hi</p>"}
		},
		"too many":        func(_ *outboxBulkMail, _ *config.SDKPluginOptions, p *int) { *p = 0 },
		"no subscription": func(m *outboxBulkMail, _ *config.SDKPluginOptions, _ *int) { m.Recipients[0].Subscription = 0 },
		"display name": func(m *outboxBulkMail, _ *config.SDKPluginOptions, _ *int) {
			m.Recipients[0].Address = "Ana <ana@example.com>"
		},
		"subject lines": func(m *outboxBulkMail, _ *config.SDKPluginOptions, _ *int) {
			m.Subject = map[string]string{"en": "a\r\nBcc: x@example.com"}
		},
		"value lines": func(m *outboxBulkMail, _ *config.SDKPluginOptions, _ *int) {
			m.Recipients[0].Vars = map[string]string{"name": "a\nb"}
		},
		"value name": func(m *outboxBulkMail, _ *config.SDKPluginOptions, _ *int) {
			m.Recipients[0].Vars = map[string]string{"Name!": "a"}
		},
	}
	for name, change := range bad {
		m, o, portion := ok, on, 10
		m.Recipients = []bulkRecipient{ok.Recipients[0]}
		change(&m, &o, &portion)
		if err := checkBulkMail(m, o, portion); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
