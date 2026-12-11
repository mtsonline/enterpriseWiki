package chat_teams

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
	// Configured: the administration set up Microsoft Teams.
	Configured bool `json:"configured"`
	Linked     bool `json:"linked"`
	// AADObjectID is the account in Microsoft Entra.
	AADObjectID string     `json:"aad_object_id,omitempty"`
	Notify      bool       `json:"notify"`
	FullText    bool       `json:"full_text"`
	LinkedAt    *time.Time `json:"linked_at,omitempty"`
}

// Status is the state of the connection for the administration.
type Status struct {
	Configured bool   `json:"configured"`
	Linked     int64  `json:"linked"`
	Pending    int64  `json:"pending"`
	Failing    int64  `json:"failing"`
	LastError  string `json:"last_error,omitempty"`
	// Endpoint is the messaging endpoint to register for the bot.
	Endpoint string `json:"endpoint"`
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
	// POST /messages: activities of Microsoft Teams (a JWT of the Bot
	// Connector; see messages)
	// action: chat.teams.messages
	host.Handle("POST", "/messages", p.messages)
	host.Signed("POST", "/messages")
	host.BodyLimit("POST", "/messages", id+".body_kb")

	// GET /me: the link of the own account
	// action: chat.teams.me
	host.Handle("GET", "/me", func(w http.ResponseWriter, r *http.Request) (any, error) {
		pr := identity.From(r.Context())
		if pr.UserID == 0 {
			return nil, apperr.ErrUnauthorized
		}
		c, _ := p.connection()
		l := Link{Configured: c != nil}
		var at time.Time
		err := host.DB.QueryRow(r.Context(), `SELECT aad_object_id, notify, full_text, linked_at FROM plugin_chat_teams_links WHERE user_id=$1`, pr.UserID).
			Scan(&l.AADObjectID, &l.Notify, &l.FullText, &at)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return nil, err
		default:
			l.Linked, l.LinkedAt = true, &at
		}
		return l, nil
	})

	// POST /me/code: a new code to link the own Teams account (shown once)
	// action: chat.teams.me.code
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
		if _, err := host.DB.Exec(r.Context(), `INSERT INTO plugin_chat_teams_codes(code_hash, user_id, expires_at) VALUES ($1,$2,$3)
			ON CONFLICT (user_id) DO UPDATE SET code_hash=EXCLUDED.code_hash, expires_at=EXCLUDED.expires_at`, hash[:], pr.UserID, expires); err != nil {
			return nil, err
		}
		return h.Created{V: map[string]any{"code": code, "command": "link " + code, "expires_at": expires}}, nil
	})

	// PUT /me: what the own notifications in Teams carry
	// action: chat.teams.me.update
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
		tag, err := host.DB.Exec(r.Context(), `UPDATE plugin_chat_teams_links SET notify=COALESCE($2, notify), full_text=COALESCE($3, full_text) WHERE user_id=$1`,
			pr.UserID, in.Notify, in.FullText)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, apperr.NotFound("link to Microsoft Teams")
		}
		return h.NoContent{}, nil
	})

	// DELETE /me: end the link of the own account
	// action: chat.teams.me.unlink
	host.Handle("DELETE", "/me", func(w http.ResponseWriter, r *http.Request) (any, error) {
		pr := identity.From(r.Context())
		if pr.UserID == 0 {
			return nil, apperr.ErrUnauthorized
		}
		err := pgx.BeginFunc(r.Context(), host.DB, func(tx pgx.Tx) error {
			var aad string
			err := tx.QueryRow(r.Context(), `DELETE FROM plugin_chat_teams_links WHERE user_id=$1 RETURNING aad_object_id`, pr.UserID).Scan(&aad)
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("link to Microsoft Teams")
			}
			if err != nil {
				return err
			}
			return audit.Log(r.Context(), tx, id+".unlink", "user", pr.UserID, map[string]string{"aad_object_id": aad}, nil)
		})
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})

	// GET /status: the state of the connection
	// action: chat.teams.status
	host.Handle("GET", "/status", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".manage"); err != nil {
			return nil, err
		}
		c, _ := p.connection()
		s := Status{Configured: c != nil, Endpoint: strings.TrimRight(host.Config.Get().Server.BaseURL, "/") + "/api/v1/x/" + id + "/messages"}
		err := host.DB.QueryRow(r.Context(), `SELECT (SELECT count(*) FROM plugin_chat_teams_links),
			(SELECT count(*) FROM plugin_chat_teams_outbox),
			(SELECT count(*) FROM plugin_chat_teams_outbox WHERE attempts > 0),
			COALESCE((SELECT last_error FROM plugin_chat_teams_outbox WHERE attempts > 0 ORDER BY id DESC LIMIT 1), '')`).
			Scan(&s.Linked, &s.Pending, &s.Failing, &s.LastError)
		return s, err
	})

	// POST /test: get a token of the bot and the keys of the Bot Framework
	// action: chat.teams.test
	host.Handle("POST", "/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".manage"); err != nil {
			return nil, err
		}
		c, err := p.connected()
		if err != nil {
			return nil, err
		}
		if _, err := c.tokens.get(r.Context()); err != nil {
			return nil, apperr.Busy("Microsoft Teams: %s", err.Error())
		}
		if err := c.keys.load(r.Context()); err != nil {
			return nil, apperr.Busy("Microsoft Teams: %s", err.Error())
		}
		return map[string]bool{"ok": true}, nil
	})
}
