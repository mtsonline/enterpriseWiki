package chat_teams

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// activity is what the Bot Connector sends (the parts used here).
type activity struct {
	Type       string `json:"type"`
	ID         string `json:"id"`
	ChannelID  string `json:"channelId"`
	ServiceURL string `json:"serviceUrl"`
	Text       string `json:"text"`
	From       struct {
		AADObjectID string `json:"aadObjectId"`
		Name        string `json:"name"`
	} `json:"from"`
	Conversation struct {
		ID               string `json:"id"`
		ConversationType string `json:"conversationType"`
		TenantID         string `json:"tenantId"`
	} `json:"conversation"`
}

// reMention is a mention of the bot in the text (in channels).
var reMention = regexp.MustCompile(`<at>[^<]*</at>`)

// messages takes an activity of Teams (POST /messages). Nothing of it is
// used before the token, the tenant, the service URL and the activity id
// are checked; the answer never says which check failed.
func (p *Plugin) messages(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	denied := apperr.ErrUnauthorized
	c, err := p.connection()
	if err != nil || c == nil {
		return nil, denied
	}
	body, err := io.ReadAll(r.Body) // limited by the route's body limit (chat.teams.body_kb)
	if err != nil {
		return nil, apperr.TooLarge("request body too large")
	}
	var a activity
	if json.Unmarshal(body, &a) != nil {
		return nil, denied
	}
	if a.ChannelID != "msteams" || !c.serviceAllowed(a.ServiceURL) {
		return nil, denied
	}
	if err := c.keys.verify(ctx, c.appID, r.Header.Get("Authorization"), a.ServiceURL); err != nil {
		p.host.Log.Info("Microsoft Teams: activity refused", "err", err)
		return nil, denied
	}
	if strings.ToLower(a.Conversation.TenantID) != c.tenant || a.ID == "" || len(a.ID) > 300 {
		return nil, denied
	}
	tag, err := p.host.DB.Exec(ctx, `INSERT INTO plugin_chat_teams_seen(activity_id) VALUES ($1) ON CONFLICT DO NOTHING`, a.ID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, denied
	}
	if a.Type == "message" {
		if err := p.message(ctx, a); err != nil {
			return nil, err
		}
	}
	return map[string]bool{"ok": true}, nil
}

// message handles a chat message: link, unlink, search, otherwise help.
// Only in the personal chat with the bot: others in a group or channel
// would read codes, notifications and hits.
func (p *Plugin) message(ctx context.Context, a activity) error {
	if !reGUID.MatchString(a.From.AADObjectID) || a.Conversation.ID == "" || len(a.Conversation.ID) > 500 {
		return nil
	}
	to := target{service: a.ServiceURL, conversation: a.Conversation.ID}
	if a.Conversation.ConversationType != "personal" {
		return p.reply(ctx, to, p.host.Config.Get().I18n.DefaultLanguage, "chat.teams.bot.personal_only", nil)
	}
	text := strings.TrimSpace(reMention.ReplaceAllString(a.Text, ""))
	f := strings.Fields(text)
	verb := ""
	if len(f) > 0 {
		verb = strings.ToLower(f[0])
	}
	switch verb {
	case "link":
		if len(f) != 2 {
			return p.reply(ctx, to, p.lang(ctx, a.From.AADObjectID), "chat.teams.bot.link_usage", nil)
		}
		return p.link(ctx, a, to, f[1])
	case "unlink":
		return p.unlink(ctx, a, to)
	case "search", "suche":
		return p.search(ctx, a, to, strings.Join(f[1:], " "))
	}
	return p.reply(ctx, to, p.lang(ctx, a.From.AADObjectID), "chat.teams.bot.help", nil)
}

// target is a conversation of Teams.
type target struct{ service, conversation string }

func (p *Plugin) link(ctx context.Context, a activity, to target, code string) error {
	hash := codeHash(code)
	return pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		var uid int64
		err := tx.QueryRow(ctx, `DELETE FROM plugin_chat_teams_codes WHERE code_hash=$1 AND expires_at > now() RETURNING user_id`, hash[:]).Scan(&uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return p.replyQ(ctx, tx, to, p.lang(ctx, a.From.AADObjectID), "chat.teams.bot.link_invalid", nil)
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM plugin_chat_teams_links WHERE aad_object_id=$1 AND user_id<>$2`, strings.ToLower(a.From.AADObjectID), uid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_chat_teams_links(user_id, aad_object_id, tenant_id, service_url, conversation_id) VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (user_id) DO UPDATE SET aad_object_id=EXCLUDED.aad_object_id, tenant_id=EXCLUDED.tenant_id, service_url=EXCLUDED.service_url,
			conversation_id=EXCLUDED.conversation_id, linked_at=now()`,
			uid, strings.ToLower(a.From.AADObjectID), strings.ToLower(a.Conversation.TenantID), to.service, to.conversation); err != nil {
			return err
		}
		actx := identity.With(ctx, &identity.Principal{UserID: uid, Via: id})
		if err := audit.Log(actx, tx, id+".link", "user", uid, nil, map[string]string{"aad_object_id": strings.ToLower(a.From.AADObjectID)}); err != nil {
			return err
		}
		return p.replyQ(ctx, tx, to, p.langOf(ctx, tx, uid), "chat.teams.bot.linked", nil)
	})
}

func (p *Plugin) unlink(ctx context.Context, a activity, to target) error {
	return pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		var uid int64
		err := tx.QueryRow(ctx, `DELETE FROM plugin_chat_teams_links WHERE aad_object_id=$1 RETURNING user_id`, strings.ToLower(a.From.AADObjectID)).Scan(&uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return p.replyQ(ctx, tx, to, p.host.Config.Get().I18n.DefaultLanguage, "chat.teams.bot.not_linked", nil)
		}
		if err != nil {
			return err
		}
		actx := identity.With(ctx, &identity.Principal{UserID: uid, Via: id})
		if err := audit.Log(actx, tx, id+".unlink", "user", uid, map[string]string{"aad_object_id": strings.ToLower(a.From.AADObjectID)}, nil); err != nil {
			return err
		}
		return p.replyQ(ctx, tx, to, p.langOf(ctx, tx, uid), "chat.teams.bot.unlinked", nil)
	})
}

func (p *Plugin) search(ctx context.Context, a activity, to target, words string) error {
	var uid int64
	err := p.host.DB.QueryRow(ctx, `SELECT user_id FROM plugin_chat_teams_links WHERE aad_object_id=$1`, strings.ToLower(a.From.AADObjectID)).Scan(&uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return p.reply(ctx, to, p.host.Config.Get().I18n.DefaultLanguage, "chat.teams.bot.not_linked", nil)
	}
	if err != nil {
		return err
	}
	lang := p.langOf(ctx, p.host.DB, uid)
	words = strings.TrimSpace(words)
	if words == "" || utf8.RuneCountInString(words) > 200 {
		return p.reply(ctx, to, lang, "chat.teams.bot.search_usage", nil)
	}
	pr, err := p.host.Auth.LoadPrincipal(ctx, uid)
	if err != nil {
		return nil
	}
	pr.Via = id
	res, err := p.host.Content.Search(identity.With(ctx, pr), words, nil, lang, int(p.host.Limit(id+".search_hits")))
	if err != nil {
		return p.reply(ctx, to, lang, "chat.teams.bot.search_failed", nil)
	}
	if len(res.Elements) == 0 {
		return p.reply(ctx, to, lang, "chat.teams.bot.search_none", map[string]string{"words": words})
	}
	base := strings.TrimRight(p.host.Config.Get().Server.BaseURL, "/")
	var b strings.Builder
	b.WriteString(p.host.T(ctx, lang, "chat.teams.bot.search_hits", map[string]string{"words": words}))
	for _, h := range res.Elements {
		fmt.Fprintf(&b, "\n\n- %s: %s/e/%d", oneLine(h.Title), base, h.ElementID)
	}
	return p.post(ctx, p.host.DB, to, b.String())
}

// lang returns the language of the wiki account linked to a Teams account.
func (p *Plugin) lang(ctx context.Context, aad string) string {
	var uid int64
	if p.host.DB.QueryRow(ctx, `SELECT user_id FROM plugin_chat_teams_links WHERE aad_object_id=$1`, strings.ToLower(aad)).Scan(&uid) == nil {
		return p.langOf(ctx, p.host.DB, uid)
	}
	return p.host.Config.Get().I18n.DefaultLanguage
}

func (p *Plugin) langOf(ctx context.Context, q db.Querier, uid int64) string {
	us, err := p.host.Mail.Users(ctx, q, []int64{uid})
	if err != nil || len(us) == 0 {
		return p.host.Config.Get().I18n.DefaultLanguage
	}
	return us[0].Lang
}

func (p *Plugin) reply(ctx context.Context, to target, lang, key string, params map[string]string) error {
	return p.replyQ(ctx, p.host.DB, to, lang, key, params)
}

func (p *Plugin) replyQ(ctx context.Context, q db.Querier, to target, lang, key string, params map[string]string) error {
	return p.post(ctx, q, to, p.host.T(ctx, lang, key, params))
}

// codeHash is the stored form of a code (case and dashes do not matter).
func codeHash(code string) [32]byte {
	c := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	return sha256.Sum256([]byte(c))
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// oneLine keeps a title on one line and without Markdown of its own.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return cut(strings.NewReplacer("[", "(", "]", ")", "*", "", "`", "'", "<", "‹", ">", "›").Replace(s), 200)
}
