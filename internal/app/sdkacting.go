package app

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Whether an SDK plugin may act for a person who writes to it from
// outside: by e-mail (inbound_mail) or in a chat (chat_integrations)
// (decisions of the project owner, 17.12.2026). The person switches it on
// for a plugin and a way in the profile (table sdk_act_choices); without
// a choice of the person the trust of the administration decides
// (mail_trust, chat_trust in the plugin's options, off by default). The
// wiki acts only for a sender it checked (DMARC; a chat account the
// person connected), never for a disabled account.

// ActWay is a way a person writes to a plugin from outside.
type ActWay string

// The ways.
const (
	ActByMail ActWay = "mail"
	ActInChat ActWay = "chat"
)

// trusts reports whether the administration trusts the plugin for a way.
func trusts(opts config.SDKPluginOptions, way ActWay) bool {
	if way == ActInChat {
		return opts.ChatTrust
	}
	return opts.MailTrust
}

// actsFor reports whether the plugin may act for the person in that way:
// the person's own choice, else the administration's trust.
func (a *App) actsFor(ctx context.Context, cfg *config.Config, userID int64, plugin string, way ActWay) (bool, error) {
	act := trusts(cfg.Plugins.SDKOptions[plugin], way)
	err := a.DB.QueryRow(ctx, `SELECT act FROM sdk_act_choices WHERE user_id = $1 AND plugin = $2 AND way = $3`, userID, plugin, string(way)).Scan(&act)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	return act, nil
}

// Acting is a plugin a person can write to from outside, with whether it
// may act for that person.
type Acting struct {
	Plugin string            `json:"plugin"`
	Way    ActWay            `json:"way"`
	Name   map[string]string `json:"name"`
	// Addresses to e-mail it (way mail).
	Addresses []string `json:"addresses,omitempty"`
	// Services are the labels of its chat services (way chat).
	Services []map[string]string `json:"services,omitempty"`
	// Act: it acts for the person (their choice, or the trust of the
	// administration when they did not choose).
	Act bool `json:"act"`
	// Chosen: the person chose themselves; Trusted: the administration
	// trusts the plugin for this way.
	Chosen  bool `json:"chosen"`
	Trusted bool `json:"trusted"`
}

// MyActing lists the plugins the person of ctx can e-mail (approved
// addresses of a set up mailbox) or reach from a chat, with whether they
// may act for the person.
func (a *App) MyActing(ctx context.Context) ([]Acting, error) {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	out := []Acting{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out, nil
	}
	cfg := a.Config.Get()
	chosen := map[string]bool{}
	rows, err := a.DB.Query(ctx, `SELECT plugin, way, act FROM sdk_act_choices WHERE user_id = $1`, uid)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p, w string
		var act bool
		if err := rows.Scan(&p, &w, &act); err != nil {
			rows.Close()
			return nil, err
		}
		chosen[p+"/"+w] = act
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	names := map[string]map[string]string{}
	for _, info := range a.Instance.SDK.List() {
		names[info.ID] = info.Name
	}
	index := map[string]int{}
	entry := func(plugin string, way ActWay) *Acting {
		k := plugin + "/" + string(way)
		if i, ok := index[k]; ok {
			return &out[i]
		}
		trusted := trusts(cfg.Plugins.SDKOptions[plugin], way)
		act, has := chosen[k]
		if !has {
			act = trusted
		}
		out = append(out, Acting{Plugin: plugin, Way: way, Name: names[plugin], Act: act, Chosen: has, Trusted: trusted})
		index[k] = len(out) - 1
		return &out[len(out)-1]
	}
	if box := cfg.Mail.Inbound.Address; box != "" && cfg.Mail.Inbound.IMAPHost != "" {
		for _, ma := range a.Instance.SDK.MailAddresses() {
			if slices.Contains(cfg.Plugins.SDKOptions[ma.Plugin].MailAddresses, ma.Def.GetAddress()) {
				e := entry(ma.Plugin, ActByMail)
				e.Addresses = append(e.Addresses, fullAddress(box, ma.Def.GetAddress()))
			}
		}
	}
	for _, ci := range a.Instance.SDK.ChatIntegrations() {
		e := entry(ci.Plugin, ActInChat)
		e.Services = append(e.Services, ci.Def.GetLabel().GetText())
	}
	return out, nil
}

// SetMyActing sets whether the plugin may act for the person of ctx in
// that way (audited).
func (a *App) SetMyActing(ctx context.Context, plugin string, way ActWay, act bool) error {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return apperr.ErrUnauthorized
	}
	list, err := a.MyActing(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(list, func(x Acting) bool { return x.Plugin == plugin && x.Way == way }) {
		return apperr.NotFound("plugin to act for you")
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO sdk_act_choices (user_id, plugin, way, act) VALUES ($1, $2, $3, $4)
			ON CONFLICT (user_id, plugin, way) DO UPDATE SET act = EXCLUDED.act, updated_at = now()`, uid, plugin, string(way), act); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "plugin.act", "user", uid, nil, map[string]any{"plugin": plugin, "way": string(way), "act": act})
	})
}
