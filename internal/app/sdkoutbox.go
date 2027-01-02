package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	netmail "net/mail"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/notify"
	"github.com/mtsonline/enterprisewiki/internal/plugindb"
	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/webhook"
)

// startOutbox starts the worker that takes over the outbox of an SDK
// plugin's database (see internal/plugindb, outbox.go) until the
// instance closes. Every process that starts the plugin runs one; nodes
// and processes do not get in each other's way (SKIP LOCKED, TakeOnce).
func (in *Instance) startOutbox(acct plugindb.Account, lim plugindb.Limits) {
	url := in.Config.Get().Database.URL
	o := &plugindb.Outbox{
		PluginID: acct.PluginID,
		Connect: func(ctx context.Context) (*pgx.Conn, error) {
			return plugindb.ConnectAsWiki(ctx, url, acct, "ewiki outbox")
		},
		Apply:  in.applyOutbox,
		Forget: in.forgetOutbox,
		Limits: lim.Outbox,
		Log:    in.Log,
	}
	in.pluginsWG.Add(1)
	safe.Go(in.Log, "plugin outbox", func() {
		defer in.pluginsWG.Done()
		o.Run(in.pluginsCtx)
	})
}

// pluginGranted reports whether the administrator confirmed grant for
// the plugin now (config.yaml can change while the plugin runs).
func (in *Instance) pluginGranted(pluginID, grant string) bool {
	for _, p := range in.SDK.List() {
		if p.ID == pluginID {
			return slices.Contains(p.Grants, grant)
		}
	}
	return false
}

// pluginActor is the context an entry of a plugin's outbox acts in on
// site: as the plugin's own account (created on first use in the
// accounts of the site, in the entry's transaction), never as an
// administrator or a person. The audit log names the account (actor
// "<id>@plugin", via "plugin"); the account has no permissions of the
// wiki, only the grants the administrator confirmed (checked for each
// entry before).
func pluginActor(ctx context.Context, tx pgx.Tx, pluginID, site string) (context.Context, error) {
	id, err := auth.PluginAccount(ctx, tx, pluginID)
	if err != nil {
		return nil, fmt.Errorf("the account of the plugin: %w", err)
	}
	p := &identity.Principal{UserID: id, Username: pluginID, Provider: auth.PluginProvider, DisplayName: pluginID, Via: "plugin"}
	return identity.WithSite(identity.With(ctx, p), site), nil
}

// applyOutbox makes the consequence of one outbox entry, exactly once:
// TakeOnce and the consequence share one transaction of the wiki's
// database.
func (in *Instance) applyOutbox(ctx context.Context, pluginID string, e plugindb.Entry) error {
	switch e.Kind {
	case "audit":
		if !in.pluginGranted(pluginID, "audit.write") {
			return fmt.Errorf("audit.write: %w", plugindb.ErrNotGranted)
		}
		var b struct {
			Site       string          `json:"site"`
			Action     string          `json:"action"`
			EntityType string          `json:"entity_type"`
			EntityID   int64           `json:"entity_id"`
			Detail     json.RawMessage `json:"detail"`
		}
		if err := json.Unmarshal(e.Body, &b); err != nil {
			return fmt.Errorf("%w: %v", plugindb.ErrInvalid, err)
		}
		var detail map[string]any
		if err := json.Unmarshal(b.Detail, &detail); err != nil || detail == nil {
			return fmt.Errorf("%w: detail is not a JSON object", plugindb.ErrInvalid)
		}
		if err := checkAuditEntry(pluginID, b.Site, b.Action, b.EntityType, detail); err != nil {
			return err
		}
		a := in.Site(b.Site)
		if a == nil {
			return fmt.Errorf("the site %q is not open", b.Site)
		}
		detail["plugin"] = pluginID
		return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			first, err := plugindb.TakeOnce(ctx, tx, pluginID, e.UID)
			if err != nil || !first {
				return err
			}
			actx, err := pluginActor(ctx, tx, pluginID, b.Site)
			if err != nil {
				return err
			}
			return audit.Log(actx, tx, b.Action, b.EntityType, b.EntityID, nil, detail)
		})
	case "notification":
		return in.applyNotification(ctx, pluginID, e)
	case "mail":
		return in.applyMail(ctx, pluginID, e)
	case "bulk_mail":
		return in.applyBulkMail(ctx, pluginID, e)
	case "event":
		return in.applyEvent(ctx, pluginID, e)
	}
	return fmt.Errorf("%w: unknown kind %q", plugindb.ErrInvalid, e.Kind)
}

// outboxEvent is the body of an event of the plugin in its outbox
// (ewiki_outbox.event).
type outboxEvent struct {
	Site       string          `json:"site"`
	Type       string          `json:"type"`
	ObjectKind string          `json:"object_kind"`
	ObjectID   int64           `json:"object_id"`
	Payload    json.RawMessage `json:"payload"`
}

// checkEventObject checks the object of a plugin's event again in the
// wiki, with the rules of ewiki_outbox.event.
func checkEventObject(pluginID, kind string, id int64) error {
	switch {
	case id <= 0:
		return fmt.Errorf("%w: the object needs its id", plugindb.ErrInvalid)
	case kind == "element" || kind == "category" || kind == "person":
		return nil
	case strings.HasPrefix(kind, pluginID+".") && eventObjectKind.MatchString(kind):
		return nil
	}
	return fmt.Errorf("%w: the object is an element, a category, a person or a kind of the plugin", plugindb.ErrInvalid)
}

var eventObjectKind = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)

// applyEvent passes an event of the plugin on, once and in one
// transaction: to the SDK plugins that subscribed to it and to the webhooks and their listeners (workflow
// triggers). The manifest decides as it is now: an event it no longer
// declares, or a payload that no longer matches its schema, fails and
// stays visible in the outbox.
func (in *Instance) applyEvent(ctx context.Context, pluginID string, e plugindb.Entry) error {
	var b outboxEvent
	if err := json.Unmarshal(e.Body, &b); err != nil {
		return fmt.Errorf("%w: %v", plugindb.ErrInvalid, err)
	}
	if err := checkEventObject(pluginID, b.ObjectKind, b.ObjectID); err != nil {
		return err
	}
	var data map[string]any
	if err := json.Unmarshal(b.Payload, &data); err != nil || data == nil {
		return fmt.Errorf("%w: the payload is not a JSON object", plugindb.ErrInvalid)
	}
	if err := in.SDK.CheckEmitted(pluginID, b.Type, b.Payload); err != nil {
		return fmt.Errorf("%w: %v", plugindb.ErrInvalid, err)
	}
	a := in.Site(b.Site)
	if a == nil {
		return fmt.Errorf("the site %q is not open", b.Site)
	}
	// never back to the emitter: a plugin cannot subscribe to its own
	// events (checkPluginEvent refuses such a manifest)
	to := in.SDK.Subscribers(b.Type)
	if len(to) > 0 && in.events != nil {
		in.events.listen() // where events are written, old ones expire
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		first, err := plugindb.TakeOnce(ctx, tx, pluginID, e.UID)
		if err != nil || !first {
			return err
		}
		actx, err := pluginActor(ctx, tx, pluginID, b.Site)
		if err != nil {
			return err
		}
		if len(to) > 0 {
			if _, err := tx.Exec(ctx, `WITH added AS (
					INSERT INTO sdk_events (plugin_id, site, type, object_kind, object_id, payload) SELECT unnest($1::text[]), $2, $3, $4, $5, $6 RETURNING 1)
				SELECT pg_notify('ewiki_sdk_events', '') FROM added LIMIT 1`, to, b.Site, b.Type, b.ObjectKind, b.ObjectID, b.Payload); err != nil {
				return err
			}
		}
		return a.Webhooks.QueueTx(actx, tx, webhook.Event{Name: b.Type,
			Object: webhook.Object{Type: b.ObjectKind, ID: b.ObjectID}, Data: data})
	})
}

// outboxNotification is the body of a notification in a plugin's outbox
// (ewiki_outbox.notify).
type outboxNotification struct {
	Site       string            `json:"site"`
	Kind       string            `json:"kind"`
	People     []int64           `json:"people"`
	Groups     []int64           `json:"groups"`
	Title      map[string]string `json:"title"`
	Body       map[string]string `json:"body"`
	Link       *string           `json:"link"`
	ObjectKind *string           `json:"object_kind"`
	ObjectID   *int64            `json:"object_id"`
}

var outboxLink = regexp.MustCompile(`^/[^/\\][^\s\x00-\x1f\x7f]{0,498}$`)

// checkNotification checks a notification of a plugin's outbox again in
// the wiki, with the rules of ewiki_outbox.notify.
func checkNotification(pluginID string, n outboxNotification) error {
	switch {
	case !outboxSite.MatchString(n.Site):
		return fmt.Errorf("%w: site %q", plugindb.ErrInvalid, n.Site)
	case !strings.HasPrefix(n.Kind, pluginID+".") || !mail.KnownKind(n.Kind):
		return fmt.Errorf("%w: the kind %q is not one of %s", plugindb.ErrInvalid, n.Kind, pluginID)
	case len(n.People)+len(n.Groups) == 0 || len(n.People) > 1000 || len(n.Groups) > 100:
		return fmt.Errorf("%w: recipients", plugindb.ErrInvalid)
	case len(n.Title) == 0 || len(n.Body) == 0:
		return fmt.Errorf("%w: title and body", plugindb.ErrInvalid)
	case n.Link != nil && !outboxLink.MatchString(*n.Link):
		return fmt.Errorf("%w: the link is not a path inside the wiki", plugindb.ErrInvalid)
	case (n.ObjectKind == nil) != (n.ObjectID == nil),
		n.ObjectKind != nil && *n.ObjectKind != "element" && *n.ObjectKind != "category",
		n.ObjectID != nil && *n.ObjectID <= 0:
		return fmt.Errorf("%w: the object", plugindb.ErrInvalid)
	}
	for _, t := range n.Title {
		if l := utf8.RuneCountInString(t); l == 0 || l > 200 {
			return fmt.Errorf("%w: a title of 1 to 200 characters", plugindb.ErrInvalid)
		}
	}
	for _, t := range n.Body {
		if utf8.RuneCountInString(t) > 2000 {
			return fmt.Errorf("%w: a text of at most 2000 characters", plugindb.ErrInvalid)
		}
	}
	return nil
}

// applyNotification notifies the people and the members of the groups of
// a plugin's notification, exactly once: only active accounts, and with
// an object of the wiki only those who may see it (as with the core's own
// notifications). The plugin's account is the sender.
func (in *Instance) applyNotification(ctx context.Context, pluginID string, e plugindb.Entry) error {
	if !in.pluginGranted(pluginID, "notify.send") {
		return fmt.Errorf("notify.send: %w", plugindb.ErrNotGranted)
	}
	var n outboxNotification
	if err := json.Unmarshal(e.Body, &n); err != nil {
		return fmt.Errorf("%w: %v", plugindb.ErrInvalid, err)
	}
	if err := checkNotification(pluginID, n); err != nil {
		return err
	}
	a := in.Site(n.Site)
	if a == nil {
		return fmt.Errorf("the site %q is not open", n.Site)
	}
	max := int(limits.Value(in.Config.Get(), limits.SDKNotifyRecipients)) // #nosec G115 -- bounded limit
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		first, err := plugindb.TakeOnce(ctx, tx, pluginID, e.UID)
		if err != nil || !first {
			return err
		}
		actx, err := pluginActor(ctx, tx, pluginID, n.Site)
		if err != nil {
			return err
		}
		ids, err := recipients(ctx, tx, n.People, n.Groups, max, limits.SDKNotifyRecipients)
		if err != nil {
			return err
		}
		// only active accounts, and with an object only those who may see it
		people, err := a.Auth.LoadPrincipalsQ(ctx, tx, ids)
		if err != nil {
			return err
		}
		var etype string
		var eid, cat int64
		if n.ObjectKind != nil {
			etype, eid = *n.ObjectKind, *n.ObjectID
			if etype == "element" {
				// acl: checked below for each recipient (CanElement)
				err := tx.QueryRow(ctx, `SELECT category_id FROM elements WHERE id = $1 AND deleted_at IS NULL`, eid).Scan(&cat)
				if errors.Is(err, pgx.ErrNoRows) {
					return nil // the element is gone: nobody to tell about it
				}
				if err != nil {
					return err
				}
			}
		}
		to := make([]int64, 0, len(people))
		for _, p := range people {
			switch etype {
			case "element":
				if !a.ACL.CanElement(ctx, p, eid, cat, acl.View) {
					continue
				}
			case "category":
				if !a.ACL.Can(ctx, p, eid, acl.View) {
					continue
				}
			}
			to = append(to, p.ID())
		}
		link := ""
		if n.Link != nil {
			link = *n.Link
		}
		_, err = a.Notify.SendQ(actx, tx, to, notify.Message{Kind: n.Kind, EntityType: etype, EntityID: eid, Link: link,
			Text: func(lang string) (string, string) { return pickLang(n.Title, lang), pickLang(n.Body, lang) }})
		return err
	})
}

// pickLang is the text in lang, else in English, else in the first
// language by name (the same every time).
func pickLang(texts map[string]string, lang string) string {
	if t, ok := texts[lang]; ok {
		return t
	}
	if t, ok := texts["en"]; ok {
		return t
	}
	keys := slices.Sorted(maps.Keys(texts))
	if len(keys) == 0 {
		return ""
	}
	return texts[keys[0]]
}

var (
	outboxSite       = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
	outboxAction     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,119}$`)
	outboxEntityType = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,59}$`)
	outboxSecretKey  = regexp.MustCompile(`(?i)(password|secret|token)|_key$`)
)

// checkAuditEntry checks an audit entry of a plugin's outbox again in
// the wiki, with the rules of ewiki_outbox.audit: the plugin's database is
// the plugin's, so nothing read from it is trusted. The action lies in
// the plugin's namespace, and no field looks like a secret.
func checkAuditEntry(pluginID, site, action, entityType string, detail map[string]any) error {
	switch {
	case !outboxSite.MatchString(site):
		return fmt.Errorf("%w: site %q", plugindb.ErrInvalid, site)
	case !outboxAction.MatchString(action) || !strings.HasPrefix(action, pluginID+"."):
		return fmt.Errorf("%w: the action %q is not in the namespace of %s", plugindb.ErrInvalid, action, pluginID)
	case !outboxEntityType.MatchString(entityType):
		return fmt.Errorf("%w: entity type %q", plugindb.ErrInvalid, entityType)
	}
	for k := range detail {
		if outboxSecretKey.MatchString(k) || k == "plugin" {
			return fmt.Errorf("%w: the field %q is not allowed", plugindb.ErrInvalid, k)
		}
	}
	return nil
}

// forgetOutbox removes the records of entries taken over a month ago:
// the plugin keeps its done entries a week, so none can come again.
func (in *Instance) forgetOutbox(ctx context.Context, pluginID string) error {
	_, err := in.Shared.Exec(ctx, `DELETE FROM sdk_outbox_done WHERE plugin_id = $1 AND done_at < now() - interval '30 days'`, pluginID)
	return err
}

// OutboxLimitShown is how many entries an administrator sees at once.
const OutboxLimitShown = 100

// withOutbox connects to the database of the SDK plugin as the wiki's
// user for fn.
func (in *Instance) withOutbox(ctx context.Context, pluginID string, fn func(c *pgx.Conn) error) error {
	acct, err := plugindb.Lookup(ctx, in.Shared, pluginID)
	if err != nil {
		return err
	}
	c, err := plugindb.ConnectAsWiki(ctx, in.Config.Get().Database.URL, acct, "ewiki administration")
	if err != nil {
		return err
	}
	defer func() { _ = c.Close(context.Background()) }()
	return fn(c)
}

// Outbox lists the waiting or failed entries of an SDK plugin's outbox.
func (in *Instance) Outbox(ctx context.Context, pluginID, state string) (plugindb.OutboxView, error) {
	var v plugindb.OutboxView
	err := in.withOutbox(ctx, pluginID, func(c *pgx.Conn) error {
		var err error
		v, err = plugindb.ListOutbox(ctx, c, state, OutboxLimitShown)
		return err
	})
	return v, err
}

// OutboxRetry makes a failed entry of an SDK plugin's outbox wait again;
// record writes the administrator's audit entry before the change counts.
func (in *Instance) OutboxRetry(ctx context.Context, pluginID, uid string, record func(plugindb.Entry) error) (plugindb.Entry, error) {
	var e plugindb.Entry
	err := in.withOutbox(ctx, pluginID, func(c *pgx.Conn) error {
		var err error
		e, err = plugindb.RetryOutbox(ctx, c, uid, record)
		return err
	})
	return e, err
}

// OutboxDiscard deletes a failed entry of an SDK plugin's outbox; record
// writes the administrator's audit entry (with the entry's content)
// before the deletion counts.
func (in *Instance) OutboxDiscard(ctx context.Context, pluginID, uid string, record func(plugindb.Entry) error) (plugindb.Entry, error) {
	var e plugindb.Entry
	err := in.withOutbox(ctx, pluginID, func(c *pgx.Conn) error {
		var err error
		e, err = plugindb.DiscardOutbox(ctx, c, uid, record)
		return err
	})
	return e, err
}

// recipients are the people and the members of the groups, each once; more
// than max fails the entry (the limit key names the expert setting).
func recipients(ctx context.Context, tx pgx.Tx, people, groups []int64, max int, limit string) ([]int64, error) {
	ids := slices.Clone(people)
	if len(groups) > 0 {
		rows, err := tx.Query(ctx, `SELECT DISTINCT user_id FROM user_groups WHERE group_id = ANY($1)`, groups)
		if err != nil {
			return nil, err
		}
		members, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return nil, err
		}
		ids = append(ids, members...)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > max {
		return nil, fmt.Errorf("%w: %d recipients, more than %d (%s)", plugindb.ErrInvalid, len(ids), max, limit)
	}
	return ids, nil
}

// outboxMail is the body of an e-mail in a plugin's outbox
// (ewiki_outbox.mail).
type outboxMail struct {
	Site        string            `json:"site"`
	People      []int64           `json:"people"`
	Groups      []int64           `json:"groups"`
	Addresses   []string          `json:"addresses"`
	Subject     map[string]string `json:"subject"`
	Body        map[string]string `json:"body"`
	HTML        map[string]string `json:"html"`
	Attachments []mail.Attachment `json:"attachments"`
	ImagesKey   string            `json:"images_key"`
	Preheader   map[string]string `json:"preheader"`
}

// maxMailAttachments is the most files one e-mail of a plugin carries.
const maxMailAttachments = 10

// checkMail checks an e-mail of a plugin's outbox again in the wiki, with
// the rules of ewiki_outbox.mail and the switches the administrator set
// for the plugin now (opts).
func checkMail(m outboxMail, opts config.SDKPluginOptions) error {
	switch {
	case !outboxSite.MatchString(m.Site):
		return fmt.Errorf("%w: site %q", plugindb.ErrInvalid, m.Site)
	case len(m.People)+len(m.Groups)+len(m.Addresses) == 0 || len(m.People) > 1000 || len(m.Groups) > 100 || len(m.Addresses) > 100:
		return fmt.Errorf("%w: recipients", plugindb.ErrInvalid)
	case len(m.Subject) == 0 || len(m.Body) == 0:
		return fmt.Errorf("%w: subject and body", plugindb.ErrInvalid)
	case len(m.Addresses) > 0 && !opts.MailExternal:
		return fmt.Errorf("e-mail to other addresses: %w", plugindb.ErrNotGranted)
	case m.HTML != nil && !opts.MailHTML:
		return fmt.Errorf("HTML in e-mails: %w", plugindb.ErrNotGranted)
	case len(m.Attachments) > 0 && !opts.MailAttachments:
		return fmt.Errorf("attachments: %w", plugindb.ErrNotGranted)
	case len(m.Attachments) > maxMailAttachments:
		return fmt.Errorf("%w: at most %d attachments", plugindb.ErrInvalid, maxMailAttachments)
	}
	for _, a := range m.Addresses {
		if p, err := netmail.ParseAddress(a); err != nil || p.Address != a || p.Name != "" || len(a) > 254 {
			return fmt.Errorf("%w: %q is not a plain e-mail address", plugindb.ErrInvalid, a)
		}
	}
	for _, t := range m.Subject {
		if l := utf8.RuneCountInString(t); l == 0 || l > 200 || strings.ContainsFunc(t, unicode.IsControl) {
			return fmt.Errorf("%w: a subject of 1 to 200 characters on one line", plugindb.ErrInvalid)
		}
	}
	for _, t := range m.Body {
		if l := utf8.RuneCountInString(t); l == 0 || l > 20000 {
			return fmt.Errorf("%w: a text of 1 to 20000 characters", plugindb.ErrInvalid)
		}
	}
	if err := checkPreheader(m.Preheader, m.HTML != nil); err != nil {
		return err
	}
	for _, a := range m.Attachments {
		if l := utf8.RuneCountInString(a.Name); l == 0 || l > 200 || a.ContentType == "" {
			return fmt.Errorf("%w: an attachment needs a name and a type", plugindb.ErrInvalid)
		}
		// a plugin hands in the data itself: never a reference to a file the
		// wiki keeps for other messages, never a picture of the HTML part
		// this way (those come through images)
		if a.Hash != "" || a.ContentID != "" || a.Data == nil {
			return fmt.Errorf("%w: an attachment carries its data", plugindb.ErrInvalid)
		}
	}
	return nil
}

// checkPreheader checks the preview text of an e-mail of a plugin: per
// language (as the subject) one line of 1 to 200 characters, only with an
// HTML part (mail programs show it next to the subject).
func checkPreheader(pre map[string]string, withHTML bool) error {
	if pre == nil {
		return nil
	}
	if !withHTML || len(pre) == 0 {
		return fmt.Errorf("%w: a preview text needs an HTML part", plugindb.ErrInvalid)
	}
	for lang, t := range pre {
		if l := utf8.RuneCountInString(t); !bulkLang.MatchString(lang) || l == 0 || l > 200 || strings.ContainsFunc(t, unicode.IsControl) {
			return fmt.Errorf("%w: a preview text of 1 to 200 characters on one line", plugindb.ErrInvalid)
		}
	}
	return nil
}

// maxMailPictures is the most pictures one e-mail of a plugin carries.
const maxMailPictures = 30

// mailPictures checks the pictures of an e-mail of a plugin again in the
// wiki (the set its entry names, loaded from the plugin's database) and
// gives them as pictures of the HTML part: only with HTML allowed for the
// plugin now, at most maxMailPictures of at most maxBytes together, each a
// PNG, JPEG, GIF or WebP whose content is what its type says (no SVG: it
// can carry scripts). A set the entry names that is gone fails the entry.
func mailPictures(key string, withHTML bool, images []plugindb.Image, opts config.SDKPluginOptions, maxBytes int) ([]mail.Attachment, error) {
	if key == "" {
		return nil, nil
	}
	switch {
	case !withHTML || !opts.MailHTML:
		return nil, fmt.Errorf("pictures in e-mails: %w", plugindb.ErrNotGranted)
	case len(images) == 0:
		return nil, fmt.Errorf("%w: the pictures %q are gone", plugindb.ErrInvalid, key)
	case len(images) > maxMailPictures:
		return nil, fmt.Errorf("%w: at most %d pictures", plugindb.ErrInvalid, maxMailPictures)
	}
	total := 0
	out := make([]mail.Attachment, 0, len(images))
	for _, im := range images {
		total += len(im.Data)
		sniffed := http.DetectContentType(im.Data)
		switch {
		case total > maxBytes:
			return nil, fmt.Errorf("%w: the pictures are larger than %d bytes together (%s)", plugindb.ErrInvalid, maxBytes, limits.SDKMailImagesKB)
		case !mail.ContentIDValid(im.CID):
			return nil, fmt.Errorf("%w: the picture %q", plugindb.ErrInvalid, im.CID)
		case !slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, im.ContentType) || sniffed != im.ContentType:
			return nil, fmt.Errorf("%w: the picture %q is not a %s", plugindb.ErrInvalid, im.CID, im.ContentType)
		}
		name := strings.SplitN(im.CID, "@", 2)[0] + map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}[im.ContentType]
		out = append(out, mail.Attachment{Name: name, ContentType: im.ContentType, Data: im.Data, ContentID: im.CID})
	}
	return out, nil
}

// applyMail sends the e-mail of a plugin's outbox through the wiki's mail
// queue, exactly once: one message per recipient, so no recipient sees
// another. People get it in their language (active accounts with an
// address only); other addresses, if the administrator allowed them for
// the plugin, in the wiki's default language. HTML is cleaned by the wiki.
// The queue adds the wiki's sender and signature.
func (in *Instance) applyMail(ctx context.Context, pluginID string, e plugindb.Entry) error {
	if !in.pluginGranted(pluginID, "mail.send") {
		return fmt.Errorf("mail.send: %w", plugindb.ErrNotGranted)
	}
	var m outboxMail
	if err := json.Unmarshal(e.Body, &m); err != nil {
		return fmt.Errorf("%w: %v", plugindb.ErrInvalid, err)
	}
	c := in.Config.Get()
	if err := checkMail(m, c.Plugins.SDKOptions[pluginID]); err != nil {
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
	max := int(limits.Value(c, limits.SDKMailRecipients)) // #nosec G115 -- bounded limit
	if len(m.Addresses) > max {
		return fmt.Errorf("%w: %d addresses, more than %d (%s)", plugindb.ErrInvalid, len(m.Addresses), max, limits.SDKMailRecipients)
	}
	message := func(to, lang string) mail.Message {
		msg := mail.Message{To: []string{to}, Subject: pickLang(m.Subject, lang), Text: pickLang(m.Body, lang), Attachments: slices.Clone(m.Attachments),
			Source: pluginID, Ref: "outbox:" + e.UID, Owner: -1}
		if m.HTML != nil {
			msg.HTML = mail.SanitizeHTML(pickLang(m.HTML, lang))
			msg.Attachments = append(msg.Attachments, pictures...)
			msg.Preheader = pickLang(m.Preheader, lang)
		}
		return msg
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		first, err := plugindb.TakeOnce(ctx, tx, pluginID, e.UID)
		if err != nil || !first {
			return err
		}
		actx, err := pluginActor(ctx, tx, pluginID, m.Site)
		if err != nil {
			return err
		}
		// the addresses count towards the limit as well
		ids, err := recipients(ctx, tx, m.People, m.Groups, max-len(m.Addresses), limits.SDKMailRecipients)
		if err != nil {
			return err
		}
		users, err := a.Mail.Users(ctx, tx, ids) // active accounts only
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		send := func(addr, lang string) error {
			if addr == "" || seen[strings.ToLower(addr)] {
				return nil
			}
			seen[strings.ToLower(addr)] = true
			_, err := a.Mail.Enqueue(actx, tx, message(addr, lang))
			return err
		}
		for _, u := range users {
			if err := send(u.Email, u.Lang); err != nil {
				return err
			}
		}
		for _, addr := range m.Addresses {
			if err := send(addr, c.I18n.DefaultLanguage); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetPluginOptions stores the administrator's switches of an SDK plugin
// (in the database) and hands them to its outbox at once, if it has one.
func (in *Instance) SetPluginOptions(ctx context.Context, pluginID string, o config.SDKPluginOptions) error {
	if err := in.Config.Base().Update(func(c *config.Config) error {
		if c.Plugins.SDKOptions == nil {
			c.Plugins.SDKOptions = map[string]config.SDKPluginOptions{}
		}
		if o.IsZero() {
			delete(c.Plugins.SDKOptions, pluginID)
		} else {
			c.Plugins.SDKOptions[pluginID] = o
		}
		return nil
	}); err != nil {
		return err
	}
	err := in.withOutbox(ctx, pluginID, func(c *pgx.Conn) error {
		acct, err := plugindb.Lookup(ctx, in.Shared, pluginID)
		if err != nil {
			return err
		}
		return plugindb.SetMailOptions(ctx, c, acct, plugindb.Outbound{MailExternal: o.MailExternal, MailHTML: o.MailHTML, MailAttachments: o.MailAttachments,
			MailBulk: o.MailBulk})
	})
	if errors.Is(err, plugindb.ErrNoDatabase) {
		return nil // no database yet: the switches reach it when it is made
	}
	return err
}
