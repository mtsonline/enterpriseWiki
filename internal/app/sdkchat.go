package app

import (
	"context"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Chat services of SDK plugins (chat_integrations; plan-sdk-chat-technik.md,
// decision 8 of 17.12.2026). The message of a chat service arrives at an
// inbound endpoint of the plugin, which the wiki verified; the plugin reads
// the chat account from it and asks the wiki for the person
// (Connections.ResolveAccount). The wiki answers only:
//   - in a call of an inbound endpoint of a plugin with chat services;
//   - for a connection per person with account_url, whose account id the
//     wiki itself got from the service when the person connected;
//   - when exactly one active person has that account and lets the plugin
//     act in chat (their choice, or the administration's chat_trust);
// and then with a person who may only read (step 1): the call is capped
// like an API key that may only view, so every check of the wiki refuses
// changes. Every resolution is in the audit log.

// ResolveAccount implements sdkhost.ConnectionsBackend.
func (b sdkConnections) ResolveAccount(ctx context.Context, q sdkhost.ConnectionQuery, name, account string) (*pluginv1.PersonRef, *sdkhost.Call, error) {
	c := q.Caller
	if c == nil || c.Principal.GetKind() != pluginv1.Principal_KIND_SYSTEM || !b.in.SDK.ChatEndpoint(q.PluginID, c.Principal.GetSystem()) {
		return nil, nil, status.Error(codes.PermissionDenied, "a chat account is resolved only in a call of an inbound endpoint of a plugin with chat services")
	}
	conn, err := b.connection(q, name, false)
	if err != nil {
		return nil, nil, err
	}
	if conn.Def.GetAccountUrl() == "" {
		return nil, nil, status.Error(codes.InvalidArgument, "the connection has no account_url: it names no account")
	}
	a := b.in.Site(c.Site)
	if a == nil || account == "" || len(account) > 255 {
		return nil, nil, sdkhost.ErrNotConnected
	}
	rows, err := a.DB.Query(ctx, `SELECT user_id FROM plugin_connections WHERE plugin_id = $1 AND name = $2 AND account = $3 AND status = 'connected' LIMIT 2`,
		q.PluginID, name, account)
	if err != nil {
		return nil, nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, nil, err
	}
	if len(ids) != 1 {
		// none, or the same account at two people: nobody is meant for sure
		return nil, nil, sdkhost.ErrNotConnected
	}
	act, err := a.actsFor(ctx, a.Config.Get(), ids[0], q.PluginID, ActInChat)
	if err != nil {
		return nil, nil, err
	}
	if !act {
		return nil, nil, sdkhost.ErrNotConnected
	}
	p, err := a.Auth.LoadPrincipal(ctx, ids[0])
	if err != nil {
		return nil, nil, sdkhost.ErrNotConnected // disabled or gone
	}
	reader := readingOnly(p)
	if err := audit.Log(identity.With(ctx, reader), a.DB, "plugin.chat.act", "plugin", 0, nil, map[string]any{"plugin": q.PluginID,
		"connection": name, "endpoint": c.Principal.GetSystem(), "user": p.UserID}); err != nil {
		return nil, nil, err
	}
	return &pluginv1.PersonRef{Id: p.UserID, Username: p.Username, DisplayName: p.DisplayName},
		&sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: p.Language, Identity: reader}, nil
}

// readingOnly caps p like an API key that may only view: no global
// permission, no administration, only reading in categories (see
// identity.Capped; the checks of perm and acl hold the ceiling too).
func readingOnly(p *identity.Principal) *identity.Principal {
	top := *p
	top.Via, top.KeyPerms, top.KeyAllowAdmin, top.KeyCategory = "apikey", int(acl.View), false, 0
	top.IsAdmin, top.InstanceAdmin, top.Ceiling = false, false, nil
	return identity.Capped(p, &top)
}
