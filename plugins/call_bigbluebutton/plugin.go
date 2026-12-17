// Package call_bigbluebutton starts video calls with BigBlueButton from
// the wiki.
//
// A person with call.bigbluebutton.call chooses people (in the menu on
// names); the wiki opens a meeting on the BigBlueButton server, stores who
// may join and invites them with a notification of the wiki (and through
// it by e-mail and in linked chats, in the same transaction). Joining goes
// through the wiki: it checks that the person was invited and that the
// invitation is still valid, and only then makes the signed join address
// (caller as moderator, the others as viewers). People not invited cannot
// join: the meeting has a random id and guests are always denied.
package call_bigbluebutton

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

//go:embed migrations/*.sql
var migrations embed.FS

const (
	id = "call.bigbluebutton"
	// kindInvite is the kind of the invitation (switchable in the profile).
	kindInvite = id + ".invite"
)

// Plugin starts calls with BigBlueButton.
type Plugin struct {
	host *coreplugin.Host

	mu  sync.Mutex
	cl  *client
	sig string
}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Setup registers the routes and the kind of notification.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("calls", "plugin_bbb_calls.created_by", "plugin_bbb_call_members.user_id:own")
	p.host = host
	notify.RegisterKind(kindInvite, "call.bigbluebutton.kind")
	p.routes()
	return nil
}

// client returns the client for the current settings (nil: not set up).
// url is the address of the API (…/bigbluebutton/api); the shared secret
// is a secret setting (masked in the API, sealed in the database).
func (p *Plugin) client() (*client, error) {
	m := p.host.Settings()
	str := func(k string) string { v, _ := m[k].(string); return strings.TrimSpace(v) }
	api, secret, algo := strings.TrimRight(str("url"), "/"), str("shared_secret"), str("checksum")
	insecure, _ := m["insecure_http"].(bool)
	if api == "" || secret == "" {
		return nil, nil
	}
	low := strings.ToLower(api)
	if !strings.HasPrefix(low, "https://") && !(insecure && strings.HasPrefix(low, "http://")) {
		return nil, apperr.BadRequest("BigBlueButton: the address must start with https://")
	}
	if strings.ContainsAny(api, " \t\r\n?#") {
		return nil, apperr.BadRequest("BigBlueButton: the address is not valid")
	}
	if algo != "sha512" {
		algo = "sha256"
	}
	sig := api + "\x00" + secret + "\x00" + algo
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cl != nil && p.sig == sig {
		return p.cl, nil
	}
	p.cl = &client{api: api, secret: secret, algo: algo, http: &http.Client{
		Timeout: 20 * time.Second, Transport: p.host.TrustTransport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	p.sig = sig
	return p.cl, nil
}

func (p *Plugin) connected() (*client, error) {
	c, err := p.client()
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, apperr.Conflict("BigBlueButton is not set up: enter the address of its API and the shared secret")
	}
	return c, nil
}

// Call is a call as its members see it.
type Call struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Moderator bool      `json:"moderator"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// JoinURL is the signed address to join (only in the answer to the
	// caller who started the call, or to GET …/join).
	JoinURL string `json:"join_url,omitempty"`
}

// joinPath is the path in the wiki that lets a member join (the link of
// the invitation).
func joinPath(callID int64) string {
	return "/api/v1/x/" + id + "/calls/" + strconv.FormatInt(callID, 10) + "/join?redirect=1"
}

// start opens a call with the people ids and invites them.
func (p *Plugin) start(ctx context.Context, ids []int64, name string) (*Call, error) {
	pr := identity.From(ctx)
	c, err := p.connected()
	if err != nil {
		return nil, err
	}
	slices.Sort(ids)
	ids = slices.Compact(slices.DeleteFunc(ids, func(x int64) bool { return x <= 0 || x == pr.UserID }))
	max := int(p.host.Limit(id + ".invitees"))
	if len(ids) == 0 {
		return nil, apperr.BadRequest("choose at least one person to call")
	}
	if len(ids) > max {
		return nil, apperr.BadRequest("at most %d people per call", max)
	}
	// only people the caller may find (others answer like unknown ones)
	ok, err := p.host.Auth.Viewable(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, x := range ids {
		if !ok[x] {
			return nil, apperr.NotFound("person")
		}
	}
	caller := pr.DisplayName
	if caller == "" {
		caller = pr.Username
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = caller
	}
	if len([]rune(name)) > 200 {
		name = string([]rune(name)[:200])
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	meeting := hex.EncodeToString(b)
	base := strings.TrimRight(p.host.Config.Get().Server.BaseURL, "/")
	createTime, err := c.create(ctx, meeting, name, base+"/")
	if err != nil {
		return nil, apperr.Busy("BigBlueButton: %s", err.Error())
	}
	call := &Call{Name: name, Moderator: true, ExpiresAt: time.Now().Add(time.Duration(p.host.Limit(id+".hours")) * time.Hour)}
	err = pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO plugin_bbb_calls(meeting_id, name, created_by, create_time, expires_at) VALUES ($1,$2,$3,$4,$5) RETURNING id, created_at`,
			meeting, name, pr.UserID, createTime, call.ExpiresAt).Scan(&call.ID, &call.CreatedAt); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_bbb_call_members(call_id, user_id, moderator) SELECT $1, u, u=$2 FROM unnest($3::bigint[]) u`,
			call.ID, pr.UserID, append(slices.Clone(ids), pr.UserID)); err != nil {
			return err
		}
		if _, err := p.host.Notify.SendQ(ctx, tx, ids, notify.Message{Kind: kindInvite, EntityType: "call", EntityID: call.ID, Link: joinPath(call.ID), Popup: true,
			Text: func(lang string) (string, string) {
				return p.host.T(ctx, lang, "call.bigbluebutton.invite_title", map[string]string{"name": caller}),
					p.host.T(ctx, lang, "call.bigbluebutton.invite_body", map[string]string{"name": caller, "until": call.ExpiresAt.Format("2006-01-02 15:04")})
			}}); err != nil {
			return err
		}
		return audit.Log(ctx, tx, id+".start", "call", call.ID, nil, map[string]any{"people": ids})
	})
	if err != nil {
		return nil, err
	}
	call.JoinURL = c.join(meeting, createTime, pr.UserID, caller, true)
	return call, nil
}

// joinURL returns the join address of a member of a valid call.
func (p *Plugin) joinURL(ctx context.Context, callID int64) (string, error) {
	pr := identity.From(ctx)
	c, err := p.connected()
	if err != nil {
		return "", err
	}
	var meeting string
	var createTime int64
	var moderator bool
	err = p.host.DB.QueryRow(ctx, `SELECT c.meeting_id, c.create_time, m.moderator FROM plugin_bbb_calls c
		JOIN plugin_bbb_call_members m ON m.call_id=c.id AND m.user_id=$2 WHERE c.id=$1 AND c.expires_at > now()`, callID, pr.UserID).
		Scan(&meeting, &createTime, &moderator)
	if errors.Is(err, pgx.ErrNoRows) {
		// not invited, expired or unknown: the same answer
		return "", apperr.NotFound("call")
	}
	if err != nil {
		return "", err
	}
	name := pr.DisplayName
	if name == "" {
		name = pr.Username
	}
	return c.join(meeting, createTime, pr.UserID, name, moderator), nil
}

func (p *Plugin) routes() {
	host := p.host
	// POST /calls: start a call with people (users: ids)
	// action: call.bigbluebutton.start
	host.Handle("POST", "/calls", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".call"); err != nil {
			return nil, err
		}
		if identity.From(r.Context()).ID() == 0 {
			return nil, apperr.ErrUnauthorized
		}
		var in struct {
			Users []int64 `json:"users"`
			Name  string  `json:"name"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		call, err := p.start(r.Context(), in.Users, in.Name)
		if err != nil {
			return nil, err
		}
		return h.Created{V: call}, nil
	})

	// GET /calls: the valid calls one may join
	// action: call.bigbluebutton.calls
	host.Handle("GET", "/calls", func(w http.ResponseWriter, r *http.Request) (any, error) {
		uid := identity.From(r.Context()).ID()
		if uid == 0 {
			return nil, apperr.ErrUnauthorized
		}
		rows, err := host.DB.Query(r.Context(), `SELECT c.id, c.name, m.moderator, c.created_at, c.expires_at FROM plugin_bbb_calls c
			JOIN plugin_bbb_call_members m ON m.call_id=c.id AND m.user_id=$1 WHERE c.expires_at > now() ORDER BY c.id DESC LIMIT 50`, uid)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Call, error) {
			var c Call
			err := row.Scan(&c.ID, &c.Name, &c.Moderator, &c.CreatedAt, &c.ExpiresAt)
			return c, err
		})
	})

	// GET /calls/{id}/join: the join address of an invited person
	// (?redirect=1: answers with a redirect, the link of the invitation)
	// action: call.bigbluebutton.join
	host.Handle("GET", "/calls/{id}/join", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if identity.From(r.Context()).ID() == 0 {
			return nil, apperr.ErrUnauthorized
		}
		callID, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		u, err := p.joinURL(r.Context(), callID)
		if err != nil {
			return nil, err
		}
		if r.URL.Query().Get("redirect") == "1" {
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Redirect(w, r, u, http.StatusSeeOther) // #nosec G710 -- the BigBlueButton server the administration set
			return h.Handled{}, nil
		}
		return map[string]string{"join_url": u}, nil
	})

	// POST /test: reach the server with the settings
	// action: call.bigbluebutton.test
	host.Handle("POST", "/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".manage"); err != nil {
			return nil, err
		}
		c, err := p.connected()
		if err != nil {
			return nil, err
		}
		v, err := c.version(r.Context())
		if err != nil {
			return nil, apperr.Busy("BigBlueButton: %s", err.Error())
		}
		return map[string]string{"version": v}, nil
	})

	// GET /status: whether BigBlueButton is set up (for the menu on names)
	// action: call.bigbluebutton.status
	host.Handle("GET", "/status", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if identity.From(r.Context()).ID() == 0 {
			return nil, apperr.ErrUnauthorized
		}
		c, _ := p.client()
		return map[string]bool{"configured": c != nil, "may_call": host.HasPerm(r.Context(), id+".call")}, nil
	})
}
