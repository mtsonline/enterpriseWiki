package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/internal/storage"
	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// E-mail to SDK plugins (inbound_mail; plan-sdk-eingehende-mail-technik.md,
// decision 6 of 17.12.2026). The wiki reads the mailbox mail.inbound via
// IMAP (no SMTP port of its own) and hands each mail to the plugin whose
// address it was sent to:
//   - job plugin.mail.fetch: every mail gets one row per plugin address in
//     sdk_inbound_mail, with the decision (queued or refused and why) and
//     the audit entry, in one transaction; only then is it marked read in
//     the mailbox. A crash in between reads it again; the row is unique
//     per plugin, address and Message-ID, so it is never taken twice.
//   - job plugin.mail.deliver: hands queued mails to the plugin, at least
//     once, with a growing wait; after core.plugins.sdk_mail_in_attempts
//     the mail is failed and kept until an administrator retries or
//     discards it.
// Refused: an address the administration did not approve, a mail larger
// than the limits, an attachment the upload scanner refuses. The sender is
// named to the plugin as a person only when the wiki's own mail server
// says dmarc=pass and exactly one active person confirmed the address.
// An answer of the plugin goes only to such a checked sender, never to an
// automatic mail, and at most core.plugins.sdk_mail_in_replies_per_hour
// per sender.

// maxReplyChars bounds the text of an answer of a plugin.
const maxReplyChars = 10000

// mailMessageRoom keeps room in a message of the plugin protocol for the
// fields around the content of the mail.
const mailMessageRoom = 64 << 10

// FetchInboundMail reads the mailbox of e-mail to plugins (job
// plugin.mail.fetch) and wakes the delivery when it took mails.
func (a *App) FetchInboundMail(ctx context.Context) error {
	cfg := a.Config.Get()
	box := cfg.Mail.Inbound
	if box.IMAPHost == "" || box.Address == "" || a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	addrs := a.Instance.SDK.MailAddresses()
	if len(addrs) == 0 {
		// no plugin receives e-mail: the mails wait unread in the mailbox
		return nil
	}
	n, err := a.Mail.ReadMailbox(ctx, box.Mailbox, func(raw []byte) error {
		return a.takeInboundMail(ctx, cfg, addrs, raw)
	})
	if n > 0 && a.Workers != nil {
		a.Workers.Trigger("plugin.mail.deliver")
	}
	return err
}

// inboundRow is the decision about a mail for one address of a plugin.
type inboundRow struct {
	plugin, address, recipient string
	status, reason             string
	userID                     *int64
	payload                    []byte
}

// takeInboundMail decides about one mail of the mailbox and stores the
// decisions. An error leaves the mail unread, to be read again.
func (a *App) takeInboundMail(ctx context.Context, cfg *config.Config, addrs []sdkplugins.MailAddress, raw []byte) error {
	in, err := mail.ParseInbound(raw, cfg.Mail.Inbound.Address, cfg.Mail.Inbound.AuthServID)
	if errors.Is(err, mail.ErrNotForPlugins) {
		return nil
	}
	if err != nil {
		a.Log.Warn("e-mail to plugins: not a readable mail, left read", "err", err)
		return nil
	}
	var rows []inboundRow
	for _, sub := range in.Subs {
		for _, ma := range addrs {
			if _, ok := sdkplugins.MatchAddress(ma.Plugin, ma.Def.GetAddress(), sub); ok {
				rows = append(rows, inboundRow{plugin: ma.Plugin, address: ma.Def.GetAddress(), recipient: sub})
			}
		}
	}
	if len(rows) == 0 {
		return nil
	}
	person, err := a.inboundSender(ctx, in)
	if err != nil {
		return err
	}
	scanned, scanErr := false, error(nil)
	for i := range rows {
		r := &rows[i]
		def := addressDef(addrs, r.plugin, r.address)
		maxBytes := int64(limits.Value(cfg, limits.SDKMailInKB)) << 10
		if k := def.GetMaxKb(); k > 0 && k<<10 < maxBytes {
			maxBytes = k << 10
		}
		switch {
		case !slices.Contains(cfg.Plugins.SDKOptions[r.plugin].MailAddresses, r.address):
			r.status, r.reason = "refused", "the address is not approved"
		case int64(len(raw)) > maxBytes:
			r.status, r.reason = "refused", fmt.Sprintf("the mail is larger than %d KiB", maxBytes>>10)
		default:
			if !scanned {
				scanned, scanErr = true, a.scanInboundAttachments(ctx, cfg, in)
			}
			var refused *apperr.Error
			if errors.As(scanErr, &refused) && refused.Status == 422 {
				r.status, r.reason = "refused", previewText(refused.Msg, 300)
				continue
			}
			if scanErr != nil {
				return scanErr // the scanner cannot tell now: read the mail again later
			}
			req := inboundRequest(in, fullAddress(cfg.Mail.Inbound.Address, r.recipient), person)
			if r.payload, err = proto.Marshal(req); err != nil {
				return err
			}
			if len(r.payload) > plugin.MaxMessage-mailMessageRoom {
				r.status, r.reason, r.payload = "refused", "the mail is too large for the plugin", nil
				continue
			}
			r.status = "queued"
			if person != nil {
				id := person.GetId()
				r.userID = &id
			}
		}
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		for _, r := range rows {
			var id int64
			err := tx.QueryRow(ctx, `INSERT INTO sdk_inbound_mail (plugin, address, recipient, message_id, from_address, checked, user_id, auto, status, reason, payload, done_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, CASE WHEN $9 = 'refused' THEN now() END)
				ON CONFLICT (plugin, recipient, message_id) DO NOTHING RETURNING id`,
				r.plugin, r.address, r.recipient, in.MessageID, in.From, in.Checked, r.userID, in.Auto, r.status, r.reason, r.payload).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				continue // taken before (a copy of the same mail)
			}
			if err != nil {
				return err
			}
			if err := audit.Log(ctx, tx, "plugin.mail.received", "plugin", 0, nil, map[string]any{"plugin": r.plugin, "mail": id,
				"address": r.address, "from": in.From, "checked": in.Checked, "person": r.userID, "status": r.status, "reason": r.reason}); err != nil {
				return err
			}
		}
		return nil
	})
}

// fullAddress returns the address of a sub-address of the mailbox.
func fullAddress(mailbox, recipient string) string {
	at := strings.LastIndex(mailbox, "@")
	return strings.ToLower(mailbox[:at]) + "+" + recipient + "@" + strings.ToLower(mailbox[at+1:])
}

// addressDef returns the definition of an address of a plugin.
func addressDef(addrs []sdkplugins.MailAddress, plugin, address string) *pluginv1.InboundMailDef {
	for _, ma := range addrs {
		if ma.Plugin == plugin && ma.Def.GetAddress() == address {
			return ma.Def
		}
	}
	return nil
}

// inboundSender returns the person of a checked sender: the one active
// person who confirmed the address; nil for anyone else.
func (a *App) inboundSender(ctx context.Context, in *mail.Inbound) (*pluginv1.PersonRef, error) {
	if !in.Checked || in.From == "" {
		return nil, nil
	}
	p := &pluginv1.PersonRef{}
	err := a.DB.QueryRow(ctx, `SELECT u.id, u.username, u.email, u.display_name FROM user_emails e JOIN users u ON u.id = e.user_id
		WHERE e.email = $1 AND e.verified AND NOT u.disabled AND u.kind = 'person'`, in.From).Scan(&p.Id, &p.Username, &p.Email, &p.DisplayName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// inboundRequest is the request to the plugin.
func inboundRequest(in *mail.Inbound, to string, person *pluginv1.PersonRef) *pluginv1.ReceiveMailRequest {
	req := &pluginv1.ReceiveMailRequest{To: to, From: person, FromAddress: in.From, AuthenticationResults: in.AuthResults,
		Subject: in.Subject, Text: in.Text, Html: in.HTML, MessageId: in.MessageID, InReplyTo: in.InReplyTo}
	for _, f := range in.Attachments {
		req.Attachments = append(req.Attachments, &pluginv1.FileData{Name: f.Name, ContentType: f.ContentType, Data: f.Data})
	}
	return req
}

// scanInboundAttachments runs the upload scanners over the attachments,
// as for every file the wiki stores. A refusal is an *apperr.Error with
// status 422; any other error means the scanners cannot tell now.
func (a *App) scanInboundAttachments(ctx context.Context, cfg *config.Config, in *mail.Inbound) error {
	if len(in.Attachments) == 0 || a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	scanners := a.Instance.SDK.UploadScanners()
	if len(scanners) == 0 {
		return nil
	}
	for _, f := range in.Attachments {
		if err := a.scanAttachment(ctx, cfg, scanners, f); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) scanAttachment(ctx context.Context, cfg *config.Config, scanners []string, f mail.Attachment) error {
	tmp, err := os.CreateTemp("", "ewiki-mail-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(f.Data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	sum := sha256.Sum256(f.Data)
	file := &storage.File{Hash: hex.EncodeToString(sum[:]), Name: f.Name, Mime: f.ContentType, Size: int64(len(f.Data))}
	head := &pluginv1.FileHead{Ref: &pluginv1.ObjectRef{Kind: "file", Id: file.Hash}, Name: file.Name, ContentType: file.Mime, Size: file.Size}
	for _, p := range scanners {
		res, err := a.scanWith(ctx, cfg, p, tmp.Name(), head)
		if err := a.scanVerdict(ctx, cfg.Plugins.SDKScanners[p], p, file, res, err); err != nil {
			return err
		}
	}
	return nil
}

// DeliverInboundMail hands queued mails to their plugins (job
// plugin.mail.deliver) and removes the list entries older than
// core.plugins.sdk_mail_in_keep_days (failed ones stay until an
// administrator acts).
func (a *App) DeliverInboundMail(ctx context.Context) error {
	cfg := a.Config.Get()
	if _, err := a.DB.Exec(ctx, `DELETE FROM sdk_inbound_mail WHERE status IN ('delivered', 'refused') AND created_at < now() - make_interval(days => $1::int)`,
		limits.Value(cfg, limits.SDKMailInKeepDays)); err != nil {
		return err
	}
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	for range 50 {
		if ctx.Err() != nil {
			return nil
		}
		done, err := a.deliverOneMail(ctx, cfg)
		if err != nil || done {
			return err
		}
	}
	return nil
}

// deliverOneMail hands the next due mail to its plugin; done when there
// is none.
func (a *App) deliverOneMail(ctx context.Context, cfg *config.Config) (bool, error) {
	var (
		id                      int64
		pluginID, from, message string
		checked, auto           bool
		attempts                int
		payload                 []byte
		userID                  *int64
	)
	// the lease covers the call to the plugin; a crash during it lets
	// another run take the mail again after the lease (at least once)
	err := a.DB.QueryRow(ctx, `UPDATE sdk_inbound_mail SET attempts = attempts + 1, next_at = now() + interval '10 minutes'
		WHERE id = (SELECT id FROM sdk_inbound_mail WHERE status = 'queued' AND next_at <= now() ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING id, plugin, from_address, checked, auto, attempts, payload, message_id, user_id`).Scan(&id, &pluginID, &from, &checked, &auto, &attempts, &payload, &message, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	req := &pluginv1.ReceiveMailRequest{}
	if err := proto.Unmarshal(payload, req); err != nil {
		return false, err
	}
	// the person as of now: the choice may have changed since the mail came
	call, err := a.mailActCall(ctx, cfg, pluginID, userID)
	if err != nil {
		return false, a.inboundMailFailed(ctx, cfg, id, pluginID, attempts, err)
	}
	res, callErr := a.Instance.SDK.ReceiveMail(ctx, pluginID, req, call)
	if callErr != nil {
		return false, a.inboundMailFailed(ctx, cfg, id, pluginID, attempts, callErr)
	}
	return false, pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		replied, err := a.replyInboundMail(ctx, tx, cfg, pluginID, from, checked, auto, req, res.GetReply())
		if err != nil {
			return err
		}
		reason := ""
		if !res.GetAccepted() {
			reason = "not accepted by the plugin"
		}
		if _, err := tx.Exec(ctx, `UPDATE sdk_inbound_mail SET status = 'delivered', payload = NULL, reason = $2, done_at = now(),
			replied_at = CASE WHEN $3 THEN now() END WHERE id = $1`, id, reason, replied); err != nil {
			return err
		}
		created := ""
		if ref := res.GetCreated(); ref != nil {
			created = ref.GetKind() + ":" + ref.GetId()
		}
		return audit.Log(ctx, tx, "plugin.mail.delivered", "plugin", 0, nil, map[string]any{"plugin": pluginID, "mail": id,
			"accepted": res.GetAccepted(), "created": created, "replied": replied, "acted_for": actedFor(call)})
	})
}

// mailActCall is the call for the checked sender of a mail when the plugin
// may act for that person: the person switched "act for me by e-mail" on
// for the plugin, or did not choose and the administration trusts the
// plugin (decision of the project owner, 17.12.2026). Otherwise nil: the
// plugin acts with its own rights. A disabled account never gets one.
func (a *App) mailActCall(ctx context.Context, cfg *config.Config, pluginID string, userID *int64) (*sdkhost.Call, error) {
	if userID == nil {
		return nil, nil
	}
	act := cfg.Plugins.SDKOptions[pluginID].MailTrust
	err := a.DB.QueryRow(ctx, `SELECT act FROM sdk_mail_act WHERE user_id = $1 AND plugin = $2`, *userID, pluginID).Scan(&act)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if !act {
		return nil, nil
	}
	p, err := a.Auth.LoadPrincipal(ctx, *userID)
	if err != nil {
		// the account is gone or disabled since: no acting for it
		a.Log.Info("e-mail to a plugin: the sender's account cannot act", "plugin", pluginID, "user", *userID, "err", err)
		return nil, nil
	}
	return &sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: p.Language, Identity: p}, nil
}

// actedFor is the person a call acts for, for the audit log.
func actedFor(c *sdkhost.Call) any {
	if c == nil {
		return nil
	}
	if p, ok := c.Identity.(*identity.Principal); ok {
		return p.UserID
	}
	return nil
}

// MailPlugin is a plugin a person can e-mail, with whether it may act for
// that person.
type MailPlugin struct {
	Plugin    string            `json:"plugin"`
	Name      map[string]string `json:"name"`
	Addresses []string          `json:"addresses"`
	// Act: it acts for the person (their choice, or the trust of the
	// administration when they did not choose).
	Act bool `json:"act"`
	// Chosen: the person chose themselves; Trusted: the administration
	// trusts the plugin.
	Chosen  bool `json:"chosen"`
	Trusted bool `json:"trusted"`
}

// MyMailPlugins lists the plugins with approved addresses for e-mail, for
// the person of ctx.
func (a *App) MyMailPlugins(ctx context.Context) ([]MailPlugin, error) {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	out := []MailPlugin{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out, nil
	}
	cfg := a.Config.Get()
	box := cfg.Mail.Inbound.Address
	if box == "" || cfg.Mail.Inbound.IMAPHost == "" {
		return out, nil
	}
	chosen := map[string]bool{}
	rows, err := a.DB.Query(ctx, `SELECT plugin, act FROM sdk_mail_act WHERE user_id = $1`, uid)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p string
		var act bool
		if err := rows.Scan(&p, &act); err != nil {
			rows.Close()
			return nil, err
		}
		chosen[p] = act
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	names := map[string]map[string]string{}
	for _, info := range a.Instance.SDK.List() {
		names[info.ID] = info.Name
	}
	index := map[string]int{}
	for _, ma := range a.Instance.SDK.MailAddresses() {
		opts := cfg.Plugins.SDKOptions[ma.Plugin]
		if !slices.Contains(opts.MailAddresses, ma.Def.GetAddress()) {
			continue
		}
		i, ok := index[ma.Plugin]
		if !ok {
			act, has := chosen[ma.Plugin]
			if !has {
				act = opts.MailTrust
			}
			out = append(out, MailPlugin{Plugin: ma.Plugin, Name: names[ma.Plugin], Addresses: []string{}, Act: act, Chosen: has, Trusted: opts.MailTrust})
			i = len(out) - 1
			index[ma.Plugin] = i
		}
		out[i].Addresses = append(out[i].Addresses, fullAddress(box, ma.Def.GetAddress()))
	}
	return out, nil
}

// SetMyMailAct sets whether the plugin may act for the person of ctx when
// they e-mail it (audited).
func (a *App) SetMyMailAct(ctx context.Context, pluginID string, act bool) error {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return apperr.ErrUnauthorized
	}
	list, err := a.MyMailPlugins(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(list, func(m MailPlugin) bool { return m.Plugin == pluginID }) {
		return apperr.NotFound("plugin for e-mail")
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO sdk_mail_act (user_id, plugin, act) VALUES ($1, $2, $3)
			ON CONFLICT (user_id, plugin) DO UPDATE SET act = EXCLUDED.act, updated_at = now()`, uid, pluginID, act); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "plugin.mail.act", "user", uid, nil, map[string]any{"plugin": pluginID, "act": act})
	})
}

// inboundMailFailed waits longer after each failed attempt; after the
// last one the mail is failed (and kept).
func (a *App) inboundMailFailed(ctx context.Context, cfg *config.Config, id int64, pluginID string, attempts int, callErr error) error {
	reason := previewText(callErr.Error(), 300)
	if int64(attempts) >= limits.Value(cfg, limits.SDKMailInAttempts) {
		return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE sdk_inbound_mail SET status = 'failed', reason = $2, done_at = now() WHERE id = $1`, id, reason); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "plugin.mail.failed", "plugin", 0, nil, map[string]any{"plugin": pluginID, "mail": id, "error": reason})
		})
	}
	wait := time.Minute << min(attempts-1, 8) // 1 minute … about 4 hours
	_, err := a.DB.Exec(ctx, `UPDATE sdk_inbound_mail SET reason = $2, next_at = now() + make_interval(secs => $3) WHERE id = $1`, id, reason, wait.Seconds())
	return err
}

// replyInboundMail sends the answer of the plugin, in the transaction of
// the delivery: only to a checked sender, never to an automatic mail,
// within the limit per sender and hour.
func (a *App) replyInboundMail(ctx context.Context, tx pgx.Tx, cfg *config.Config, pluginID, from string, checked, auto bool, req *pluginv1.ReceiveMailRequest, reply string) (bool, error) {
	reply = strings.TrimSpace(reply)
	if reply == "" || !checked || auto || from == "" {
		return false, nil
	}
	var recent int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM sdk_inbound_mail WHERE from_address = $1 AND replied_at > now() - interval '1 hour'`, from).Scan(&recent); err != nil {
		return false, err
	}
	if int64(recent) >= limits.Value(cfg, limits.SDKMailInRepliesPerHour) {
		return false, nil
	}
	if r := []rune(reply); len(r) > maxReplyChars {
		reply = string(r[:maxReplyChars])
	}
	subject := req.GetSubject()
	if !strings.HasPrefix(strings.ToLower(subject), "re:") {
		subject = "Re: " + subject
	}
	m := mail.Message{To: []string{from}, Subject: previewText(subject, 200), Text: reply, Source: pluginID,
		Ref: "plugin-mail", Owner: -1, NoReport: true, AutoReply: true}
	if mail.ValidMessageID(req.GetMessageId()) {
		m.InReplyTo = req.GetMessageId()
	}
	if _, err := a.Mail.Enqueue(ctx, tx, m); err != nil {
		return false, err
	}
	return true, nil
}

// InboundMail is an entry of the list of e-mails to a plugin, for the
// administration (without the content).
type InboundMail struct {
	ID          int64      `json:"id"`
	Address     string     `json:"address"`
	Recipient   string     `json:"recipient"`
	FromAddress string     `json:"from_address"`
	Checked     bool       `json:"checked"`
	Person      bool       `json:"person"`
	Auto        bool       `json:"auto"`
	Status      string     `json:"status"`
	Reason      string     `json:"reason"`
	Attempts    int        `json:"attempts"`
	CreatedAt   time.Time  `json:"created_at"`
	DoneAt      *time.Time `json:"done_at"`
	Replied     bool       `json:"replied"`
}

// maxInboundList bounds the list of e-mails shown per plugin.
const maxInboundList = 200

// InboundMails lists the latest e-mails to the plugin, failed ones first.
func (a *App) InboundMails(ctx context.Context, pluginID string) ([]InboundMail, error) {
	rows, err := a.DB.Query(ctx, `SELECT id, address, recipient, from_address, checked, user_id IS NOT NULL, auto, status, reason, attempts, created_at, done_at, replied_at IS NOT NULL
		FROM sdk_inbound_mail WHERE plugin = $1 ORDER BY status = 'failed' DESC, created_at DESC, id DESC LIMIT $2`, pluginID, maxInboundList)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (InboundMail, error) {
		var m InboundMail
		return m, r.Scan(&m.ID, &m.Address, &m.Recipient, &m.FromAddress, &m.Checked, &m.Person, &m.Auto, &m.Status, &m.Reason, &m.Attempts, &m.CreatedAt, &m.DoneAt, &m.Replied)
	})
}

// ErrNoFailedMail: there is no failed e-mail with that id for the plugin.
var ErrNoFailedMail = errors.New("no failed e-mail")

// RetryInboundMail hands a failed e-mail to the plugin again, with the
// attempts counted anew; in the audit log.
func (a *App) RetryInboundMail(ctx context.Context, pluginID string, id int64) error {
	return a.failedMail(ctx, pluginID, id, "plugin.mail.retry",
		`UPDATE sdk_inbound_mail SET status = 'queued', attempts = 0, next_at = now(), done_at = NULL WHERE id = $1 AND plugin = $2 AND status = 'failed'`)
}

// DiscardInboundMail removes a failed e-mail with its content; the audit
// log keeps that it was there and who discarded it.
func (a *App) DiscardInboundMail(ctx context.Context, pluginID string, id int64) error {
	return a.failedMail(ctx, pluginID, id, "plugin.mail.discard",
		`DELETE FROM sdk_inbound_mail WHERE id = $1 AND plugin = $2 AND status = 'failed'`)
}

func (a *App) failedMail(ctx context.Context, pluginID string, id int64, action, sql string) error {
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var from, reason string
		if err := tx.QueryRow(ctx, `SELECT from_address, reason FROM sdk_inbound_mail WHERE id = $1 AND plugin = $2 AND status = 'failed' FOR UPDATE`,
			id, pluginID).Scan(&from, &reason); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, sql, id, pluginID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, action, "plugin", 0, nil, map[string]any{"plugin": pluginID, "mail": id, "from": from, "error": reason})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoFailedMail
	}
	if err == nil && action == "plugin.mail.retry" && a.Workers != nil {
		a.Workers.Trigger("plugin.mail.deliver")
	}
	return err
}
