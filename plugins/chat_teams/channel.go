package chat_teams

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// maxMessage is the longest message sent (Teams takes about 28 KB).
const maxMessage = 28000

// ChannelID implements notify.Channel.
func (p *Plugin) ChannelID() string { return id }

// Enqueue implements notify.Channel: a notification for a person with a
// linked account goes to the personal chat, in the transaction of the
// notification (title and link; the text only when chosen).
func (p *Plugin) Enqueue(ctx context.Context, q db.Querier, d notify.Delivery) error {
	if !p.host.Active() || !d.KindOn {
		return nil
	}
	var to target
	var full bool
	err := q.QueryRow(ctx, `SELECT service_url, conversation_id, full_text FROM plugin_chat_teams_links WHERE user_id=$1 AND notify`, d.UserID).
		Scan(&to.service, &to.conversation, &full)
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
	return p.post(ctx, q, to, b.String())
}

// post queues a message for a conversation (in q's transaction).
func (p *Plugin) post(ctx context.Context, q db.Querier, to target, message string) error {
	if to.service == "" || to.conversation == "" || strings.TrimSpace(message) == "" {
		return nil
	}
	_, err := q.Exec(ctx, `INSERT INTO plugin_chat_teams_outbox(service_url, conversation_id, message) VALUES ($1,$2,$3)`, to.service, to.conversation, cut(message, maxMessage))
	if err == nil {
		p.host.Workers.Trigger(id + ".outbox")
	}
	return err
}

// send posts one message with the bot's token.
func (c *connection) send(ctx context.Context, to target, message string) error {
	if !c.serviceAllowed(to.service) {
		return permanent{fmt.Errorf("the service URL %q is not allowed", to.service)}
	}
	token, err := c.tokens.get(ctx)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"type": "message", "text": message, "textFormat": "markdown"})
	u := strings.TrimRight(to.service, "/") + "/v3/conversations/" + url.PathEscape(to.conversation) + "/activities"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := c.http.Do(req) // #nosec G704 -- an allowed service URL of the Bot Connector
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return nil
	case res.StatusCode == http.StatusUnauthorized:
		c.tokens.mu.Lock()
		c.tokens.token = "" // a new token next time
		c.tokens.mu.Unlock()
		return fmt.Errorf("Microsoft Teams refused the token (401)")
	case res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusBadRequest:
		return permanent{fmt.Errorf("Microsoft Teams refused the message (%d)", res.StatusCode)}
	}
	return fmt.Errorf("Microsoft Teams answered %d", res.StatusCode)
}

// deliver sends the queued messages (one runner in the cluster), retries
// with growing pauses and drops after the allowed attempts. It also forgets
// old codes and activity ids.
func (p *Plugin) deliver(ctx context.Context) error {
	if _, err := p.host.DB.Exec(ctx, `DELETE FROM plugin_chat_teams_codes WHERE expires_at < now()`); err != nil {
		return err
	}
	if _, err := p.host.DB.Exec(ctx, `DELETE FROM plugin_chat_teams_seen WHERE seen_at < now() - $1::interval`, seenTTL.String()); err != nil {
		return err
	}
	c, err := p.connection()
	if err != nil || c == nil {
		return nil
	}
	rows, err := p.host.DB.Query(ctx, `SELECT id, service_url, conversation_id, message, attempts FROM plugin_chat_teams_outbox WHERE next_at <= now() ORDER BY id LIMIT $1`, outboxBatch)
	if err != nil {
		return err
	}
	type msg struct {
		id       int64
		to       target
		text     string
		attempts int
	}
	var ms []msg
	for rows.Next() {
		var m msg
		if err := rows.Scan(&m.id, &m.to.service, &m.to.conversation, &m.text, &m.attempts); err != nil {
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
		err := c.send(ctx, m.to, m.text)
		var perm permanent
		switch {
		case err == nil:
			_, err = p.host.DB.Exec(ctx, `DELETE FROM plugin_chat_teams_outbox WHERE id=$1`, m.id)
		case errors.As(err, &perm) || m.attempts+1 >= maxAttempts:
			p.host.Log.Warn("Microsoft Teams: message dropped", "attempts", m.attempts+1, "err", err)
			_, err = p.host.DB.Exec(ctx, `DELETE FROM plugin_chat_teams_outbox WHERE id=$1`, m.id)
		default:
			wait := min(time.Minute<<min(m.attempts, 9), 6*time.Hour)
			_, err = p.host.DB.Exec(ctx, `UPDATE plugin_chat_teams_outbox SET attempts=attempts+1, next_at=now()+$2::interval, last_error=$3 WHERE id=$1`,
				m.id, wait.String(), cut(err.Error(), 500))
		}
		if err != nil {
			return err
		}
	}
	return nil
}
