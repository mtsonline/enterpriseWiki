package app

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	netmail "net/mail"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/plugindb"
)

// List mail of SDK plugins (ewiki_outbox.bulk_mail): one portion of a
// plugin's subscribers per outbox entry, one message per subscriber with
// the address to leave the list. The wiki builds that address itself
// (mail/unsubscribe.go), records who left and skips them here, so a
// plugin cannot keep writing to someone who left.

// bulkRecipient is one subscriber of a portion.
type bulkRecipient struct {
	Address      string            `json:"address"`
	Subscription int64             `json:"subscription"`
	Lang         string            `json:"lang"`
	Vars         map[string]string `json:"vars"`
}

// outboxBulkMail is the body of list mail in a plugin's outbox.
type outboxBulkMail struct {
	Site       string            `json:"site"`
	Recipients []bulkRecipient   `json:"recipients"`
	Subject    map[string]string `json:"subject"`
	Body       map[string]string `json:"body"`
	HTML       map[string]string `json:"html"`
	ImagesKey  string            `json:"images_key"`
	Preheader  map[string]string `json:"preheader"`
}

var (
	bulkVarName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
	bulkLang    = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$`)
)

// unsubscribePlaceholder must be in every text of list mail: each message
// shows how to leave the list, not only the header of mail programs.
const unsubscribePlaceholder = "{{unsubscribe_url}}"

// checkBulkMail checks list mail of a plugin's outbox again in the wiki,
// with the rules of ewiki_outbox.bulk_mail, the switches the administrator
// set for the plugin now (opts) and the size of a portion.
func checkBulkMail(m outboxBulkMail, opts config.SDKPluginOptions, portion int) error {
	switch {
	case !opts.MailBulk:
		return fmt.Errorf("list mail: %w", plugindb.ErrNotGranted)
	case m.HTML != nil && !opts.MailHTML:
		return fmt.Errorf("HTML in e-mails: %w", plugindb.ErrNotGranted)
	case !outboxSite.MatchString(m.Site):
		return fmt.Errorf("%w: site %q", plugindb.ErrInvalid, m.Site)
	case len(m.Recipients) == 0:
		return fmt.Errorf("%w: no recipients", plugindb.ErrInvalid)
	case len(m.Recipients) > portion:
		return fmt.Errorf("%w: %d recipients, more than %d (%s)", plugindb.ErrInvalid, len(m.Recipients), portion, limits.SDKBulkPortion)
	case len(m.Subject) == 0 || len(m.Body) == 0:
		return fmt.Errorf("%w: subject and body", plugindb.ErrInvalid)
	}
	for _, r := range m.Recipients {
		if p, err := netmail.ParseAddress(r.Address); err != nil || p.Address != r.Address || p.Name != "" || len(r.Address) > 254 {
			return fmt.Errorf("%w: %q is not a plain e-mail address", plugindb.ErrInvalid, r.Address)
		}
		if r.Subscription <= 0 || (r.Lang != "" && !bulkLang.MatchString(r.Lang)) || len(r.Vars) > 10 {
			return fmt.Errorf("%w: a recipient needs its subscription, a language and at most 10 values", plugindb.ErrInvalid)
		}
		for k, v := range r.Vars {
			if !bulkVarName.MatchString(k) || utf8.RuneCountInString(v) > 200 || strings.ContainsFunc(v, unicode.IsControl) {
				return fmt.Errorf("%w: a value is a name and a text of at most 200 characters on one line", plugindb.ErrInvalid)
			}
		}
	}
	for _, t := range m.Subject {
		if l := utf8.RuneCountInString(t); l == 0 || l > 200 || strings.ContainsFunc(t, unicode.IsControl) {
			return fmt.Errorf("%w: a subject of 1 to 200 characters on one line", plugindb.ErrInvalid)
		}
	}
	if err := checkPreheader(m.Preheader, m.HTML != nil); err != nil {
		return err
	}
	for _, texts := range []map[string]string{m.Body, m.HTML} {
		for _, t := range texts {
			if l := utf8.RuneCountInString(t); l == 0 || l > 20000 || !strings.Contains(t, unsubscribePlaceholder) {
				return fmt.Errorf("%w: a text of 1 to 20000 characters with %s", plugindb.ErrInvalid, unsubscribePlaceholder)
			}
		}
	}
	return nil
}

// fillBulk puts the values of one recipient into a text: the address, the
// address to leave the list and the plugin's values ({{var.name}}). In
// HTML (escape) every value is escaped first; unknown placeholders stay.
func fillBulk(text string, r bulkRecipient, leave string, escape bool) string {
	esc := func(s string) string {
		if escape {
			return html.EscapeString(s)
		}
		return s
	}
	pairs := []string{"{{email}}", esc(r.Address), unsubscribePlaceholder, esc(leave)}
	for k, v := range r.Vars {
		pairs = append(pairs, "{{var."+k+"}}", esc(v))
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// applyBulkMail sends one portion of list mail of a plugin, exactly once:
// a message per subscription that did not leave (and per address once),
// in the subscriber's language, with the address to leave the list in the
// text and, for an https wiki, in List-Unsubscribe.
func (in *Instance) applyBulkMail(ctx context.Context, pluginID string, e plugindb.Entry) error {
	if !in.pluginGranted(pluginID, "mail.send") {
		return fmt.Errorf("mail.send: %w", plugindb.ErrNotGranted)
	}
	var m outboxBulkMail
	if err := json.Unmarshal(e.Body, &m); err != nil {
		return fmt.Errorf("%w: %v", plugindb.ErrInvalid, err)
	}
	c := in.Config.Get()
	if err := checkBulkMail(m, c.Plugins.SDKOptions[pluginID], int(limits.Value(c, limits.SDKBulkPortion))); err != nil { // #nosec G115 -- at most 1000
		return err
	}
	a := in.Site(m.Site)
	if a == nil {
		return fmt.Errorf("the site %q is not open", m.Site)
	}
	pictures, err := mailPictures(m.ImagesKey, m.HTML != nil, e.Images, c.Plugins.SDKOptions[pluginID], int(limits.Bytes(c, limits.SDKMailImagesKB))) // #nosec G115 -- bounded limit
	if err != nil {
		return err
	}
	base := strings.TrimRight(c.Server.BaseURL, "/")
	https := strings.HasPrefix(base, "https://")
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		first, err := plugindb.TakeOnce(ctx, tx, pluginID, e.UID)
		if err != nil || !first {
			return err
		}
		subs := make([]int64, len(m.Recipients))
		for i, r := range m.Recipients {
			subs[i] = r.Subscription
		}
		left, err := mail.Unsubscribed(ctx, tx, pluginID, subs)
		if err != nil {
			return err
		}
		pathOf, err := a.Mail.UnsubscribePaths(ctx, pluginID)
		if err != nil {
			return err
		}
		// one message per subscriber, as applyMail does: at most one
		// portion (core.plugins.sdk_bulk_portion) per entry
		seen := map[string]bool{}
		for _, r := range m.Recipients {
			addr := strings.ToLower(r.Address)
			if left[r.Subscription] || seen[addr] {
				continue
			}
			seen[addr] = true
			leave := base + pathOf(r.Subscription)
			lang := r.Lang
			if lang == "" {
				lang = c.I18n.DefaultLanguage
			}
			msg := mail.Message{To: []string{r.Address}, Subject: fillBulk(pickLang(m.Subject, lang), r, leave, false),
				Text: fillBulk(pickLang(m.Body, lang), r, leave, false), Source: pluginID, Ref: "outbox:" + e.UID, Owner: -1}
			if m.HTML != nil {
				msg.HTML = mail.SanitizeHTML(fillBulk(pickLang(m.HTML, lang), r, leave, true))
				msg.Attachments = pictures // kept once for all (mail_blobs)
				msg.Preheader = pickLang(m.Preheader, lang)
			}
			if https {
				// List-Unsubscribe only for an https address (RFC 8058)
				msg.Unsubscribe = leave
			}
			if _, err := a.Mail.Enqueue(ctx, tx, msg); err != nil {
				return err
			}
		}
		return nil
	})
}
