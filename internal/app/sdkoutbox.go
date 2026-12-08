package app

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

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
			return fmt.Errorf("%w: %v", plugindb.ErrInvalid, err)
		}
		var detail map[string]any
		if err := json.Unmarshal(b.Detail, &detail); err != nil || detail == nil {
			return fmt.Errorf("%w: detail is not a JSON object", plugindb.ErrInvalid)
		}
		if err := checkAuditEntry(pluginID, b.Site, b.Action, b.EntityType, detail); err != nil {
			return err
		}
		a := in.Site(b.Site)
		if a == nil {
			return fmt.Errorf("the site %q is not open", b.Site)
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
	return fmt.Errorf("%w: unknown kind %q", plugindb.ErrInvalid, e.Kind)
}

var (
	outboxSite       = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
	outboxAction     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,119}$`)
	outboxEntityType = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,59}$`)
	outboxSecretKey  = regexp.MustCompile(`(?i)(password|secret|token)|_key$`)
)

// checkAuditEntry checks an audit entry of a plugin's outbox again in
// the wiki, with the rules of ewiki_outbox.audit: the plugin's database is
// the plugin's, so nothing read from it is trusted. The action lies in
// the plugin's namespace, and no field looks like a secret.
func checkAuditEntry(pluginID, site, action, entityType string, detail map[string]any) error {
	switch {
	case !outboxSite.MatchString(site):
		return fmt.Errorf("%w: site %q", plugindb.ErrInvalid, site)
	case !outboxAction.MatchString(action) || !strings.HasPrefix(action, pluginID+"."):
		return fmt.Errorf("%w: the action %q is not in the namespace of %s", plugindb.ErrInvalid, action, pluginID)
	case !outboxEntityType.MatchString(entityType):
		return fmt.Errorf("%w: entity type %q", plugindb.ErrInvalid, entityType)
	}
	for k := range detail {
		if outboxSecretKey.MatchString(k) || k == "plugin" {
			return fmt.Errorf("%w: the field %q is not allowed", plugindb.ErrInvalid, k)
		}
	}
	return nil
}

// forgetOutbox removes the records of entries taken over a month ago:
// the plugin keeps its done entries a week, so none can come again.
func (in *Instance) forgetOutbox(ctx context.Context, pluginID string) error {
	_, err := in.Shared.Exec(ctx, `DELETE FROM sdk_outbox_done WHERE plugin_id = $1 AND done_at < now() - interval '30 days'`, pluginID)
	return err
}

// OutboxLimitShown is how many entries an administrator sees at once.
const OutboxLimitShown = 100

// withOutbox connects to the database of the SDK plugin as the wiki's
// user for fn.
func (in *Instance) withOutbox(ctx context.Context, pluginID string, fn func(c *pgx.Conn) error) error {
	acct, err := plugindb.Lookup(ctx, in.Shared, pluginID)
	if err != nil {
		return err
	}
	c, err := plugindb.ConnectAsWiki(ctx, in.Config.Get().Database.URL, acct, "ewiki administration")
	if err != nil {
		return err
	}
	defer func() { _ = c.Close(context.Background()) }()
	return fn(c)
}

// Outbox lists the waiting or failed entries of an SDK plugin's outbox.
func (in *Instance) Outbox(ctx context.Context, pluginID, state string) (plugindb.OutboxView, error) {
	var v plugindb.OutboxView
	err := in.withOutbox(ctx, pluginID, func(c *pgx.Conn) error {
		var err error
		v, err = plugindb.ListOutbox(ctx, c, state, OutboxLimitShown)
		return err
	})
	return v, err
}

// OutboxRetry makes a failed entry of an SDK plugin's outbox wait again;
// record writes the administrator's audit entry before the change counts.
func (in *Instance) OutboxRetry(ctx context.Context, pluginID, uid string, record func(plugindb.Entry) error) (plugindb.Entry, error) {
	var e plugindb.Entry
	err := in.withOutbox(ctx, pluginID, func(c *pgx.Conn) error {
		var err error
		e, err = plugindb.RetryOutbox(ctx, c, uid, record)
		return err
	})
	return e, err
}

// OutboxDiscard deletes a failed entry of an SDK plugin's outbox; record
// writes the administrator's audit entry (with the entry's content)
// before the deletion counts.
func (in *Instance) OutboxDiscard(ctx context.Context, pluginID, uid string, record func(plugindb.Entry) error) (plugindb.Entry, error) {
	var e plugindb.Entry
	err := in.withOutbox(ctx, pluginID, func(c *pgx.Conn) error {
		var err error
		e, err = plugindb.DiscardOutbox(ctx, c, uid, record)
		return err
	})
	return e, err
}
