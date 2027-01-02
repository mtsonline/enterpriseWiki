package app

import (
	"encoding/base64"
	"errors"
	"slices"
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
		"no recipients":             func(m *outboxMail) { m.People = nil },
		"too many people":           func(m *outboxMail) { m.People = make([]int64, 1001) },
		"subject with a line":       func(m *outboxMail) { m.Subject = map[string]string{"en": "a\r\nBcc: x@example.com"} },
		"empty subject":             func(m *outboxMail) { m.Subject = map[string]string{"en": ""} },
		"no body":                   func(m *outboxMail) { m.Body = map[string]string{} },
		"long body":                 func(m *outboxMail) { m.Body = map[string]string{"en": strings.Repeat("x", 20001)} },
		"site":                      func(m *outboxMail) { m.Site = "../main" },
		"preview text without HTML": func(m *outboxMail) { m.Preheader = map[string]string{"en": "P"} },
		"preview text of two lines": func(m *outboxMail) {
			m.HTML, m.Preheader = map[string]string{"en": "<p>x</p>"}, map[string]string{"en": "a\nb"}
		},
		"long preview text": func(m *outboxMail) {
			m.HTML, m.Preheader = map[string]string{"en": "<p>x</p>"}, map[string]string{"en": strings.Repeat("x", 201)}
		},
		"preview text of no language": func(m *outboxMail) {
			m.HTML, m.Preheader = map[string]string{"en": "<p>x</p>"}, map[string]string{"x!": "P"}
		},
	} {
		m := ok
		change(&m)
		if err := checkMail(m, config.SDKPluginOptions{MailHTML: true}); !errors.Is(err, plugindb.ErrInvalid) {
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

// TestMailPictures: the pictures of an e-mail are checked again in the
// wiki: only with HTML allowed, a set that is gone fails the entry, each
// picture is what its type says (no SVG), within count and size; a file a
// plugin hands in as attachment never names a kept file or a Content-ID.
func TestMailPictures(t *testing.T) {
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	on := config.SDKPluginOptions{MailHTML: true}
	good := []plugindb.Image{{CID: "logo@example.com", ContentType: "image/png", Data: png}}
	got, err := mailPictures("k", true, good, on, 1<<20)
	if err != nil || len(got) != 1 || got[0].ContentID != "logo@example.com" || got[0].Name != "logo.png" {
		t.Fatalf("a picture: %+v %v", got, err)
	}
	if got, err := mailPictures("", true, nil, on, 1<<20); err != nil || got != nil {
		t.Fatalf("no pictures: %v %v", got, err)
	}
	for name, c := range map[string]struct {
		html   bool
		opts   config.SDKPluginOptions
		images []plugindb.Image
		max    int
	}{
		"not allowed":  {true, config.SDKPluginOptions{}, good, 1 << 20},
		"no html part": {false, on, good, 1 << 20},
		"gone":         {true, on, nil, 1 << 20},
		"too large":    {true, on, good, 10},
		"not a png":    {true, on, []plugindb.Image{{CID: "a@example.com", ContentType: "image/png", Data: []byte("<svg onload=alert(1)>")}}, 1 << 20},
		"svg":          {true, on, []plugindb.Image{{CID: "a@example.com", ContentType: "image/svg+xml", Data: []byte("<svg/>")}}, 1 << 20},
		"bad cid":      {true, on, []plugindb.Image{{CID: "a>", ContentType: "image/png", Data: png}}, 1 << 20},
		"too many":     {true, on, slices.Repeat(good, 31), 1 << 30},
	} {
		if _, err := mailPictures("k", c.html, c.images, c.opts, c.max); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	base := outboxMail{Site: "main", People: []int64{1}, Subject: map[string]string{"en": "S"}, Body: map[string]string{"en": "x"}}
	all := config.SDKPluginOptions{MailAttachments: true}
	for name, a := range map[string]mail.Attachment{
		"a kept file": {Name: "a.png", ContentType: "image/png", Hash: strings.Repeat("a", 64)},
		"a picture":   {Name: "a.png", ContentType: "image/png", Data: png, ContentID: "a@example.com"},
	} {
		m := base
		m.Attachments = []mail.Attachment{a}
		if err := checkMail(m, all); err == nil {
			t.Errorf("%s as attachment: accepted", name)
		}
	}
}
