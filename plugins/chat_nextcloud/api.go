package chat_nextcloud

import (
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Link is the link of the own account (GET /me).
type Link struct {
	// Configured: the administration set up Nextcloud Talk.
	Configured bool `json:"configured"`
	Linked     bool `json:"linked"`
	// TalkUser is the account in Talk ("users/<id>").
	TalkUser     string     `json:"talk_user,omitempty"`
	Conversation string     `json:"conversation,omitempty"`
	Notify       bool       `json:"notify"`
	FullText     bool       `json:"full_text"`
	LinkedAt     *time.Time `json:"linked_at,omitempty"`
}

// Status is the state of the connection for the administration.
type Status struct {
	Configured bool   `json:"configured"`
	Linked     int64  `json:"linked"`
	Pending    int64  `json:"pending"`
	Failing    int64  `json:"failing"`
	LastError  string `json:"last_error,omitempty"`
	// Webhook is the address to give to `occ talk:bot:install`.
	Webhook string `json:"webhook"`
}

// codeAlphabet leaves out letters and digits that are easily confused.
const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// newCode returns a code of 10 characters (50 bits) as XXXXX-XXXXX.
func newCode() string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = codeAlphabet[int(b[i])%len(codeAlphabet)]
	}
	return string(b[:5]) + "-" + string(b[5:])
}

func (p *Plugin) routes() {
	host := p.host
	// POST /webhook: calls of Nextcloud Talk (signed; see webhook)
	// action: chat.nextcloud.webhook
	host.Handle("POST", "/webhook", p.webhook)
	host.Signed("POST", "/webhook")
	host.BodyLimit("POST", "/webhook", id+".body_kb")

	// GET /me: the link of the own account
	// action: chat.nextcloud.me
	host.Handle("GET", "/me", func(w http.ResponseWriter, r *http.Request) (any, error) {
		pr := identity.From(r.Context())
		if pr.UserID == 0 {
			return nil, apperr.ErrUnauthorized
		}
		c, _ := p.client()
		l := Link{Configured: c != nil}
		var at time.Time
		err := host.DB.QueryRow(r.Context(), `SELECT talk_user, room_name, notify, full_text, linked_at FROM plugin_chat_nextcloud_links WHERE user_id=$1`, pr.UserID).
			Scan(&l.TalkUser, &l.Conversation, &l.Notify, &l.FullText, &at)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return nil, err
		default:
			l.Linked, l.LinkedAt = true, &at
		}
		return l, nil
	})

	// POST /me/code: a new code to link the own Talk account (shown once)
	// action: chat.nextcloud.me.code
	host.Handle("POST", "/me/code", func(w http.ResponseWriter, r *http.Request) (any, error) {
		pr := identity.From(r.Context())
		if pr.UserID == 0 {
			return nil, apperr.ErrUnauthorized
		}
		if _, err := p.connected(); err != nil {
			return nil, err
		}
		code := newCode()
		hash := codeHash(code)
		expires := time.Now().Add(codeTTL)
		if _, err := host.DB.Exec(r.Context(), `INSERT INTO plugin_chat_nextcloud_codes(code_hash, user_id, expires_at) VALUES ($1,$2,$3)
			ON CONFLICT (user_id) DO UPDATE SET code_hash=EXCLUDED.code_hash, expires_at=EXCLUDED.expires_at`, hash[:], pr.UserID, expires); err != nil {
			return nil, err
		}
		return h.Created{V: map[string]any{"code": code, "command": "/wiki link " + code, "expires_at": expires}}, nil
	})

	// PUT /me: what the own notifications in Talk carry
	// action: chat.nextcloud.me.update
	host.Handle("PUT", "/me", func(w http.ResponseWriter, r *http.Request) (any, error) {
		pr := identity.From(r.Context())
		if pr.UserID == 0 {
			return nil, apperr.ErrUnauthorized
		}
		var in struct {
			Notify   *bool `json:"notify"`
			FullText *bool `json:"full_text"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		tag, err := host.DB.Exec(r.Context(), `UPDATE plugin_chat_nextcloud_links SET notify=COALESCE($2, notify), full_text=COALESCE($3, full_text) WHERE user_id=$1`,
			pr.UserID, in.Notify, in.FullText)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, apperr.NotFound("link to Nextcloud Talk")
		}
		return h.NoContent{}, nil
	})

	// DELETE /me: end the link of the own account
	// action: chat.nextcloud.me.unlink
	host.Handle("DELETE", "/me", func(w http.ResponseWriter, r *http.Request) (any, error) {
		pr := identity.From(r.Context())
		if pr.UserID == 0 {
			return nil, apperr.ErrUnauthorized
		}
		err := pgx.BeginFunc(r.Context(), host.DB, func(tx pgx.Tx) error {
			var talk string
			err := tx.QueryRow(r.Context(), `DELETE FROM plugin_chat_nextcloud_links WHERE user_id=$1 RETURNING talk_user`, pr.UserID).Scan(&talk)
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("link to Nextcloud Talk")
			}
			if err != nil {
				return err
			}
			return audit.Log(r.Context(), tx, id+".unlink", "user", pr.UserID, map[string]string{"talk_user": talk}, nil)
		})
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})

	// GET /status: the state of the connection
	// action: chat.nextcloud.status
	host.Handle("GET", "/status", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".manage"); err != nil {
			return nil, err
		}
		c, _ := p.client()
		s := Status{Configured: c != nil, Webhook: strings.TrimRight(host.Config.Get().Server.BaseURL, "/") + "/api/v1/x/" + id + "/webhook"}
		err := host.DB.QueryRow(r.Context(), `SELECT (SELECT count(*) FROM plugin_chat_nextcloud_links),
			(SELECT count(*) FROM plugin_chat_nextcloud_outbox),
			(SELECT count(*) FROM plugin_chat_nextcloud_outbox WHERE attempts > 0),
			COALESCE((SELECT last_error FROM plugin_chat_nextcloud_outbox WHERE attempts > 0 ORDER BY id DESC LIMIT 1), '')`).
			Scan(&s.Linked, &s.Pending, &s.Failing, &s.LastError)
		return s, err
	})

	// POST /test: reach Nextcloud with the settings
	// action: chat.nextcloud.test
	host.Handle("POST", "/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".manage"); err != nil {
			return nil, err
		}
		c, err := p.connected()
		if err != nil {
			return nil, err
		}
		version, err := c.status(r.Context())
		if err != nil {
			return nil, apperr.Busy("Nextcloud Talk: %s", err.Error())
		}
		return map[string]string{"version": version}, nil
	})
}
