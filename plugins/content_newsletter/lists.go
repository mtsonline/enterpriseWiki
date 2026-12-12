package content_newsletter

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// List is a newsletter.
type List struct {
	ID             int64             `json:"id"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	FromName       string            `json:"from_name"`
	ReplyTo        string            `json:"reply_to"`
	PublicSignup   bool              `json:"public_signup"`
	Consent        map[string]string `json:"consent"` // per language
	ConsentVersion int               `json:"consent_version"`
	Audience       []Subject         `json:"audience"`
	Contacts       int               `json:"contacts"` // confirmed external contacts
	Pending        int               `json:"pending"`  // sign-ups not yet confirmed
	CreatedAt      time.Time         `json:"created_at"`
}

// Subject is a part of the audience in the wiki.
type Subject struct {
	Type string `json:"type"` // user | group | role
	ID   int64  `json:"id"`
}

// MaxAudience is the most parts (people, groups, roles) of an audience.
const MaxAudience = 200

// mayUse reports whether the caller works with newsletters at all
// (manage and send include write).
func mayUse(ctx context.Context) bool { return perm.Has(ctx, permWrite) }

// check validates the settings of a list.
func (l *List) check() error {
	l.Name, l.Description, l.FromName = strings.TrimSpace(l.Name), strings.TrimSpace(l.Description), strings.TrimSpace(l.FromName)
	if l.Name == "" || utf8.RuneCountInString(l.Name) > 200 || strings.ContainsAny(l.Name, "\r\n\x00") {
		return apperr.BadRequest("a newsletter needs a name (at most 200 characters)")
	}
	if utf8.RuneCountInString(l.Description) > 2000 || utf8.RuneCountInString(l.FromName) > 200 || strings.ContainsAny(l.FromName, "\r\n\x00") {
		return apperr.BadRequest("description or sender name too long")
	}
	if l.ReplyTo = strings.TrimSpace(l.ReplyTo); l.ReplyTo != "" {
		addr, err := mail.ParseAddress(l.ReplyTo)
		if err != nil {
			return apperr.BadRequest("invalid reply address")
		}
		l.ReplyTo = addr
	}
	if l.Consent == nil {
		l.Consent = map[string]string{}
	}
	for lang, txt := range l.Consent {
		if len(lang) > 16 || utf8.RuneCountInString(txt) > 2000 {
			return apperr.BadRequest("consent text too long (at most 2000 characters)")
		}
		if strings.TrimSpace(txt) == "" {
			delete(l.Consent, lang)
		}
	}
	if l.PublicSignup && len(l.Consent) == 0 {
		return apperr.BadRequest("a newsletter with public sign-up needs a consent text")
	}
	if len(l.Audience) > MaxAudience {
		return apperr.BadRequest("at most %d people, groups and roles", MaxAudience)
	}
	for _, s := range l.Audience {
		if (s.Type != "user" && s.Type != "group" && s.Type != "role") || s.ID <= 0 {
			return apperr.BadRequest("invalid part of the audience")
		}
	}
	return nil
}

// loadLists loads lists (all if ids is nil) with audience and counts.
func (s *site) loadLists(ctx context.Context, q db.Querier, ids []int64) ([]List, error) {
	// acl: checked by the callers (permissions of the plugin)
	rows, err := q.Query(ctx, `SELECT l.id, l.name, l.description, l.from_name, l.reply_to, l.public_signup, l.consent, l.consent_version, l.created_at,
		(SELECT count(*) FROM plugin_newsletter_contacts c WHERE c.list_id=l.id AND c.status='confirmed'),
		(SELECT count(*) FROM plugin_newsletter_contacts c WHERE c.list_id=l.id AND c.status='pending'),
		COALESCE((SELECT json_agg(json_build_object('type', a.subject_type, 'id', a.subject_id) ORDER BY a.subject_type, a.subject_id)
			FROM plugin_newsletter_audience a WHERE a.list_id=l.id), '[]')
		FROM plugin_newsletter_lists l WHERE $1::bigint[] IS NULL OR l.id = ANY($1) ORDER BY lower(l.name), l.id`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (List, error) {
		var l List
		var aud []byte
		err := r.Scan(&l.ID, &l.Name, &l.Description, &l.FromName, &l.ReplyTo, &l.PublicSignup, &l.Consent, &l.ConsentVersion, &l.CreatedAt, &l.Contacts, &l.Pending, &aud)
		if err == nil {
			err = json.Unmarshal(aud, &l.Audience)
		}
		return l, err
	})
}

func (s *site) list(ctx context.Context, listID int64) (*List, error) {
	ls, err := s.loadLists(ctx, s.host.DB, []int64{listID})
	if err != nil {
		return nil, err
	}
	if len(ls) == 0 {
		return nil, apperr.NotFound("newsletter")
	}
	return &ls[0], nil
}

// storeAudience replaces the audience of a list.
func storeAudience(ctx context.Context, tx pgx.Tx, listID int64, aud []Subject) error {
	if _, err := tx.Exec(ctx, `DELETE FROM plugin_newsletter_audience WHERE list_id=$1`, listID); err != nil {
		return err
	}
	for _, a := range aud {
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_newsletter_audience(list_id, subject_type, subject_id) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, listID, a.Type, a.ID); err != nil {
			return err
		}
	}
	return nil
}

// routesLists registers the routes of the newsletters themselves.
func (s *site) routesLists() {
	host := s.host
	// GET /lists – all newsletters (for everybody who works with them)
	// action: content.newsletter.lists.list
	host.Handle("GET", "/lists", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if !mayUse(r.Context()) {
			return nil, perm.Require(r.Context(), permWrite)
		}
		ls, err := s.loadLists(r.Context(), host.DB, nil)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		return map[string]any{"lists": ls, "can_manage": perm.Has(ctx, permManage), "can_write": perm.Has(ctx, permWrite), "can_send": perm.Has(ctx, permSend)}, nil
	})

	// POST /lists – a new newsletter
	// action: content.newsletter.lists.create
	host.Handle("POST", "/lists", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, permManage); err != nil {
			return nil, err
		}
		var l List
		if err := h.Decode(r, &l); err != nil {
			return nil, err
		}
		if err := l.check(); err != nil {
			return nil, err
		}
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		ctx := r.Context()
		err := db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `INSERT INTO plugin_newsletter_lists(name, description, from_name, reply_to, public_signup, consent, unsub_key, created_by)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`, l.Name, l.Description, l.FromName, l.ReplyTo, l.PublicSignup, l.Consent, key, userID(ctx)).Scan(&l.ID); err != nil {
				return err
			}
			if err := storeAudience(ctx, tx, l.ID, l.Audience); err != nil {
				return err
			}
			return audit.Log(ctx, tx, id+".create", "newsletter", l.ID, nil, map[string]any{"name": l.Name, "public_signup": l.PublicSignup})
		})
		if err != nil {
			return nil, err
		}
		out, err := s.list(ctx, l.ID)
		if err != nil {
			return nil, err
		}
		return h.Created{V: out}, nil
	})

	// PUT /lists/{id} – change a newsletter (a changed consent text gets a new version)
	// action: content.newsletter.lists.update
	host.Handle("PUT", "/lists/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, permManage); err != nil {
			return nil, err
		}
		lid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		old, err := s.list(ctx, lid)
		if err != nil {
			return nil, err
		}
		var l List
		if err := h.Decode(r, &l); err != nil {
			return nil, err
		}
		if err := l.check(); err != nil {
			return nil, err
		}
		changed := !sameText(old.Consent, l.Consent)
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE plugin_newsletter_lists SET name=$2, description=$3, from_name=$4, reply_to=$5, public_signup=$6, consent=$7,
				consent_version = consent_version + CASE WHEN $8 THEN 1 ELSE 0 END WHERE id=$1`, lid, l.Name, l.Description, l.FromName, l.ReplyTo, l.PublicSignup, l.Consent, changed); err != nil {
				return err
			}
			if err := storeAudience(ctx, tx, lid, l.Audience); err != nil {
				return err
			}
			return audit.Log(ctx, tx, id+".update", "newsletter", lid, old, l)
		})
		if err != nil {
			return nil, err
		}
		return s.list(ctx, lid)
	})

	// DELETE /lists/{id} – delete a newsletter with its contacts and issues
	// action: content.newsletter.lists.delete
	host.Handle("DELETE", "/lists/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, permManage); err != nil {
			return nil, err
		}
		lid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			var name string
			if err := tx.QueryRow(ctx, `DELETE FROM plugin_newsletter_lists WHERE id=$1 RETURNING name`, lid).Scan(&name); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return apperr.NotFound("newsletter")
				}
				return err
			}
			return audit.Log(ctx, tx, id+".delete", "newsletter", lid, map[string]string{"name": name}, nil)
		})
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
}

func sameText(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
