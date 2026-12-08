package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/plugindb"
)

// TestCheckAuditEntry: the wiki checks an audit entry of a plugin's
// outbox again; the plugin's database is not trusted.
func TestCheckAuditEntry(t *testing.T) {
	ok := map[string]any{"author": "a"}
	if err := checkAuditEntry("example.notes", "main", "example.notes.note.add", "note", ok); err != nil {
		t.Fatal(err)
	}
	bad := []struct {
		site, action, typ string
		detail            map[string]any
	}{
		{"main", "page.delete", "note", ok},                    // a core action
		{"main", "example.notesx.add", "note", ok},             // another plugin's namespace
		{"main", "example.notes", "note", ok},                  // no action after the prefix
		{"main", "other.plugin.example.notes.add", "note", ok}, // the id inside, not in front
		{"Main", "example.notes.note.add", "note", ok},         // not a site name
		{"main", "example.notes.note.add", "Note!", ok},        // entity type
		{"main", "example.notes.note.add", "note", map[string]any{"api_token": "x"}},
		{"main", "example.notes.note.add", "note", map[string]any{"signing_key": "x"}},
		{"main", "example.notes.note.add", "note", map[string]any{"Password": "x"}},
		{"main", "example.notes.note.add", "note", map[string]any{"plugin": "core"}},
	}
	for _, b := range bad {
		if err := checkAuditEntry("example.notes", b.site, b.action, b.typ, b.detail); !errors.Is(err, plugindb.ErrInvalid) {
			t.Errorf("%+v: %v", b, err)
		}
	}
}

// TestCheckNotification: the wiki checks a notification of a plugin's
// outbox again: the kind of the plugin, recipients, texts, a link inside
// the wiki, an object of the wiki.
func TestCheckNotification(t *testing.T) {
	mail.RegisterKindText("example.notes.for_you", map[string]string{"en": "A note for you"}, false)
	// a registered kind of another plugin: refused for its namespace alone
	mail.RegisterKindText("example.other.for_you", map[string]string{"en": "Another plugin's kind"}, false)
	link, kind, id := "/c/5", "category", int64(5)
	ok := outboxNotification{Site: "main", Kind: "example.notes.for_you", People: []int64{3}, Title: map[string]string{"en": "T"},
		Body: map[string]string{"en": ""}, Link: &link, ObjectKind: &kind, ObjectID: &id}
	if err := checkNotification("example.notes", ok); err != nil {
		t.Fatal(err)
	}
	str := func(s string) *string { return &s }
	num := func(n int64) *int64 { return &n }
	for name, change := range map[string]func(n *outboxNotification){
		"kind of another plugin": func(n *outboxNotification) { n.Kind = "example.other.for_you" },
		"unregistered kind":      func(n *outboxNotification) { n.Kind = "example.notes.unknown" },
		"no recipients":          func(n *outboxNotification) { n.People = nil },
		"too many groups":        func(n *outboxNotification) { n.Groups = make([]int64, 101) },
		"no title":               func(n *outboxNotification) { n.Title = map[string]string{} },
		"empty title":            func(n *outboxNotification) { n.Title = map[string]string{"en": ""} },
		"long title":             func(n *outboxNotification) { n.Title = map[string]string{"en": strings.Repeat("ä", 201)} },
		"long body":              func(n *outboxNotification) { n.Body = map[string]string{"en": strings.Repeat("x", 2001)} },
		"link outside":           func(n *outboxNotification) { n.Link = str("https://example.com") },
		"link of another host":   func(n *outboxNotification) { n.Link = str("//example.com/x") },
		"link with backslash":    func(n *outboxNotification) { n.Link = str("/\\example.com") },
		"link with space":        func(n *outboxNotification) { n.Link = str("/a b") },
		"object of another kind": func(n *outboxNotification) { n.ObjectKind = str("user") },
		"object without id":      func(n *outboxNotification) { n.ObjectID = nil },
		"object id 0":            func(n *outboxNotification) { n.ObjectID = num(0) },
		"site":                   func(n *outboxNotification) { n.Site = "Main" },
	} {
		n := ok
		change(&n)
		if err := checkNotification("example.notes", n); !errors.Is(err, plugindb.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := pickLang(map[string]string{"de": "Hallo", "fr": "Salut"}, "it"); got != "Hallo" {
		t.Fatalf("no English: %q", got)
	}
	if got := pickLang(map[string]string{"de": "Hallo", "en": "Hello"}, "it"); got != "Hello" {
		t.Fatalf("English: %q", got)
	}
}

// TestCheckMail: the wiki checks an e-mail of a plugin's outbox again.
func TestCheckMail(t *testing.T) {
	ok := outboxMail{Site: "main", People: []int64{3}, Subject: map[string]string{"en": "S"}, Body: map[string]string{"en": "Text"}}
	if err := checkMail(ok, config.SDKPluginOptions{}); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(m *outboxMail){
		"no recipients":       func(m *outboxMail) { m.People = nil },
		"too many people":     func(m *outboxMail) { m.People = make([]int64, 1001) },
		"subject with a line": func(m *outboxMail) { m.Subject = map[string]string{"en": "a\r\nBcc: x@example.com"} },
		"empty subject":       func(m *outboxMail) { m.Subject = map[string]string{"en": ""} },
		"no body":             func(m *outboxMail) { m.Body = map[string]string{} },
		"long body":           func(m *outboxMail) { m.Body = map[string]string{"en": strings.Repeat("x", 20001)} },
		"site":                func(m *outboxMail) { m.Site = "../main" },
	} {
		m := ok
		change(&m)
		if err := checkMail(m, config.SDKPluginOptions{}); !errors.Is(err, plugindb.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// what the administrator did not allow for the plugin fails at once
	file := []mail.Attachment{{Name: "a.pdf", ContentType: "application/pdf", Data: []byte("x")}}
	all := config.SDKPluginOptions{MailExternal: true, MailHTML: true, MailAttachments: true}
	for name, change := range map[string]func(m *outboxMail, o *config.SDKPluginOptions){
		"other address": func(m *outboxMail, o *config.SDKPluginOptions) {
			m.Addresses = []string{"x@example.com"}
			o.MailExternal = false
		},
		"HTML": func(m *outboxMail, o *config.SDKPluginOptions) {
			m.HTML = map[string]string{"en": "<p>x</p>"}
			o.MailHTML = false
		},
		"attachment": func(m *outboxMail, o *config.SDKPluginOptions) { m.Attachments = file; o.MailAttachments = false },
	} {
		m, o := ok, all
		change(&m, &o)
		if err := checkMail(m, o); !errors.Is(err, plugindb.ErrNotGranted) {
			t.Errorf("%s not allowed: %v", name, err)
		}
		if err := checkMail(m, all); err != nil {
			t.Errorf("%s allowed: %v", name, err)
		}
	}
	for _, bad := range []string{"Name <x@example.com>", "x@example.com, y@example.com", "x", "x@example.com\r\nBcc: y@example.com"} {
		m := ok
		m.Addresses = []string{bad}
		if err := checkMail(m, all); !errors.Is(err, plugindb.ErrInvalid) {
			t.Errorf("address %q: %v", bad, err)
		}
	}
	m := ok
	m.Attachments = make([]mail.Attachment, 11)
	for i := range m.Attachments {
		m.Attachments[i] = file[0]
	}
	if err := checkMail(m, all); !errors.Is(err, plugindb.ErrInvalid) {
		t.Errorf("11 attachments: %v", err)
	}
}
