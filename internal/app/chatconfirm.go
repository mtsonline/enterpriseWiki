package app

// Changes asked for in chat (decision of the project owner of 29.12.2026,
// proposal A2). A plugin with chat services never changes anything itself
// from a chat: its call token of the person found by a chat account only
// reads (sdkchat.go). For a change it asks the wiki
// (Connections.RequestConfirmation) with an action of chat_actions and its
// input; the wiki checks it and keeps it with a one-time code. The plugin
// shows a button "Confirm in the wiki" with the address
// /app/chat-confirm/<code>. Only there, signed in as always (two factors, a
// fresh sign-in where the action needs one), does the person confirm or
// refuse; then the wiki runs the action through its API with the person's
// full rights. A click in the chat only proves that someone uses the chat
// account, so it never suffices.
//
// Rules:
//   - Only changing actions of chat_actions: the plugin's own, or of the
//     core with no global permission (the administration), not below
//     /api/v1/admin/, /instance/ or /keys/, and not the rights of
//     categories (core.category.manage, members, settings).
//   - Another code, another person, an expired or used request: "not
//     found", never a hint whether the code exists.
//   - Audit: asked for (plugin.chat.request), confirmed, refused, failed,
//     expired; the plugin learns the outcome by an event about
//     chat.confirmation/<id> (core.chat.confirmed, …) in the same
//     transaction.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/actions"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

const (
	// maxChatBody is the largest input of an action asked for in chat.
	maxChatBody = 64 << 10
	// maxChatSummary is the longest summary of the plugin, in characters.
	maxChatSummary = 500
	// maxOpenChatRequests bounds the open requests of one person.
	maxOpenChatRequests = 20
)

// chatDeniedPermissions are category permissions over rights and settings
// of categories: never asked for in chat.
var chatDeniedPermissions = []string{"core.category.manage", "core.categories.members", "core.categories.settings"}

// chatDeniedPaths are areas of the API never asked for in chat.
var chatDeniedPaths = []string{"/api/v1/admin/", "/api/v1/instance/", "/api/v1/keys/"}

// ChatConfirmation is a change asked for in chat, as the person sees it.
type ChatConfirmation struct {
	ID      int64  `json:"id"`
	Plugin  string `json:"plugin"`
	Action  string `json:"action"`
	Method  string `json:"method"`
	Path    string `json:"path"`
	Body    any    `json:"body,omitempty"`
	Summary string `json:"summary"`
	Status  string `json:"status"`
	// ActionSummary is what the wiki says the action does, by language.
	ActionSummary map[string]string `json:"action_summary"`
	CreatedAt     time.Time         `json:"created_at"`
	ExpiresAt     time.Time         `json:"expires_at"`
}

// chatAction is an action that may be asked for in chat.
type chatAction struct {
	method, path string
	params       []string
	body         *jsonschema.Schema
	hasBody      bool
	summary      map[string]string
}

// RequestConfirmation implements sdkhost.ConnectionsBackend.
func (b sdkConnections) RequestConfirmation(ctx context.Context, q sdkhost.ConnectionQuery, req *pluginv1.RequestConfirmationRequest) (*pluginv1.RequestConfirmationResponse, error) {
	c := q.Caller
	a := b.in.Site(c.Site)
	if a == nil {
		return nil, status.Error(codes.FailedPrecondition, "the site of the call is not open")
	}
	reader, _ := c.Identity.(*identity.Principal)
	uid := reader.ID()
	if uid <= 0 {
		return nil, status.Error(codes.FailedPrecondition, "a change is asked for with the call token of a person")
	}
	allowed, own := b.in.SDK.ChatActions(q.PluginID)
	if !slices.Contains(allowed, req.GetAction()) {
		return nil, status.Error(codes.PermissionDenied, "chat_actions of the manifest do not name this action")
	}
	act, err := resolveChatAction(q.PluginID, req.GetAction(), own)
	if err != nil {
		return nil, err
	}
	summary := strings.TrimSpace(req.GetSummary())
	if summary == "" || utf8.RuneCountInString(summary) > maxChatSummary || strings.ContainsAny(summary, "\x00") {
		return nil, status.Errorf(codes.InvalidArgument, "the summary has 1 to %d characters", maxChatSummary)
	}
	path, err := fillChatPath(act, req.GetPathParams())
	if err != nil {
		return nil, err
	}
	var body any
	if raw := strings.TrimSpace(req.GetBodyJson()); raw != "" {
		if !act.hasBody {
			return nil, status.Error(codes.InvalidArgument, "the action takes no body")
		}
		if len(raw) > maxChatBody || json.Unmarshal([]byte(raw), &body) != nil {
			return nil, status.Errorf(codes.InvalidArgument, "the body is JSON of at most %d KB", maxChatBody>>10)
		}
	}
	if act.body != nil {
		v := body
		if v == nil {
			v = map[string]any{}
		}
		if err := act.body.Validate(v); err != nil {
			return nil, status.Error(codes.InvalidArgument, "the body does not fit the action")
		}
	}
	code, hash, err := newChatCode()
	if err != nil {
		return nil, err
	}
	ttl := time.Duration(limits.Value(a.Config.Get(), limits.ChatConfirmSeconds)) * time.Second
	var raw []byte
	if body != nil {
		if raw, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	var id int64
	var expires time.Time
	err = db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		var open int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM chat_confirmations WHERE user_id = $1 AND status = 'pending' AND expires_at > now()`, uid).Scan(&open); err != nil {
			return err
		}
		if open >= maxOpenChatRequests {
			return status.Errorf(codes.ResourceExhausted, "the person has %d open requests; they decide those first", open)
		}
		if err := tx.QueryRow(ctx, `INSERT INTO chat_confirmations (code_hash, user_id, plugin_id, action_id, method, path, body, summary, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now() + make_interval(secs => $9)) RETURNING id, expires_at`,
			hash, uid, q.PluginID, req.GetAction(), act.method, path, raw, summary, ttl.Seconds()).Scan(&id, &expires); err != nil {
			return err
		}
		return audit.Log(identity.With(ctx, reader), tx, "plugin.chat.request", "chat_confirmation", id, nil,
			map[string]any{"plugin": q.PluginID, "action": req.GetAction(), "path": path})
	})
	if err != nil {
		return nil, err
	}
	base := strings.TrimSuffix(a.Config.Get().Server.BaseURL, "/")
	return &pluginv1.RequestConfirmationResponse{Id: id, Url: base + "/app/chat-confirm/" + code, ExpiresAt: timestamppb.New(expires)}, nil
}

// resolveChatAction finds the action and checks that it may be asked for
// in chat (the rules above).
func resolveChatAction(pluginID, id string, own map[string]*pluginv1.Action) (*chatAction, error) {
	deny := status.Error(codes.PermissionDenied, "this action is never asked for in chat (administration, rights or keys)")
	if strings.HasPrefix(id, "core.") {
		all, err := actions.All()
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(all, func(a actions.Action) bool { return a.ID == id })
		if i < 0 {
			return nil, status.Error(codes.NotFound, "no such action of the core")
		}
		a := all[i]
		switch {
		case a.Safety == nil || !a.Safety.Changes || a.Public || len(a.Inbound) > 0:
			return nil, status.Error(codes.InvalidArgument, "only actions that change something are asked for in chat")
		case a.Permission != nil && (a.Permission.Scope == "SCOPE_GLOBAL" || slices.Contains(chatDeniedPermissions, a.Permission.Key)):
			return nil, deny
		}
		path := a.FullPath()
		for _, p := range chatDeniedPaths {
			if strings.HasPrefix(path, p) {
				return nil, deny
			}
		}
		out := &chatAction{method: a.Method, path: path, params: a.PathParamNames(), hasBody: a.Body != nil, summary: a.Summary.Text}
		if a.Body != nil && a.Body.JSON != "" {
			s, err := compileChatSchema(a.Body.JSON)
			if err != nil {
				return nil, err
			}
			out.body = s
		}
		return out, nil
	}
	a, ok := own[id]
	if !ok {
		return nil, status.Error(codes.NotFound, "no such action of the plugin")
	}
	if !a.GetSafety().GetChanges() || a.GetPublic() || a.GetInbound() != nil {
		return nil, status.Error(codes.InvalidArgument, "only actions that change something are asked for in chat")
	}
	if p := a.GetPermission(); p != nil && !strings.HasPrefix(p.GetKey(), pluginID+".") {
		// a permission of the core or of another plugin on an action of
		// the plugin: not through chat
		return nil, deny
	}
	full := "/api/v1/x/" + pluginID + "/" + strings.TrimPrefix(a.GetPath(), "/")
	out := &chatAction{method: a.GetMethod(), path: full, params: pathParams(full), hasBody: a.GetBody().GetJson() != "", summary: a.GetSummary().GetText()}
	if j := a.GetBody().GetJson(); j != "" {
		s, err := compileChatSchema(j)
		if err != nil {
			return nil, err
		}
		out.body = s
	}
	return out, nil
}

// pathParams lists the names in braces of a path, in order.
func pathParams(p string) []string {
	var out []string
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			out = append(out, strings.TrimSuffix(strings.TrimPrefix(seg, "{"), "}"))
		}
	}
	return out
}

// compileChatSchema compiles a schema of an action (no outside references).
func compileChatSchema(text string) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	if err := c.AddResource("action:body.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("action:body.json")
}

// noLoader refuses every reference outside the schema.
type noLoader struct{}

func (noLoader) Load(string) (any, error) {
	return nil, errors.New("references outside the schema are not followed")
}

// fillChatPath puts the path parameters into the path, each escaped; every
// parameter is needed and nothing else.
func fillChatPath(act *chatAction, params map[string]string) (string, error) {
	if len(params) != len(act.params) {
		return "", status.Errorf(codes.InvalidArgument, "the action needs the path parameters %v", act.params)
	}
	path := act.path
	for _, name := range act.params {
		v, ok := params[name]
		if !ok || v == "" || len(v) > 200 {
			return "", status.Errorf(codes.InvalidArgument, "the path parameter %s is missing or too long", name)
		}
		path = strings.Replace(path, "{"+name+"}", url.PathEscape(v), 1)
	}
	return path, nil
}

// newChatCode makes a random code and its SHA-256.
func newChatCode() (code, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	code = base64.RawURLEncoding.EncodeToString(b)
	return code, chatCodeHash(code), nil
}

func chatCodeHash(code string) string {
	h := sha256.Sum256([]byte(code))
	return hex.EncodeToString(h[:])
}

// chatColumns are read for a person.
const chatColumns = `id, plugin_id, action_id, method, path, body, summary, status, created_at, expires_at`

func (a *App) scanChat(row pgx.Row) (*ChatConfirmation, error) {
	var c ChatConfirmation
	var body []byte
	if err := row.Scan(&c.ID, &c.Plugin, &c.Action, &c.Method, &c.Path, &body, &c.Summary, &c.Status, &c.CreatedAt, &c.ExpiresAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.NotFound("request")
		}
		return nil, err
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &c.Body)
	}
	c.ActionSummary = chatActionSummary(c.Plugin, c.Action, a)
	return &c, nil
}

// chatActionSummary is what the wiki says the action does.
func chatActionSummary(pluginID, id string, a *App) map[string]string {
	if strings.HasPrefix(id, "core.") {
		if all, err := actions.All(); err == nil {
			if i := slices.IndexFunc(all, func(x actions.Action) bool { return x.ID == id }); i >= 0 {
				return all[i].Summary.Text
			}
		}
		return map[string]string{}
	}
	if a.Instance != nil {
		if _, own := a.Instance.SDK.ChatActions(pluginID); own != nil && own[id] != nil {
			return own[id].GetSummary().GetText()
		}
	}
	return map[string]string{}
}

// ChatConfirmation returns the open request with the code, for the person
// of ctx only; anything else is "not found".
func (a *App) ChatConfirmation(ctx context.Context, code string) (*ChatConfirmation, error) {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	return a.scanChat(a.DB.QueryRow(ctx, `SELECT `+chatColumns+` FROM chat_confirmations
		WHERE code_hash = $1 AND user_id = $2 AND status = 'pending' AND expires_at > now()`, chatCodeHash(code), uid))
}

// ChatConfirmations lists the open requests of the person of ctx.
func (a *App) ChatConfirmations(ctx context.Context) ([]ChatConfirmation, error) {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	rows, err := a.DB.Query(ctx, `SELECT `+chatColumns+` FROM chat_confirmations
		WHERE user_id = $1 AND status = 'pending' AND expires_at > now() ORDER BY created_at DESC LIMIT $2`, uid, maxOpenChatRequests)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChatConfirmation{}
	for rows.Next() {
		c, err := a.scanChat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// RefuseChatConfirmation refuses the open request with the code.
func (a *App) RefuseChatConfirmation(ctx context.Context, code string) error {
	return a.decideChat(ctx, code, "refused", "plugin.chat.refuse", 0)
}

// StartChatConfirmation takes the open request with the code for the
// person of ctx to carry out (status running): the caller runs it through
// the API and ends it with EndChatConfirmation.
func (a *App) StartChatConfirmation(ctx context.Context, code string) (*ChatConfirmation, error) {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	return a.scanChat(a.DB.QueryRow(ctx, `UPDATE chat_confirmations SET status = 'running'
		WHERE code_hash = $1 AND user_id = $2 AND status = 'pending' AND expires_at > now() RETURNING `+chatColumns, chatCodeHash(code), uid))
}

// EndChatConfirmation ends a request that ran: confirmed (the action
// answered 2xx), failed, or back to pending when the action asked for a
// fresh sign-in (the person signs in again and confirms once more).
func (a *App) EndChatConfirmation(ctx context.Context, id int64, httpStatus int, again bool) error {
	if again {
		_, err := a.DB.Exec(ctx, `UPDATE chat_confirmations SET status = 'pending' WHERE id = $1 AND status = 'running'`, id)
		return err
	}
	st, event := "failed", "plugin.chat.failed"
	if httpStatus >= 200 && httpStatus < 300 {
		st, event = "confirmed", "plugin.chat.confirm"
	}
	return db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		var plugin string
		err := tx.QueryRow(ctx, `UPDATE chat_confirmations SET status = $2, result = $3, decided_at = now(), body = NULL
			WHERE id = $1 AND status = 'running' RETURNING plugin_id`, id, st, httpStatus).Scan(&plugin)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, event, "chat_confirmation", id, nil, map[string]any{"plugin": plugin, "status": httpStatus}); err != nil {
			return err
		}
		return a.sdkEmitTo(ctx, tx, plugin, "core.chat."+st, "chat.confirmation", id)
	})
}

// decideChat ends an open request without running it.
func (a *App) decideChat(ctx context.Context, code, st, event string, httpStatus int) error {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return apperr.ErrUnauthorized
	}
	return db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		var id int64
		var plugin string
		err := tx.QueryRow(ctx, `UPDATE chat_confirmations SET status = $3, decided_at = now(), body = NULL
			WHERE code_hash = $1 AND user_id = $2 AND status = 'pending' AND expires_at > now() RETURNING id, plugin_id`,
			chatCodeHash(code), uid, st).Scan(&id, &plugin)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("request")
		}
		if err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, event, "chat_confirmation", id, nil, map[string]any{"plugin": plugin}); err != nil {
			return err
		}
		return a.sdkEmitTo(ctx, tx, plugin, "core.chat."+st, "chat.confirmation", id)
	})
}

// ExpireChatConfirmations ends the requests nobody decided in time (job
// chat.confirmations.expire) and tells their plugins; a request left
// running by a stopped server counts as failed. The input of ended
// requests is not kept.
func (a *App) ExpireChatConfirmations(ctx context.Context) error {
	return db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE chat_confirmations SET status = CASE WHEN status = 'running' THEN 'failed' ELSE 'expired' END,
				decided_at = now(), body = NULL
			WHERE status IN ('pending', 'running') AND expires_at < now() - CASE WHEN status = 'running' THEN interval '10 minutes' ELSE interval '0' END
			RETURNING id, plugin_id, status`)
		if err != nil {
			return err
		}
		type ended struct {
			id             int64
			plugin, status string
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ended, error) {
			var e ended
			return e, r.Scan(&e.id, &e.plugin, &e.status)
		})
		if err != nil {
			return err
		}
		for _, e := range list {
			if err := audit.Log(ctx, tx, "plugin.chat."+map[string]string{"expired": "expire", "failed": "failed"}[e.status], "chat_confirmation", e.id, nil, map[string]any{"plugin": e.plugin}); err != nil {
				return err
			}
			if err := a.sdkEmitTo(ctx, tx, e.plugin, "core.chat."+e.status, "chat.confirmation", e.id); err != nil {
				return err
			}
		}
		return nil
	})
}
