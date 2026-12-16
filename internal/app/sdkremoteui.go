package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/remoteui"
	"github.com/mtsonline/enterprisewiki/internal/uitree"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Views of way 2 (plan-sdk-oberflaeche-ui.md): the plugin's script builds
// the trees in the reader's browser, in a Web Worker inside a sandboxed
// frame (internal/remoteui). A sandboxed frame sends no cookies, so the
// page asks the API (with the session) for the frame's address: it holds
// a sealed token for the person, plugin and view that lasts frameTokenTTL
// and is taken once (table ui_frame_tokens). Every tree the script draws
// is sent to the server and checked like a tree of way 1 before the page
// draws it (CheckRemoteTree).

// frameTokenTTL is how long the address of a frame may be opened.
const frameTokenTTL = 60 * time.Second

// frameToken is what the sealed token of a frame holds.
type frameToken struct {
	User    int64  `json:"u"`
	Plugin  string `json:"p"`
	View    string `json:"v"`
	Lang    string `json:"l"`
	Expires int64  `json:"x"`
	Nonce   string `json:"n"`
}

// frameAAD binds a token to the site.
func (a *App) frameAAD() string { return "remote-ui-frame:" + a.Site }

// remoteFrameURL seals a token for the person of ctx and returns the
// frame's address.
func (a *App) remoteFrameURL(ctx context.Context, plugin, view, lang string) (string, error) {
	n := make([]byte, 16)
	if _, err := rand.Read(n); err != nil {
		return "", err
	}
	raw, err := json.Marshal(frameToken{User: identity.From(ctx).ID(), Plugin: plugin, View: view, Lang: cmpOr(lang, "en"),
		Expires: time.Now().Add(frameTokenTTL).Unix(), Nonce: hex.EncodeToString(n)})
	if err != nil {
		return "", err
	}
	sealed, err := a.Instance.Secrets.Seal(raw, a.frameAAD())
	if err != nil {
		return "", err
	}
	return "/api/v1/plugins/frames/" + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// tokenRe is the shape of a frame token in the address.
var tokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,}$`)

// RemoteFrame takes the token of a frame (once) and builds its page for
// origin, the wiki's own origin; nonce is the nonce of its CSP.
func (a *App) RemoteFrame(ctx context.Context, token, origin, nonce string) ([]byte, error) {
	if len(token) > 2048 || !tokenRe.MatchString(token) || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.NotFound("frame")
	}
	sealed, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, apperr.NotFound("frame")
	}
	raw, err := a.Instance.Secrets.Open(sealed, a.frameAAD())
	if err != nil {
		return nil, apperr.NotFound("frame")
	}
	var t frameToken
	if json.Unmarshal(raw, &t) != nil || time.Now().Unix() > t.Expires {
		return nil, apperr.NotFound("frame")
	}
	// once: a second use of the same token is refused
	tag, err := a.DB.Exec(ctx, `INSERT INTO ui_frame_tokens (nonce, expires_at) VALUES ($1, to_timestamp($2)) ON CONFLICT DO NOTHING`, t.Nonce, t.Expires)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, apperr.NotFound("frame")
	}
	script, ok := a.Instance.SDK.ViewScript(t.Plugin, t.View)
	if !ok {
		return nil, apperr.NotFound("frame")
	}
	if int64(len(script)) > limits.Bytes(a.Config.Get(), limits.SDKRemoteKB) {
		a.Log.Warn("SDK plugin: script of a view too large", "plugin", t.Plugin, "view", t.View, "bytes", len(script))
		return nil, apperr.Busy("the view of the plugin cannot be shown: its script is larger than core.plugins.sdk_remote_kb")
	}
	return remoteui.Page(nonce, script, origin, t.Lang)
}

// eventRe is the name of an event of a tree of way 2.
var eventRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// CheckRemoteTree checks a tree the script of a view of way 2 drew: the
// person may see the view, the tree passes the checks of way 1, and its
// buttons and forms name actions of the plugin or events
// ("ewiki.event:<name>"). It returns the tree and the actions it names.
func (a *App) CheckRemoteTree(ctx context.Context, plugin, view string, raw []byte) (*PluginView, error) {
	v, err := a.findView(ctx, plugin, view)
	if err != nil {
		return nil, err
	}
	if v.Def.GetWay() != pluginv1.UiContribution_WAY_REMOTE {
		return nil, apperr.NotFound("view")
	}
	actions := a.viewActions(plugin)
	cfg := a.Config.Get()
	lim := uitree.Limits{Nodes: int(limits.Value(cfg, limits.SDKViewNodes)), Depth: uitree.DefaultLimits.Depth, Bytes: int(limits.Bytes(cfg, limits.SDKViewKB))}
	tree, err := uitree.Parse(raw, lim, func(id string) bool {
		if name, ok := strings.CutPrefix(id, remoteui.EventPrefix); ok {
			return eventRe.MatchString(name)
		}
		_, ok := actions[id]
		return ok
	})
	if err != nil {
		return nil, apperr.BadRequest("the tree cannot be shown: %s", err.Error())
	}
	used := map[string]ViewAction{}
	collectActions(tree, actions, used)
	for id := range used {
		if strings.HasPrefix(id, remoteui.EventPrefix) {
			delete(used, id)
		}
	}
	return &PluginView{Plugin: plugin, View: view, Slot: v.Def.GetSlot(), Title: v.Def.GetTitle().GetText(), Format: uitree.Format,
		Way: "remote", Tree: tree, Actions: used}, nil
}

// cleanFrameTokens removes the taken tokens that expired (job
// plugin.frames.cleanup).
func (a *App) cleanFrameTokens(ctx context.Context) error {
	_, err := a.DB.Exec(ctx, `DELETE FROM ui_frame_tokens WHERE expires_at < now()`)
	return err
}
