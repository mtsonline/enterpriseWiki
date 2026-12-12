package content_newsletter

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/mail"
)

// Contact is an external contact of a newsletter.
type Contact struct {
	ID             int64      `json:"id"`
	Email          string     `json:"email"`
	Name           string     `json:"name"`
	Status         string     `json:"status"`
	ConsentVersion int        `json:"consent_version"`
	CreatedAt      time.Time  `json:"created_at"`
	ConfirmedAt    *time.Time `json:"confirmed_at,omitempty"`
}

// resendGap is the least time between two confirmation mails to the same
// pending address (no mail bombing through the sign-up form).
const resendGap = 10 * time.Minute

func userID(ctx context.Context) *int64 {
	if p := identity.From(ctx); p != nil && p.UserID > 0 {
		v := p.UserID
		return &v
	}
	return nil
}

// tr translates a key of the plugin for lang.
func (s *site) tr(ctx context.Context, lang, key string, params map[string]string) string {
	return s.host.T(ctx, lang, key, params)
}

// lang is lang if the wiki offers it, else its first language.
func (s *site) lang(lang string) string {
	langs := s.host.Config.Get().I18n.Languages
	for _, l := range langs {
		if l == lang {
			return l
		}
	}
	if len(langs) > 0 {
		return langs[0]
	}
	return "en"
}

// routesContacts registers sign-up, confirmation, unsubscribing and the
// management of contacts.
func (s *site) routesContacts() {
	host := s.host

	// POST /lists/{id}/subscribe – sign up (also without an account); the
	// answer is the same for every address
	// action: content.newsletter.subscribe
	host.Handle("POST", "/lists/{id}/subscribe", func(w http.ResponseWriter, r *http.Request) (any, error) {
		lid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Email   string `json:"email"`
			Name    string `json:"name"`
			Lang    string `json:"lang"`
			Consent bool   `json:"consent"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if !in.Consent {
			return nil, apperr.BadRequest("please agree to the consent text")
		}
		addr, err := mail.ParseAddress(strings.TrimSpace(in.Email))
		if err != nil || len(addr) > 320 {
			return nil, apperr.BadRequest("invalid e-mail address")
		}
		in.Name = strings.TrimSpace(in.Name)
		if utf8.RuneCountInString(in.Name) > 200 || strings.ContainsAny(in.Name, "\r\n\x00<>") {
			return nil, apperr.BadRequest("name too long")
		}
		lang := s.lang(in.Lang)
		ctx := r.Context()
		if err := s.subscribe(ctx, lid, addr, in.Name, lang); err != nil {
			return nil, err
		}
		return h.Accepted{V: map[string]bool{"ok": true}}, nil
	})

	// POST /confirm – confirm a sign-up with the token of the mail
	// action: content.newsletter.confirm
	host.Handle("POST", "/confirm", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Token string `json:"token"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		raw, err := hex.DecodeString(in.Token)
		if err != nil || len(raw) != 32 {
			return nil, apperr.NotFound("sign-up")
		}
		sum := sha256.Sum256(raw)
		ctx := r.Context()
		var name string
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			var cid, lid int64
			// acl: proven by the token of the confirmation mail
			err := tx.QueryRow(ctx, `UPDATE plugin_newsletter_contacts c SET status='confirmed', confirmed_at=now(), token_hash=NULL
				FROM plugin_newsletter_lists l WHERE c.token_hash=$1 AND c.status='pending' AND l.id=c.list_id
				AND c.created_at > now() - make_interval(days => $2::int) RETURNING c.id, c.list_id, l.name`, sum[:], host.Limit(id+".pending_days")).Scan(&cid, &lid, &name)
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("sign-up")
			}
			if err != nil {
				return err
			}
			// a new consent ends an earlier opt-out of the address
			if _, err := tx.Exec(ctx, `DELETE FROM plugin_newsletter_optouts o USING plugin_newsletter_contacts c
				WHERE c.id=$1 AND o.list_id=c.list_id AND o.email_hash=c.email_hash`, cid); err != nil {
				return err
			}
			return audit.Log(ctx, tx, id+".confirm", "newsletter", lid, nil, map[string]int64{"contact": cid})
		})
		if err != nil {
			return nil, err
		}
		return map[string]string{"newsletter": name}, nil
	})

	// mail programs post the unsubscribe without a session or CSRF header:
	// the token of the link is the proof (Signed)
	host.Signed("POST", "/unsubscribe")
	// POST /unsubscribe?l=&h=&t= – unsubscribe with one click (also the
	// List-Unsubscribe-Post of mail programs, RFC 8058)
	// action: content.newsletter.unsubscribe
	host.Handle("POST", "/unsubscribe", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		lid, err := strconv.ParseInt(q.Get("l"), 10, 64)
		hash, herr := hex.DecodeString(q.Get("h"))
		if err != nil || herr != nil || len(hash) != 32 {
			return nil, apperr.NotFound("newsletter")
		}
		ctx := r.Context()
		var key []byte
		var name string
		// acl: proven by the token of the link (HMAC with the key of the list)
		if err := host.DB.QueryRow(ctx, `SELECT unsub_key, name FROM plugin_newsletter_lists WHERE id=$1`, lid).Scan(&key, &name); err != nil {
			return nil, apperr.NotFound("newsletter")
		}
		if !hmac.Equal([]byte(unsubToken(key, hash)), []byte(q.Get("t"))) {
			return nil, apperr.NotFound("newsletter")
		}
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO plugin_newsletter_optouts(list_id, email_hash) VALUES ($1,$2) ON CONFLICT DO NOTHING`, lid, hash); err != nil {
				return err
			}
			// the contact goes: only the hash of the address stays
			if _, err := tx.Exec(ctx, `DELETE FROM plugin_newsletter_contacts WHERE list_id=$1 AND email_hash=$2`, lid, hash); err != nil {
				return err
			}
			return audit.Log(ctx, tx, id+".unsubscribe", "newsletter", lid, nil, nil)
		})
		if err != nil {
			return nil, err
		}
		return map[string]string{"newsletter": name}, nil
	})

	// GET /lists/{id}/contacts – the external contacts of a newsletter
	// action: content.newsletter.contacts.list
	host.Handle("GET", "/lists/{id}/contacts", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, permManage); err != nil {
			return nil, err
		}
		lid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		limit := min(max(h.QueryInt(r, "limit", 100), 1), 1000)
		offset := max(h.QueryInt(r, "offset", 0), 0)
		term := strings.TrimSpace(r.URL.Query().Get("q"))
		ctx := r.Context()
		if _, err := s.list(ctx, lid); err != nil {
			return nil, err
		}
		var total int
		// acl: checked above (content.newsletter.manage)
		if err := host.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_newsletter_contacts WHERE list_id=$1 AND ($2 = '' OR email ILIKE '%'||$2||'%' OR name ILIKE '%'||$2||'%')`,
			lid, term).Scan(&total); err != nil {
			return nil, err
		}
		rows, err := host.DB.Query(ctx, `SELECT id, email, name, status, consent_version, created_at, confirmed_at FROM plugin_newsletter_contacts
			WHERE list_id=$1 AND ($2 = '' OR email ILIKE '%'||$2||'%' OR name ILIKE '%'||$2||'%') ORDER BY lower(email) LIMIT $3 OFFSET $4`, lid, term, limit, offset)
		if err != nil {
			return nil, err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Contact, error) {
			var c Contact
			return c, r.Scan(&c.ID, &c.Email, &c.Name, &c.Status, &c.ConsentVersion, &c.CreatedAt, &c.ConfirmedAt)
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"contacts": list, "total": total}, nil
	})

	// DELETE /lists/{id}/contacts/{cid} – remove a contact (without an opt-out)
	// action: content.newsletter.contacts.delete
	host.Handle("DELETE", "/lists/{id}/contacts/{cid}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, permManage); err != nil {
			return nil, err
		}
		lid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		cid, err := h.PathID(r, "cid")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `DELETE FROM plugin_newsletter_contacts WHERE id=$1 AND list_id=$2`, cid, lid)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return apperr.NotFound("contact")
			}
			return audit.Log(ctx, tx, id+".contact_delete", "newsletter", lid, map[string]int64{"contact": cid}, nil)
		})
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
}

// subscribe records a sign-up and sends the confirmation mail (in the same
// transaction). Known, confirmed addresses get nothing; pending ones get a
// new mail at most every resendGap; too many sign-ups an hour are refused.
func (s *site) subscribe(ctx context.Context, listID int64, addr, name, lang string) error {
	host := s.host
	var listName string
	var public bool
	var version int
	// acl: public sign-up, only for lists that offer it
	err := host.DB.QueryRow(ctx, `SELECT name, public_signup, consent_version FROM plugin_newsletter_lists WHERE id=$1`, listID).Scan(&listName, &public, &version)
	if err != nil || !public {
		return apperr.NotFound("newsletter")
	}
	var recent int
	if err := host.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_newsletter_contacts WHERE list_id=$1 AND mailed_at > now() - interval '1 hour' AND status='pending'`, listID).Scan(&recent); err != nil {
		return err
	}
	if int64(recent) >= host.Limit(id+".signups_per_hour") {
		return apperr.TooMany("too many sign-ups right now, please try again later")
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return err
	}
	sum := sha256.Sum256(token)
	hash := emailHash(addr)
	return db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
		var status string
		var mailed time.Time
		err := tx.QueryRow(ctx, `SELECT status, mailed_at FROM plugin_newsletter_contacts WHERE list_id=$1 AND email_hash=$2 FOR UPDATE`, listID, hash).Scan(&status, &mailed)
		switch {
		case err == nil && status == "confirmed":
			return nil // already subscribed: nothing to do, nothing to tell
		case err == nil && time.Since(mailed) < resendGap:
			return nil
		case err == nil:
			if _, err := tx.Exec(ctx, `UPDATE plugin_newsletter_contacts SET token_hash=$3, mailed_at=now(), name=$4, lang=$5, consent_version=$6, created_at=now()
				WHERE list_id=$1 AND email_hash=$2`, listID, hash, sum[:], name, lang, version); err != nil {
				return err
			}
		case errors.Is(err, pgx.ErrNoRows):
			if _, err := tx.Exec(ctx, `INSERT INTO plugin_newsletter_contacts(list_id, email, email_hash, name, lang, status, token_hash, consent_version)
				VALUES ($1,$2,$3,$4,$5,'pending',$6,$7)`, listID, addr, hash, name, lang, sum[:], version); err != nil {
				return err
			}
		default:
			return err
		}
		link := s.base() + "/app/newsletter/confirm?token=" + hex.EncodeToString(token)
		text := s.tr(ctx, lang, "content.newsletter.mail_confirm_text", map[string]string{"newsletter": listName, "link": link,
			"days": strconv.FormatInt(host.Limit(id+".pending_days"), 10)})
		_, err = host.Mail.Enqueue(ctx, tx, mail.Message{To: []string{addr}, Subject: s.tr(ctx, lang, "content.newsletter.mail_confirm_subject", map[string]string{"newsletter": listName}),
			Text: text, Source: id, Ref: fmt.Sprintf("newsletter:%d", listID), Owner: -1, NoReport: true, Priority: 1})
		return err
	})
}
