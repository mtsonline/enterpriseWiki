package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/plugindb"
)

// startOutbox starts the worker that takes over the outbox of an SDK
// plugin's database (see internal/plugindb, outbox.go) until the
// instance closes. Every process that starts the plugin runs one; nodes
// and processes do not get in each other's way (SKIP LOCKED, TakeOnce).
func (in *Instance) startOutbox(acct plugindb.Account, lim plugindb.Limits) {
	url := in.Config.Get().Database.URL
	o := &plugindb.Outbox{
		PluginID: acct.PluginID,
		Connect: func(ctx context.Context) (*pgx.Conn, error) {
			return plugindb.ConnectAsWiki(ctx, url, acct, "ewiki outbox")
		},
		Apply:  in.applyOutbox,
		Forget: in.forgetOutbox,
		Limits: lim.Outbox,
		Log:    in.Log,
	}
	in.outboxWG.Add(1)
	go func() {
		defer in.outboxWG.Done()
		o.Run(in.outboxCtx)
	}()
}

// pluginGranted reports whether the administrator confirmed grant for
// the plugin now (config.yaml can change while the plugin runs).
func (in *Instance) pluginGranted(pluginID, grant string) bool {
	for _, p := range in.SDK.List() {
		if p.ID == pluginID {
			return slices.Contains(p.Grants, grant)
		}
	}
	return false
}

// pluginPrincipal is who an entry of a plugin's outbox acts as: the
// plugin's own account, never an administrator.
func pluginPrincipal(pluginID string) *identity.Principal {
	return &identity.Principal{Username: "plugin:" + pluginID, Provider: "plugin", DisplayName: pluginID, Via: "plugin"}
}

// applyOutbox makes the consequence of one outbox entry, exactly once:
// TakeOnce and the consequence share one transaction of the wiki's
// database.
func (in *Instance) applyOutbox(ctx context.Context, pluginID string, e plugindb.Entry) error {
	switch e.Kind {
	case "audit":
		if !in.pluginGranted(pluginID, "audit.write") {
			return fmt.Errorf("audit.write: %w", plugindb.ErrNotGranted)
		}
		var b struct {
			Site       string          `json:"site"`
			Action     string          `json:"action"`
			EntityType string          `json:"entity_type"`
			EntityID   int64           `json:"entity_id"`
			Detail     json.RawMessage `json:"detail"`
		}
		if err := json.Unmarshal(e.Body, &b); err != nil {
			return err
		}
		a := in.Site(b.Site)
		if a == nil {
			return fmt.Errorf("the site %q is not open", b.Site)
		}
		var detail map[string]any
		if err := json.Unmarshal(b.Detail, &detail); err != nil {
			return err
		}
		detail["plugin"] = pluginID
		actx := identity.WithSite(identity.With(ctx, pluginPrincipal(pluginID)), b.Site)
		return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			first, err := plugindb.TakeOnce(ctx, tx, pluginID, e.UID)
			if err != nil || !first {
				return err
			}
			return audit.Log(actx, tx, b.Action, b.EntityType, b.EntityID, nil, detail)
		})
	}
	return errors.New("unknown kind " + e.Kind)
}

// forgetOutbox removes the records of entries taken over a month ago:
// the plugin keeps its done entries a week, so none can come again.
func (in *Instance) forgetOutbox(ctx context.Context, pluginID string) error {
	_, err := in.Shared.Exec(ctx, `DELETE FROM sdk_outbox_done WHERE plugin_id = $1 AND done_at < now() - interval '30 days'`, pluginID)
	return err
}
