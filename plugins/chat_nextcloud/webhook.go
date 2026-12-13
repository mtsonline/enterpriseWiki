package chat_nextcloud

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// webhook takes a call of Nextcloud Talk (POST /webhook). Nothing of the
// request is used before the sender, the signature and the random value
// are checked; the answer never says which check failed.
func (p *Plugin) webhook(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	denied := apperr.Forbidden("invalid signature")
	c, err := p.client()
	if err != nil || c == nil {
		return nil, denied
	}
	body, err := io.ReadAll(r.Body) // limited by the route's body limit (chat.nextcloud.body_kb)
	if err != nil {
		return nil, apperr.TooLarge("request body too large")
	}
	// the reason goes to the log of the wiki only (for the administration)
	if b := strings.TrimRight(r.Header.Get("X-Nextcloud-Talk-Backend"), "/"); b != c.base {
		p.host.Log.Warn("Nextcloud Talk: webhook of another server refused (the address set in Nextcloud, overwrite.cli.url, must be the one set here)", "backend", b, "set", c.base)
		return nil, denied
	}
	random := r.Header.Get("X-Nextcloud-Talk-Random")
	if !verify(c.secret, random, r.Header.Get("X-Nextcloud-Talk-Signature"), body) {
		p.host.Log.Warn("Nextcloud Talk: webhook with a wrong signature refused (check the secret of the bot)")
		return nil, denied
	}
	// a signed request is taken once (a recorded one cannot be sent again)
	tag, err := p.host.DB.Exec(ctx, `INSERT INTO plugin_chat_nextcloud_seen(random) VALUES ($1) ON CONFLICT DO NOTHING`, random)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, denied
	}
	var a activity
	if json.Unmarshal(body, &a) != nil {
		return nil, apperr.BadRequest("Nextcloud Talk: the message is not valid")
	}
	if err := p.message(ctx, a); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

// message handles a chat message: only commands starting with "/wiki",
// only from persons (never from bots or guests) in a valid conversation.
func (p *Plugin) message(ctx context.Context, a activity) error {
	text := strings.TrimSpace(a.text())
	cmd, ok := strings.CutPrefix(text, "/wiki")
	if !ok || (cmd != "" && cmd[0] != ' ' && cmd[0] != '\n') {
		return nil
	}
	talkUser, ok := strings.CutPrefix(a.Actor.ID, "users/")
	if a.Actor.Type != "Person" || !ok || talkUser == "" || len(a.Actor.ID) > 200 || !reRoom.MatchString(a.Target.ID) {
		return nil
	}
	f := strings.Fields(cmd)
	verb := ""
	if len(f) > 0 {
		verb = strings.ToLower(f[0])
	}
	room := a.Target.ID
	switch verb {
	case "link":
		if len(f) != 2 {
			return p.reply(ctx, room, p.lang(ctx, a.Actor.ID), "chat.nextcloud.bot.link_usage", nil)
		}
		return p.link(ctx, a, f[1])
	case "unlink":
		return p.unlink(ctx, a)
	case "search", "suche":
		return p.search(ctx, a, strings.Join(f[1:], " "))
	}
	return p.reply(ctx, room, p.lang(ctx, a.Actor.ID), "chat.nextcloud.bot.help", nil)
}

// link connects the Talk account of the sender with the wiki account the
// code was given to; the conversation gets the notifications.
func (p *Plugin) link(ctx context.Context, a activity, code string) error {
	room := a.Target.ID
	hash := codeHash(code)
	return pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		var uid int64
		err := tx.QueryRow(ctx, `DELETE FROM plugin_chat_nextcloud_codes WHERE code_hash=$1 AND expires_at > now() RETURNING user_id`, hash[:]).Scan(&uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return p.replyQ(ctx, tx, room, p.lang(ctx, a.Actor.ID), "chat.nextcloud.bot.link_invalid", nil)
		}
		if err != nil {
			return err
		}
		// the Talk account may be linked to another wiki account already:
		// that link ends (one Talk account, one wiki account)
		if _, err := tx.Exec(ctx, `DELETE FROM plugin_chat_nextcloud_links WHERE talk_user=$1 AND user_id<>$2`, a.Actor.ID, uid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_chat_nextcloud_links(user_id, talk_user, room, room_name) VALUES ($1,$2,$3,$4)
			ON CONFLICT (user_id) DO UPDATE SET talk_user=EXCLUDED.talk_user, room=EXCLUDED.room, room_name=EXCLUDED.room_name, linked_at=now()`,
			uid, a.Actor.ID, room, cut(a.Target.Name, 200)); err != nil {
			return err
		}
		actx := identity.With(ctx, &identity.Principal{UserID: uid, Via: id})
		if err := audit.Log(actx, tx, id+".link", "user", uid, nil, map[string]string{"talk_user": a.Actor.ID, "conversation": cut(a.Target.Name, 200)}); err != nil {
			return err
		}
		return p.replyQ(ctx, tx, room, p.langOf(ctx, tx, uid), "chat.nextcloud.bot.linked", map[string]string{"conversation": cut(a.Target.Name, 200)})
	})
}

// unlink ends the link of the sender.
func (p *Plugin) unlink(ctx context.Context, a activity) error {
	return pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		var uid int64
		err := tx.QueryRow(ctx, `DELETE FROM plugin_chat_nextcloud_links WHERE talk_user=$1 RETURNING user_id`, a.Actor.ID).Scan(&uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return p.replyQ(ctx, tx, a.Target.ID, p.lang(ctx, a.Actor.ID), "chat.nextcloud.bot.not_linked", nil)
		}
		if err != nil {
			return err
		}
		actx := identity.With(ctx, &identity.Principal{UserID: uid, Via: id})
		if err := audit.Log(actx, tx, id+".unlink", "user", uid, map[string]string{"talk_user": a.Actor.ID}, nil); err != nil {
			return err
		}
		return p.replyQ(ctx, tx, a.Target.ID, p.langOf(ctx, tx, uid), "chat.nextcloud.bot.unlinked", nil)
	})
}

// search answers with pages the linked person may see, only in the linked
// conversation.
func (p *Plugin) search(ctx context.Context, a activity, words string) error {
	room := a.Target.ID
	var uid int64
	var linkedRoom string
	err := p.host.DB.QueryRow(ctx, `SELECT user_id, room FROM plugin_chat_nextcloud_links WHERE talk_user=$1`, a.Actor.ID).Scan(&uid, &linkedRoom)
	if errors.Is(err, pgx.ErrNoRows) {
		return p.reply(ctx, room, p.lang(ctx, a.Actor.ID), "chat.nextcloud.bot.not_linked", nil)
	}
	if err != nil {
		return err
	}
	lang := p.langOf(ctx, p.host.DB, uid)
	if room != linkedRoom {
		return p.reply(ctx, room, lang, "chat.nextcloud.bot.search_elsewhere", nil)
	}
	words = strings.TrimSpace(words)
	if words == "" || utf8.RuneCountInString(words) > 200 {
		return p.reply(ctx, room, lang, "chat.nextcloud.bot.search_usage", nil)
	}
	pr, err := p.host.Auth.LoadPrincipal(ctx, uid)
	if err != nil {
		return nil // the account is no longer active: no answer
	}
	pr.Via = id
	res, err := p.host.Content.Search(identity.With(ctx, pr), words, nil, lang, int(p.host.Limit(id+".search_hits")))
	if err != nil {
		return p.reply(ctx, room, lang, "chat.nextcloud.bot.search_failed", nil)
	}
	if len(res.Elements) == 0 {
		return p.reply(ctx, room, lang, "chat.nextcloud.bot.search_none", map[string]string{"words": words})
	}
	base := strings.TrimRight(p.host.Config.Get().Server.BaseURL, "/")
	var b strings.Builder
	b.WriteString(p.host.T(ctx, lang, "chat.nextcloud.bot.search_hits", map[string]string{"words": words}))
	for _, h := range res.Elements {
		fmt.Fprintf(&b, "\n- %s: %s/e/%d", oneLine(h.Title), base, h.ElementID)
	}
	return p.post(ctx, p.host.DB, room, b.String())
}

// lang returns the language of the wiki account linked to talkUser, or
// the default language of the site.
func (p *Plugin) lang(ctx context.Context, talkUser string) string {
	var uid int64
	if p.host.DB.QueryRow(ctx, `SELECT user_id FROM plugin_chat_nextcloud_links WHERE talk_user=$1`, talkUser).Scan(&uid) == nil {
		return p.langOf(ctx, p.host.DB, uid)
	}
	return p.host.Config.Get().I18n.DefaultLanguage
}

// langOf returns the language of a wiki account (or the site's default).
func (p *Plugin) langOf(ctx context.Context, q db.Querier, uid int64) string {
	us, err := p.host.Mail.Users(ctx, q, []int64{uid})
	if err != nil || len(us) == 0 {
		return p.host.Config.Get().I18n.DefaultLanguage
	}
	return us[0].Lang
}

// reply queues a translated answer of the bot.
func (p *Plugin) reply(ctx context.Context, room, lang, key string, params map[string]string) error {
	return p.replyQ(ctx, p.host.DB, room, lang, key, params)
}

func (p *Plugin) replyQ(ctx context.Context, q db.Querier, room, lang, key string, params map[string]string) error {
	return p.post(ctx, q, room, p.host.T(ctx, lang, key, params))
}

// codeHash is the stored form of a code (case and dashes do not matter).
func codeHash(code string) [32]byte {
	c := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	return sha256.Sum256([]byte(c))
}

// cut shortens s to at most n characters (whole characters).
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// oneLine keeps a title on one line of the chat (no Markdown of its own).
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return cut(strings.NewReplacer("[", "(", "]", ")", "*", "", "`", "'").Replace(s), 200)
}
