// Package notify stores notifications in the wiki (the bell in the header)
// and sends them by e-mail unless the recipient switched that off for the
// kind of notification in the profile (default: on). Plugins use it through
// coreplugin.Host.Notify (e.g. mentions, sharing). Plugins of chat services
// add channels (RegisterChannel) that deliver notifications to a chat too.
package notify

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/mail"
)

// Notification is one message for a user.
type Notification struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind"` // e.g. mention, share (plugins: <plugin id>.<kind>)
	Title string `json:"title"`
	Body  string `json:"body"`
	Link  string `json:"link"` // path in the wiki, e.g. /e/12
	Actor string `json:"actor"`
	// ActorID: the person who caused it, only for a recipient who may open
	// that person (set by the API with content.PeopleRefs)
	ActorID *int64 `json:"actor_id,omitempty"`
	// ActorUser is the raw id of the actor (never sent)
	ActorUser  *int64     `json:"-"`
	EntityType string     `json:"entity_type"`
	EntityID   *int64     `json:"entity_id"`
	CreatedAt  time.Time  `json:"created_at"`
	ReadAt     *time.Time `json:"read_at"`
	// Popup: shown once as a dialog on the next page load of the recipient
	// (then marked read); it stays in the list of notifications.
	Popup bool `json:"popup"`
}

// Lengths of the text of a pop-up (plain text; longer ones are cut).
const (
	PopupTitleMax = 200
	PopupBodyMax  = 2000
)

// Message is what is sent; Title and Body are built per recipient (language).
type Message struct {
	Kind       string
	EntityType string
	EntityID   int64
	Link       string
	// Text returns title and body in the language of the recipient.
	Text func(lang string) (title, body string)
	// Popup: the recipient sees the message once as a dialog on the next
	// page load as well (plain text, at most PopupTitleMax and PopupBodyMax
	// characters).
	Popup bool
	// ToActor: the person who acted is told as well. Normally nobody is
	// told about their own step; a receipt (of a request to delete one's
	// data, for example) is the exception.
	ToActor bool
}

// RegisterKind declares a kind of notification; users can switch its
// e-mails on and off in the profile (UI string notify.kind.<kind>, or the
// key labelKey of the plugin).
func RegisterKind(kind, labelKey string) { registerKind(kind, labelKey, true) }

// RegisterKindOff declares a kind whose e-mails are off until a user
// switches them on (notifications in the wiki are always shown).
func RegisterKindOff(kind, labelKey string) { registerKind(kind, labelKey, false) }

func registerKind(kind, labelKey string, on bool) { mail.RegisterKind(kind, labelKey, on) }

// Delivery is one notification for one recipient, for a Channel.
type Delivery struct {
	UserID int64
	Lang   string
	Kind   string
	Title  string
	Body   string
	// Link is the path in the wiki (e.g. /e/12); URL the full address.
	Link, URL string
	// KindOn: the recipient has this kind of notification switched on in
	// the profile (the same switches as for e-mails).
	KindOn bool
}

// Channel delivers notifications outside the wiki, e.g. to a chat. Enqueue
// runs inside the transaction q of the notification: it only stores the
// delivery (in an outbox of the plugin, sent later with retries), so the
// notification and its delivery are stored together or not at all. It
// decides itself whether the recipient gets it (a linked account, the
// recipient's choice of kinds) and returns nil when not.
type Channel interface {
	ChannelID() string
	Enqueue(ctx context.Context, q db.Querier, d Delivery) error
}

// Service stores and sends notifications.
type Service struct {
	pool *pgxpool.Pool
	cfg  *config.Store
	mail *mail.Service

	chMu     sync.RWMutex
	channels []Channel
}

// RegisterChannel adds a channel (one per plugin id; a second registration
// replaces the first).
func (s *Service) RegisterChannel(c Channel) {
	s.chMu.Lock()
	defer s.chMu.Unlock()
	for i, x := range s.channels {
		if x.ChannelID() == c.ChannelID() {
			s.channels[i] = c
			return
		}
	}
	s.channels = append(s.channels, c)
}

func (s *Service) channelList() []Channel {
	s.chMu.RLock()
	defer s.chMu.RUnlock()
	return append([]Channel(nil), s.channels...)
}

// New creates the service.
func New(pool *pgxpool.Pool, cfg *config.Store, m *mail.Service) *Service {
	return &Service{pool: pool, cfg: cfg, mail: m}
}

// Send notifies users (the actor is never notified). It returns the number
// of recipients. All of them or none: the notifications and their e-mails
// are written in one transaction.
func (s *Service) Send(ctx context.Context, userIDs []int64, m Message) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		n, err = s.SendQ(ctx, tx, userIDs, m)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// SendQ is Send inside the transaction q of the caller: the notification
// is stored together with what it is about, or not at all. After an error
// the transaction cannot be committed.
func (s *Service) SendQ(ctx context.Context, q db.Querier, userIDs []int64, m Message) (int, error) {
	actor := identity.From(ctx).ID()
	seen := map[int64]bool{}
	var ids []int64
	for _, id := range userIDs {
		if id > 0 && (id != actor || m.ToActor) && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	us, err := s.mail.Users(ctx, q, ids)
	if err != nil {
		return 0, err
	}
	base := strings.TrimSuffix(s.cfg.Get().Server.BaseURL, "/")
	var eid *int64
	if m.EntityID != 0 {
		eid = &m.EntityID
	}
	var actorID *int64
	if actor > 0 {
		actorID = &actor
	}
	channels := s.channelList()
	n := 0
	for _, u := range us {
		title, body := m.Text(u.Lang)
		if m.Popup {
			title, body = cut(title, PopupTitleMax), cut(body, PopupBodyMax)
		}
		if _, err := q.Exec(ctx, `INSERT INTO notifications(user_id, kind, title, body, link, actor_id, entity_type, entity_id, popup) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			u.ID, m.Kind, title, body, m.Link, actorID, m.EntityType, eid, m.Popup); err != nil {
			return 0, err
		}
		n++
		url := ""
		if m.Link != "" {
			url = base + m.Link
		}
		for _, c := range channels {
			if err := c.Enqueue(ctx, q, Delivery{UserID: u.ID, Lang: u.Lang, Kind: m.Kind, Title: title, Body: body, Link: m.Link, URL: url, KindOn: u.KindOn(m.Kind)}); err != nil {
				return 0, fmt.Errorf("notification channel %s: %w", c.ChannelID(), err)
			}
		}
		if !u.Wants(m.Kind) || !s.mail.Enabled() {
			continue
		}
		text := body
		if url != "" {
			text += "\n\n" + url + "\n"
		}
		if _, err := s.mail.Enqueue(ctx, q, mail.Message{To: []string{u.Email}, Subject: title, Text: text, Source: "notify", Ref: fmt.Sprintf("%s:%s:%d", m.Kind, m.EntityType, m.EntityID), Owner: -1}); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// ListOptions select a page of the own notifications.
type ListOptions struct {
	Limit int
	// Before: only notifications older than this one (next page)
	Before int64
	// Unread: only unread ones
	Unread bool
}

// List returns the caller's notifications (newest first), the number of
// unread ones and whether there are more after this page.
func (s *Service) List(ctx context.Context, o ListOptions) ([]Notification, int, bool, error) {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return nil, 0, false, apperr.ErrUnauthorized
	}
	if o.Limit <= 0 || o.Limit > 200 {
		o.Limit = 30
	}
	rows, err := s.pool.Query(ctx, `SELECT n.id, n.kind, n.title, n.body, n.link, COALESCE(u.display_name, ''), n.actor_id, n.entity_type, n.entity_id, n.created_at, n.read_at, n.popup
		FROM notifications n LEFT JOIN users u ON u.id = n.actor_id
		WHERE n.user_id=$1 AND (NOT $3 OR n.read_at IS NULL)
		  AND ($4 = 0 OR (n.created_at, n.id) < (SELECT b.created_at, b.id FROM notifications b WHERE b.id = $4 AND b.user_id = $1))
		ORDER BY n.created_at DESC, n.id DESC LIMIT $2`, uid, o.Limit+1, o.Unread, o.Before)
	if err != nil {
		return nil, 0, false, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Notification, error) {
		var n Notification
		return n, r.Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.Link, &n.Actor, &n.ActorUser, &n.EntityType, &n.EntityID, &n.CreatedAt, &n.ReadAt, &n.Popup)
	})
	if err != nil {
		return nil, 0, false, err
	}
	more := len(list) > o.Limit
	if more {
		list = list[:o.Limit]
	}
	var unread int
	err = s.pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id=$1 AND read_at IS NULL`, uid).Scan(&unread)
	return list, unread, more, err
}

// Popups returns the unread pop-ups of the caller, oldest first, at most
// limit: the interface shows each once as a dialog and marks it read.
func (s *Service) Popups(ctx context.Context, limit int) ([]Notification, error) {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	// only the recipient's own
	rows, err := s.pool.Query(ctx, `SELECT `+notifCols+` FROM notifications n LEFT JOIN users u ON u.id = n.actor_id
		WHERE n.user_id=$1 AND n.popup AND n.read_at IS NULL ORDER BY n.created_at, n.id LIMIT $2`, uid, max(limit, 1))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanNotification)
}

const notifCols = `n.id, n.kind, n.title, n.body, n.link, COALESCE(u.display_name, ''), n.entity_type, n.entity_id, n.created_at, n.read_at, n.popup`

func scanNotification(r pgx.CollectableRow) (Notification, error) {
	var n Notification
	return n, r.Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.Link, &n.Actor, &n.EntityType, &n.EntityID, &n.CreatedAt, &n.ReadAt, &n.Popup)
}

// cut shortens a text to at most n characters (runes).
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// MarkRead marks notifications (nil: all) of the caller as read.
func (s *Service) MarkRead(ctx context.Context, ids []int64) error {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return apperr.ErrUnauthorized
	}
	_, err := s.pool.Exec(ctx, `UPDATE notifications SET read_at=now() WHERE user_id=$1 AND read_at IS NULL AND ($2::bigint[] IS NULL OR id = ANY($2))`, uid, ids)
	return err
}

// Delete removes a notification of the caller.
func (s *Service) Delete(ctx context.Context, id int64) error {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return apperr.ErrUnauthorized
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM notifications WHERE id=$1 AND user_id=$2`, id, uid)
	return err
}

// Cleanup removes read notifications older than days.
func (s *Service) Cleanup(ctx context.Context, days int) error {
	if days <= 0 {
		days = 90
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM notifications WHERE created_at < now() - make_interval(days => $1) AND read_at IS NOT NULL`, days)
	return err
}
