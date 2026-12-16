package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Lists from sources kept for their reader (plan-sdk-quellenarten-technik.md,
// step 2; decision of the project owner of 16.12.2026). The administration
// chooses per plugin (config plugins.sdk_source_keep): not kept (the
// default), kept for a time (shown without asking the plugin while it
// lasts), or kept until new data is there (shown at once with its date,
// then read again; the browser asks for that, web/src/core/sourcelists.ts).
//
// A list is always kept for the one person who read it, never for anyone
// else (table sdk_source_kept, key: person, plugin, kind and the hash of the
// settings). What is kept is the plugin's answer as it came, sealed like
// secrets with its place: the elements of the wiki in it are filtered by
// the rights of the reader each time it is shown. It goes with the
// person's last session, with their connection of the plugin, with the
// account, when keeping is switched off or the plugin is removed, and at
// the latest after core.plugins.sdk_source_keep_days. A person keeps at
// most core.plugins.sdk_source_kept_lists lists and
// core.plugins.sdk_source_kept_kb; above that the oldest go first.

// keptList is a list kept for a reader.
type keptList struct {
	res *pluginv1.SourceResolveResponse
	at  time.Time
}

// guestKeepMax: a guest's list lives at most as long as the session
// cookie of the guest.
const guestKeepMax = 24 * time.Hour

// visitor is whose list is kept: a person, or the session of a guest
// (lists read through the connection of the wiki).
type visitor struct {
	user  int64
	guest string // hash of the guest's session cookie
}

// id is the visitor as stored (sdk_source_kept.visitor).
func (v visitor) id() string {
	if v.user > 0 {
		return "u:" + strconv.FormatInt(v.user, 10)
	}
	return "g:" + v.guest
}

// userID is the person, nil for a guest.
func (v visitor) userID() *int64 {
	if v.user > 0 {
		return &v.user
	}
	return nil
}

// sourceKey names a list of a kind by its settings and the connection it
// is read through ("own" or "wiki"); later also by its page.
func sourceKey(kind, connection string, raw []byte) []byte {
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(connection))
	h.Write([]byte{0})
	h.Write(raw)
	h.Write([]byte{0, '1'}) // the first page: the only one shown yet
	return h.Sum(nil)
}

// keptAAD binds a sealed list to its place: site, visitor, plugin, kind
// and key.
func keptAAD(site string, v visitor, plugin, kind string, key []byte) string {
	return fmt.Sprintf("sdk-source-kept:%s:%s:%s:%s:%s", site, v.id(), plugin, kind, hex.EncodeToString(key))
}

// keptSource returns the list kept for the visitor, nil if there is none
// (or it expired, or cannot be read any more).
func (a *App) keptSource(ctx context.Context, v visitor, plugin, kind string, key []byte) (*keptList, error) {
	var sealed []byte
	var at time.Time
	err := a.DB.QueryRow(ctx, `SELECT answer, stored_at FROM sdk_source_kept
		WHERE visitor = $1 AND plugin_id = $2 AND kind = $3 AND key = $4 AND expires_at > now()`, v.id(), plugin, kind, key).Scan(&sealed, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	raw, err := a.Instance.Secrets.Open(sealed, keptAAD(a.Site, v, plugin, kind, key))
	if err != nil {
		a.Log.Warn("SDK plugin: a kept list cannot be read", "plugin", plugin, "source", kind, "err", err)
		return nil, nil // read anew
	}
	res := &pluginv1.SourceResolveResponse{}
	if err := proto.Unmarshal(raw, res); err != nil || checkSourceAnswer(res) != nil {
		return nil, nil
	}
	return &keptList{res: res, at: at}, nil
}

// keepSource keeps a list for the visitor as keep says, then drops the
// visitor's oldest lists beyond the limits, in one transaction. A guest's
// lists live at most as long as the session cookie (one day).
func (a *App) keepSource(ctx context.Context, v visitor, plugin, kind string, key []byte, keep config.SourceKeep, res *pluginv1.SourceResolveResponse) error {
	cfg := a.Config.Get()
	raw, err := proto.Marshal(res)
	if err != nil {
		return err
	}
	sealed, err := a.Instance.Secrets.Seal(raw, keptAAD(a.Site, v, plugin, kind, key))
	if err != nil {
		return err
	}
	maxBytes := limits.Bytes(cfg, limits.SDKSourceKeptKB)
	if int64(len(sealed)) > maxBytes {
		return nil // larger than all a person may keep: shown, not kept
	}
	life := time.Duration(limits.Value(cfg, limits.SDKSourceKeepDays)) * 24 * time.Hour
	if d := time.Duration(keep.Seconds) * time.Second; d > 0 && d < life {
		life = d
	}
	if v.user <= 0 && life > guestKeepMax {
		life = guestKeepMax
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO sdk_source_kept (visitor, user_id, plugin_id, kind, key, answer, bytes, stored_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, now(), now() + $8 * interval '1 second')
			ON CONFLICT (visitor, plugin_id, kind, key) DO UPDATE SET answer = EXCLUDED.answer, bytes = EXCLUDED.bytes,
				stored_at = EXCLUDED.stored_at, expires_at = EXCLUDED.expires_at`,
			v.id(), v.userID(), plugin, kind, key, sealed, len(sealed), int64(life/time.Second)); err != nil {
			return err
		}
		// the newest first: what does not fit any more goes
		_, err := tx.Exec(ctx, `DELETE FROM sdk_source_kept k USING (
				SELECT plugin_id, kind, key, row_number() OVER w AS n, sum(bytes) OVER w AS total
				FROM sdk_source_kept WHERE visitor = $1 WINDOW w AS (ORDER BY stored_at DESC, plugin_id, kind, key)) x
			WHERE k.visitor = $1 AND k.plugin_id = x.plugin_id AND k.kind = x.kind AND k.key = x.key AND (x.n > $2 OR x.total > $3)`,
			v.id(), limits.Value(cfg, limits.SDKSourceKeptLists), maxBytes)
		return err
	})
}

// cleanKeptSources deletes kept lists that expired, of plugins that are
// gone and of plugins whose lists are not kept any more (job
// plugin.sources.cleanup).
func (a *App) cleanKeptSources(ctx context.Context) error {
	var keeping []string
	if a.Instance != nil && a.Instance.SDK != nil {
		keep := a.Config.Get().Plugins.SDKSourceKeep
		seen := map[string]bool{}
		for _, k := range a.Instance.SDK.SourceKinds() {
			if keep[k.Plugin].On && !seen[k.Plugin] {
				seen[k.Plugin] = true
				keeping = append(keeping, k.Plugin)
			}
		}
	}
	_, err := a.DB.Exec(ctx, `DELETE FROM sdk_source_kept WHERE expires_at <= now() OR NOT (plugin_id = ANY($1))`, keeping)
	return err
}

// SourceKeepView is how the lists of the sources of one plugin are kept,
// with what the plugin suggests for each kind.
type SourceKeepView struct {
	config.SourceKeep
	Kinds []SourceKindView `json:"kinds"`
}

// SourceKindView is a source kind of a plugin for the administration.
type SourceKindView struct {
	Name    string            `json:"name"`
	Labels  map[string]string `json:"labels"`
	Suggest int64             `json:"suggest_seconds"` // 0: no suggestion
}

// SourceKeepOf returns the choice for the plugin's lists and its kinds;
// not found for a plugin without source kinds.
func (a *App) SourceKeepOf(pluginID string) (*SourceKeepView, error) {
	v := &SourceKeepView{SourceKeep: a.Config.Get().Plugins.SDKSourceKeep[pluginID], Kinds: []SourceKindView{}}
	for _, k := range a.Instance.SDK.SourceKinds() {
		if k.Plugin == pluginID {
			v.Kinds = append(v.Kinds, SourceKindView{Name: k.Def.GetName(), Labels: k.Def.GetLabel().GetText(), Suggest: k.Suggest})
		}
	}
	if len(v.Kinds) == 0 {
		return nil, apperr.NotFound("source kinds of the plugin")
	}
	return v, nil
}

// maxKeepSeconds is the longest time an administrator may choose (the
// limit core.plugins.sdk_source_keep_days still applies).
const maxKeepSeconds = 30 * 24 * 3600

// SetSourceKeep stores how the lists of the plugin's sources are kept.
// Switched off, the lists kept on this site go at once (on other sites
// with their next cleanup).
func (a *App) SetSourceKeep(ctx context.Context, pluginID string, k config.SourceKeep) error {
	if _, err := a.SourceKeepOf(pluginID); err != nil {
		return err
	}
	if k.Seconds < 0 || k.Seconds > maxKeepSeconds {
		return apperr.BadRequest("the time to keep lists: 0 (until new data is there) up to %d seconds", maxKeepSeconds)
	}
	if !k.On {
		k.Seconds = 0
	}
	if err := a.Instance.Config.Base().Update(func(c *config.Config) error {
		if c.Plugins.SDKSourceKeep == nil {
			c.Plugins.SDKSourceKeep = map[string]config.SourceKeep{}
		}
		if k == (config.SourceKeep{}) {
			delete(c.Plugins.SDKSourceKeep, pluginID)
		} else {
			c.Plugins.SDKSourceKeep[pluginID] = k
		}
		return nil
	}); err != nil {
		return err
	}
	if !k.On {
		if _, err := a.DB.Exec(ctx, `DELETE FROM sdk_source_kept WHERE plugin_id = $1`, pluginID); err != nil {
			return err
		}
	}
	return nil
}
