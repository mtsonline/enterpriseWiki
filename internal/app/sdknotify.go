package app

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/notify"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Notification channels of SDK plugins (plan
// plan-sdk-benachrichtigungskanaele.md). The wiki decides who gets what:
// a person switches a channel on (off by default: the text leaves the
// wiki), and the switches per kind of notification apply as for e-mails.
// A notification is put in sdk_notify_outbox in its own transaction
// (notify.Channel); the job sdk.notify.deliver hands it to the plugin with
// a call token of the person and retries with growing pauses. A plugin
// that cannot reach the person switches the channel off for them, and the
// person is told in the wiki.

const (
	// notifyJob is the job that delivers.
	notifyJob = "sdk.notify.deliver"
	// notifyBatch is the most deliveries of one run, notifyTimeout the time
	// for one, notifyAttempts the most tries.
	notifyBatch    = 50
	notifyTimeout  = 10 * time.Second
	notifyAttempts = 8
	// notifyLease keeps a delivery from a second node while it is sent.
	notifyLease = time.Minute
	// notifyTitleRunes and notifyBodyRunes bound what goes to the plugin.
	notifyTitleRunes = 300
	notifyBodyRunes  = 4000
	// channelOffKind is the notification that a channel was switched off.
	channelOffKind = "notify_channel_off"
)

func init() { notify.RegisterKind(channelOffKind, "") }

// sdkNotifyChannel is the notify.Channel of all channels of SDK plugins.
type sdkNotifyChannel struct{ a *App }

// ChannelID implements notify.Channel.
func (sdkNotifyChannel) ChannelID() string { return "core.sdk_channels" }

// Enqueue puts the notification in the outbox of every channel the
// recipient switched on, in the transaction q of the notification.
func (c sdkNotifyChannel) Enqueue(ctx context.Context, q db.Querier, d notify.Delivery) error {
	if !d.KindOn || c.a.Instance == nil || c.a.Instance.SDK == nil {
		return nil
	}
	usable := c.a.Instance.SDK.NotifyChannels()
	if len(usable) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `SELECT plugin_id, channel FROM sdk_notify_choices WHERE user_id=$1 AND enabled`, d.UserID)
	if err != nil {
		return err
	}
	type pc struct{ plugin, channel string }
	var on []pc
	for rows.Next() {
		var x pc
		if err := rows.Scan(&x.plugin, &x.channel); err != nil {
			rows.Close()
			return err
		}
		on = append(on, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	queued := false
	for _, x := range on {
		if !slices.ContainsFunc(usable, func(u sdkplugins.NotifyChannel) bool { return u.Plugin == x.plugin && u.Def.GetName() == x.channel }) {
			continue // the plugin is gone or off: nothing waits for it
		}
		if _, err := q.Exec(ctx, `INSERT INTO sdk_notify_outbox(plugin_id, channel, user_id, lang, kind, title, body, url, delivery_id) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			x.plugin, x.channel, d.UserID, d.Lang, d.Kind, cutRunes(d.Title, notifyTitleRunes), cutRunes(d.Body, notifyBodyRunes), d.URL, newCallID()); err != nil {
			return err
		}
		queued = true
	}
	if queued {
		c.a.Workers.Trigger(notifyJob)
	}
	return nil
}

// cutRunes keeps at most n characters of s.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// deliverNotifications is the job: it sends the due deliveries.
func (a *App) deliverNotifications(ctx context.Context) error {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	type item struct {
		id                                       int64
		plugin, channel, lang, kind, title, body string
		url, deliveryID                          string
		user                                     int64
		attempts                                 int
	}
	var due []item
	// claimed with a lease: a second node skips them while they are sent
	rows, err := a.DB.Query(ctx, `UPDATE sdk_notify_outbox o SET attempts = o.attempts + 1, next_at = now() + $2::interval
		FROM (SELECT id FROM sdk_notify_outbox WHERE next_at <= now() ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED) d
		WHERE o.id = d.id
		RETURNING o.id, o.plugin_id, o.channel, o.user_id, o.lang, o.kind, o.title, o.body, o.url, o.delivery_id, o.attempts`,
		notifyBatch, strconv.Itoa(int(notifyLease.Seconds()))+" seconds")
	if err != nil {
		return err
	}
	for rows.Next() {
		var x item
		if err := rows.Scan(&x.id, &x.plugin, &x.channel, &x.user, &x.lang, &x.kind, &x.title, &x.body, &x.url, &x.deliveryID, &x.attempts); err != nil {
			rows.Close()
			return err
		}
		due = append(due, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, x := range due {
		res, err := a.deliverOne(ctx, x.plugin, x.user, x.lang, &pluginv1.DeliverRequest{Channel: x.channel, Kind: x.kind, Title: x.title,
			Text: x.body, Url: x.url, DeliveryId: x.deliveryID})
		switch {
		case err == nil && res.GetResult() == pluginv1.DeliverResponse_RESULT_DELIVERED:
			_, err = a.DB.Exec(ctx, `DELETE FROM sdk_notify_outbox WHERE id=$1`, x.id)
		case err == nil && res.GetResult() == pluginv1.DeliverResponse_RESULT_NOT_REACHABLE:
			err = a.channelUnreachable(ctx, x.plugin, x.channel, x.user, res.GetMessage())
		default:
			reason := "no valid answer"
			if err != nil {
				reason = err.Error()
			} else if res.GetMessage() != "" {
				reason = res.GetMessage()
			}
			err = a.retryNotification(ctx, x.id, x.plugin, x.attempts, reason)
		}
		if err != nil {
			a.Log.Error("SDK plugin: notification delivery", "plugin", x.plugin, "err", err)
		}
	}
	return nil
}

// deliverOne asks the plugin to deliver, with a call token of the person.
func (a *App) deliverOne(ctx context.Context, plugin string, user int64, lang string, req *pluginv1.DeliverRequest) (*pluginv1.DeliverResponse, error) {
	p, err := a.Auth.LoadPrincipal(ctx, user)
	if err != nil {
		return nil, err
	}
	req.Person = &pluginv1.PersonRef{Id: user, Username: p.Username, DisplayName: p.DisplayName}
	tctx, cancel := context.WithTimeout(identity.With(ctx, p), notifyTimeout)
	defer cancel()
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: lang, Identity: p}
	return a.Instance.SDK.Deliver(tctx, plugin, req, call)
}

// retryNotification waits longer after each try (1, 2, 4 … minutes, at
// most 4 hours); after notifyAttempts the delivery is dropped (the
// notification in the wiki stays).
func (a *App) retryNotification(ctx context.Context, id int64, plugin string, attempts int, reason string) error {
	if attempts >= notifyAttempts {
		a.Log.Warn("SDK plugin: notification not delivered, given up", "plugin", plugin, "attempts", attempts, "reason", reason)
		_, err := a.DB.Exec(ctx, `DELETE FROM sdk_notify_outbox WHERE id=$1`, id)
		return err
	}
	wait := time.Minute << min(attempts-1, 8)
	_, err := a.DB.Exec(ctx, `UPDATE sdk_notify_outbox SET next_at = now() + $2::interval, last_error = $3 WHERE id=$1`,
		id, strconv.Itoa(int(wait.Seconds()))+" seconds", cutRunes(reason, 300))
	return err
}

// channelUnreachable switches the channel off for the person, drops their
// waiting deliveries of it and tells them in the wiki, in one transaction
// (not through this channel: it is off before the notification is written).
func (a *App) channelUnreachable(ctx context.Context, plugin, channel string, user int64, message string) error {
	reason := cutRunes(strings.TrimSpace(strings.ToValidUTF8(message, "")), 300)
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE sdk_notify_choices SET enabled=false, off_reason=$4, updated_at=now() WHERE user_id=$1 AND plugin_id=$2 AND channel=$3`,
			user, plugin, channel, reason); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sdk_notify_outbox WHERE user_id=$1 AND plugin_id=$2 AND channel=$3`, user, plugin, channel); err != nil {
			return err
		}
		_, err := a.Notify.SendQ(ctx, tx, []int64{user}, notify.Message{Kind: channelOffKind, ToActor: true, Link: "/app/profile",
			Text: func(lang string) (string, string) {
				params := map[string]string{"channel": a.channelLabel(plugin, channel, lang), "reason": reason}
				return a.I18n.T(ctx, lang, "notify_channels.off_title", params), a.I18n.T(ctx, lang, "notify_channels.off_body", params)
			}})
		return err
	})
}

// channelLabel is the name of a channel in lang.
func (a *App) channelLabel(plugin, channel, lang string) string {
	for _, c := range a.Instance.SDK.NotifyChannels() {
		if c.Plugin == plugin && c.Def.GetName() == channel {
			t := c.Def.GetLabel().GetText()
			if t[lang] != "" {
				return t[lang]
			}
			return t["en"]
		}
	}
	return channel
}

// NotifyChannelInfo is a channel of an SDK plugin with the person's choice.
type NotifyChannelInfo struct {
	Plugin      string            `json:"plugin"`
	Name        string            `json:"name"`
	Labels      map[string]string `json:"labels"`
	Description map[string]string `json:"description"`
	Enabled     bool              `json:"enabled"`
	// OffReason: why the plugin switched it off ("" when the person did).
	OffReason string `json:"off_reason"`
}

// MyNotifyChannels lists the channels of the usable SDK plugins with the
// choice of the person of ctx.
func (a *App) MyNotifyChannels(ctx context.Context) ([]NotifyChannelInfo, error) {
	out := []NotifyChannelInfo{}
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out, nil
	}
	type choice struct {
		on     bool
		reason string
	}
	chosen := map[string]choice{}
	rows, err := a.DB.Query(ctx, `SELECT plugin_id, channel, enabled, off_reason FROM sdk_notify_choices WHERE user_id=$1`, uid)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p, c string
		var x choice
		if err := rows.Scan(&p, &c, &x.on, &x.reason); err != nil {
			rows.Close()
			return nil, err
		}
		chosen[p+"/"+c] = x
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, c := range a.Instance.SDK.NotifyChannels() {
		x := chosen[c.Plugin+"/"+c.Def.GetName()]
		out = append(out, NotifyChannelInfo{Plugin: c.Plugin, Name: c.Def.GetName(), Labels: c.Def.GetLabel().GetText(),
			Description: c.Def.GetDescription().GetText(), Enabled: x.on, OffReason: x.reason})
	}
	return out, nil
}

// SetMyNotifyChannel switches a channel on or off for the person of ctx
// (audited); switching it on clears the reason the plugin gave.
func (a *App) SetMyNotifyChannel(ctx context.Context, plugin, channel string, on bool) error {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return apperr.ErrUnauthorized
	}
	if a.Instance == nil || a.Instance.SDK == nil || !slices.ContainsFunc(a.Instance.SDK.NotifyChannels(), func(c sdkplugins.NotifyChannel) bool {
		return c.Plugin == plugin && c.Def.GetName() == channel
	}) {
		return apperr.NotFound("channel")
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO sdk_notify_choices(user_id, plugin_id, channel, enabled) VALUES ($1,$2,$3,$4)
			ON CONFLICT (user_id, plugin_id, channel) DO UPDATE SET enabled=EXCLUDED.enabled, off_reason='', updated_at=now()`, uid, plugin, channel, on); err != nil {
			return err
		}
		if !on {
			if _, err := tx.Exec(ctx, `DELETE FROM sdk_notify_outbox WHERE user_id=$1 AND plugin_id=$2 AND channel=$3`, uid, plugin, channel); err != nil {
				return err
			}
		}
		return audit.Log(ctx, tx, "notify.channel", "user", uid, nil, map[string]any{"plugin": plugin, "channel": channel, "enabled": on})
	})
}
