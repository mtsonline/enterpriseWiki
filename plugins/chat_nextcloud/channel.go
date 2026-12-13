package chat_nextcloud

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// ChannelID implements notify.Channel.
func (p *Plugin) ChannelID() string { return id }

// Enqueue implements notify.Channel: a notification for a person with a
// linked account goes to the linked conversation, in the transaction of
// the notification. By default only the title and the link are sent; the
// text only when the person chose so (others in the conversation may read
// it).
func (p *Plugin) Enqueue(ctx context.Context, q db.Querier, d notify.Delivery) error {
	if !p.host.Active() || !d.KindOn {
		return nil
	}
	var room string
	var full bool
	err := q.QueryRow(ctx, `SELECT room, full_text FROM plugin_chat_nextcloud_links WHERE user_id=$1 AND notify`, d.UserID).Scan(&room, &full)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("**" + oneLine(d.Title) + "**")
	if full && strings.TrimSpace(d.Body) != "" {
		b.WriteString("\n\n" + cut(strings.TrimSpace(d.Body), 4000))
	}
	if d.URL != "" {
		b.WriteString("\n\n" + d.URL)
	}
	return p.post(ctx, q, room, b.String())
}

// post queues a message of the bot for a conversation (in q's transaction).
func (p *Plugin) post(ctx context.Context, q db.Querier, room, message string) error {
	if !reRoom.MatchString(room) || strings.TrimSpace(message) == "" {
		return nil
	}
	_, err := q.Exec(ctx, `INSERT INTO plugin_chat_nextcloud_outbox(room, message, reference) VALUES ($1,$2,$3)`, room, cut(message, maxMessage), newRandom())
	if err == nil {
		p.host.Workers.Trigger(id + ".outbox")
	}
	return err
}

// deliver sends the queued messages (the outbox job; one runner in the
// cluster). A message that fails is tried again later with growing pauses;
// after the allowed attempts, or when Talk refuses it for good, it is
// dropped and logged. It also forgets old codes and random values.
func (p *Plugin) deliver(ctx context.Context) error {
	if _, err := p.host.DB.Exec(ctx, `DELETE FROM plugin_chat_nextcloud_codes WHERE expires_at < now()`); err != nil {
		return err
	}
	if _, err := p.host.DB.Exec(ctx, `DELETE FROM plugin_chat_nextcloud_seen WHERE seen_at < now() - $1::interval`, seenTTL.String()); err != nil {
		return err
	}
	c, err := p.client()
	if err != nil || c == nil {
		return nil // not set up: the messages wait
	}
	rows, err := p.host.DB.Query(ctx, `SELECT id, room, message, reference, attempts FROM plugin_chat_nextcloud_outbox
		WHERE next_at <= now() ORDER BY id LIMIT $1`, outboxBatch)
	if err != nil {
		return err
	}
	type msg struct {
		id              int64
		room, text, ref string
		attempts        int
	}
	var ms []msg
	for rows.Next() {
		var m msg
		if err := rows.Scan(&m.id, &m.room, &m.text, &m.ref, &m.attempts); err != nil {
			rows.Close()
			return err
		}
		ms = append(ms, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	maxAttempts := int(p.host.Limit(id + ".attempts"))
	for _, m := range ms {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := c.send(ctx, m.room, m.text, m.ref)
		var perm permanent
		switch {
		case err == nil:
			_, err = p.host.DB.Exec(ctx, `DELETE FROM plugin_chat_nextcloud_outbox WHERE id=$1`, m.id)
		case errors.As(err, &perm) || m.attempts+1 >= maxAttempts:
			p.host.Log.Warn("Nextcloud Talk: message dropped", "conversation", m.room, "attempts", m.attempts+1, "err", err)
			_, err = p.host.DB.Exec(ctx, `DELETE FROM plugin_chat_nextcloud_outbox WHERE id=$1`, m.id)
		default:
			wait := min(time.Minute<<min(m.attempts, 9), 6*time.Hour)
			_, err = p.host.DB.Exec(ctx, `UPDATE plugin_chat_nextcloud_outbox SET attempts=attempts+1, next_at=now()+$2::interval, last_error=$3 WHERE id=$1`,
				m.id, wait.String(), cut(err.Error(), 500))
		}
		if err != nil {
			return err
		}
	}
	return nil
}
