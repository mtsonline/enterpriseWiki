package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/remoteui"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/internal/uitree"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Views of way 2 (plan-sdk-oberflaeche-ui.md): the plugin's script builds
// the trees in the reader's browser, in a Web Worker inside a sandboxed
// frame (internal/remoteui). A sandboxed frame sends no cookies, so the
// page asks the API (with the session) for the frame's address: it holds
// a random token (256 bits) that names plugin, view and language, lasts
// frameTokenTTL and is taken once. The database keeps only the token's
// SHA-256 (table ui_frame_tokens), so the token cannot be forged and
// works on every node of a cluster without a key. Every tree the script
// draws is sent to the server and checked like a tree of way 1 before the
// page draws it (CheckRemoteTree).

// frameTokenTTL is how long the address of a frame may be opened.
const frameTokenTTL = 60 * time.Second

// remoteFrameURL keeps a new token for plugin, view and lang and returns
// the frame's address.
func (a *App) remoteFrameURL(ctx context.Context, plugin, view, lang string) (string, error) {
	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		return "", err
	}
	sum := sha256.Sum256(tok)
	if _, err := a.DB.Exec(ctx, `INSERT INTO ui_frame_tokens (token_hash, plugin, view, lang, expires_at) VALUES ($1, $2, $3, $4, now() + $5 * interval '1 second')`,
		sum[:], plugin, view, frameLang(lang), int(frameTokenTTL/time.Second)); err != nil {
		return "", err
	}
	return "/api/v1/plugins/frames/" + hex.EncodeToString(tok), nil
}

// langRe is the shape of a language tag of a frame.
var langRe = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$`)

// frameLang is the language of a frame: the one asked for if it is a
// language tag, else English.
func frameLang(lang string) string {
	if langRe.MatchString(lang) {
		return lang
	}
	return "en"
}

// tokenRe is the shape of a frame token in the address.
var tokenRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// RemoteFrame takes the token of a frame (once; an expired or unknown one
// is not found) and builds its page for origin, the wiki's own origin;
// nonce is the nonce of its CSP.
func (a *App) RemoteFrame(ctx context.Context, token, origin, nonce string) ([]byte, error) {
	if !tokenRe.MatchString(token) || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.NotFound("frame")
	}
	tok, err := hex.DecodeString(token)
	if err != nil {
		return nil, apperr.NotFound("frame")
	}
	sum := sha256.Sum256(tok)
	// once: the token is removed as it is taken; an expired one is
	// removed too and not found
	var plugin, view, lang string
	var fresh bool
	err = a.DB.QueryRow(ctx, `DELETE FROM ui_frame_tokens WHERE token_hash = $1 RETURNING plugin, view, lang, expires_at > now()`, sum[:]).Scan(&plugin, &view, &lang, &fresh)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !fresh) {
		return nil, apperr.NotFound("frame")
	}
	if err != nil {
		return nil, err
	}
	script, ok := a.Instance.SDK.ViewScript(plugin, view)
	if !ok {
		return nil, apperr.NotFound("frame")
	}
	canvas := 0 // way 3: the largest side of its canvas, in pixels
	for _, v := range a.Instance.SDK.Views(plugin) {
		if v.Def.GetId() == view && v.Def.GetWay() == pluginv1.UiContribution_WAY_FRAME {
			canvas = int(limits.Value(a.Config.Get(), limits.SDKCanvasPx))
		}
	}
	if int64(len(script)) > limits.Bytes(a.Config.Get(), limits.SDKRemoteKB) {
		a.Log.Warn("SDK plugin: script of a view too large", "plugin", plugin, "view", view, "bytes", len(script))
		return nil, apperr.Busy("the view of the plugin cannot be shown: its script is larger than core.plugins.sdk_remote_kb")
	}
	return remoteui.Page(nonce, script, origin, lang, canvas)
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
	if !sdkplugins.HasScript(v.Def) {
		return nil, apperr.NotFound("view")
	}
	actions := a.viewActions(plugin, v.Def.GetSlot(), false)
	cfg := a.Config.Get()
	lim := uitree.Limits{Nodes: int(limits.Value(cfg, limits.SDKViewNodes)), Depth: uitree.DefaultLimits.Depth, Bytes: int(limits.Bytes(cfg, limits.SDKViewKB))}
	known := actionsOf(actions)
	tree, err := uitree.Parse(raw, lim, func(id string) ([]string, []string, bool) {
		if name, ok := strings.CutPrefix(id, remoteui.EventPrefix); ok {
			// an event of the page's own script: no path, no file
			return nil, nil, eventRe.MatchString(name)
		}
		return known(id)
	})
	if err != nil {
		return nil, apperr.BadRequest("the tree cannot be shown: %s", err.Error())
	}
	used := map[string]ViewAction{}
	collectActions(tree, actions, used)
	renderMarkdownNodes(tree)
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
