package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// sdkMandates keeps the mandates of SDK plugins (capability mandates@1,
// table sdk_mandates): a plugin may later act for a person, for exactly
// what the person started in it. A mandate gives a call of the person
// whose rights are checked as always at that moment: never more than the
// person may do then. Creating, using and revoking are audited; what the
// plugin does with a mandate is logged as done through the plugin in the
// person's name.
type sdkMandates struct{ in *Instance }

// errNoMandate answers every mandate that cannot be used, whatever the
// reason: the plugin learns nothing about mandates that are not its own.
var errNoMandate = status.Error(codes.NotFound, "no usable mandate")

// CreateMandate keeps a mandate for the person of the call.
func (b sdkMandates) CreateMandate(ctx context.Context, q sdkhost.ContentQuery, in sdkhost.NewMandate) (*pluginv1.Mandate, error) {
	a, ctx, ok := sdkContent(b).as(ctx, q)
	if !ok {
		return nil, errNothing
	}
	p := identity.From(ctx)
	c := b.in.Config.Get()
	if max := time.Duration(limits.Value(c, limits.SDKMandateDays)) * 24 * time.Hour; in.NotAfter.After(time.Now().Add(max)) {
		return nil, status.Errorf(codes.InvalidArgument, "not_after: at most %d days ahead (%s)", limits.Value(c, limits.SDKMandateDays), limits.SDKMandateDays)
	}
	label, _ := json.Marshal(in.Label)
	var id string
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var open int64
		// the person's mandates of this plugin are counted under a lock
		// of the person, so two calls at once cannot pass the limit
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('sdk_mandates'), hashtext($1::text || ':' || $2::bigint::text))`, q.PluginID, p.UserID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM sdk_mandates WHERE user_id = $1 AND plugin_id = $2 AND revoked_at IS NULL AND uses_left > 0 AND not_after > now()`,
			p.UserID, q.PluginID).Scan(&open); err != nil {
			return err
		}
		if open >= limits.Value(c, limits.SDKMandatesPerPerson) {
			return status.Errorf(codes.ResourceExhausted, "the plugin holds %d mandates of this person already (%s)", open, limits.SDKMandatesPerPerson)
		}
		if err := tx.QueryRow(ctx, `INSERT INTO sdk_mandates (plugin_id, user_id, purpose, label, not_after, uses_left) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text`,
			q.PluginID, p.UserID, in.Purpose, label, in.NotAfter, in.Uses).Scan(&id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "plugin.mandate.create", "user", p.UserID, nil,
			map[string]any{"plugin": q.PluginID, "mandate": id, "purpose": in.Purpose, "not_after": in.NotAfter.UTC(), "uses": in.Uses})
	})
	if err != nil {
		return nil, err
	}
	return &pluginv1.Mandate{Id: id, Purpose: in.Purpose, NotAfter: timestamppb.New(in.NotAfter), UsesLeft: int32(in.Uses), // #nosec G115 -- at most 100
		Person: &pluginv1.PersonRef{Id: p.UserID, Username: p.Username, DisplayName: p.DisplayName}}, nil
}

// UseMandate takes one use of a mandate of the plugin and gives a call of
// its person: only the plugin's own mandate on the site, for the same
// purpose, before its end, with uses left, not revoked, for an active
// person, and only while the plugin still has the grant.
func (b sdkMandates) UseMandate(ctx context.Context, pluginID, site, id, purpose string) (sdkhost.Call, int, error) {
	a := b.in.Site(site)
	if a == nil {
		return sdkhost.Call{}, 0, errNoMandate
	}
	var uid int64
	var left int
	var p *identity.Principal
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE sdk_mandates SET uses_left = uses_left - 1, last_used_at = now()
			WHERE id = $1::uuid AND plugin_id = $2 AND purpose = $3 AND revoked_at IS NULL AND uses_left > 0 AND not_after > now()
			RETURNING user_id, uses_left`, id, pluginID, purpose).Scan(&uid, &left)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoMandate
		}
		if err != nil {
			return err
		}
		// a disabled person (or an account that is no person) has no
		// mandates: LoadPrincipalQ refuses it
		if p, err = a.Auth.LoadPrincipalQ(ctx, tx, uid); err != nil {
			if code, _, _ := apperr.Status(err); code == http.StatusNotFound || code == http.StatusUnauthorized {
				return errNoMandate // gone or disabled
			}
			return err
		}
		actx := audit.ThroughPlugin(identity.With(identity.WithSite(ctx, a.Site), p), pluginID)
		return audit.Log(actx, tx, "plugin.mandate.use", "user", uid, nil, map[string]any{"plugin": pluginID, "mandate": id, "purpose": purpose, "uses_left": left})
	})
	if err != nil {
		return sdkhost.Call{}, 0, err
	}
	// the calls with it act as the person, marked as through a mandate of
	// the plugin (identity.Principal.Via)
	p.Via = "mandate:" + pluginID
	return sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, SiteURL: b.in.Config.Get().Server.BaseURL, Language: policyLanguage(p, ""), Identity: p}, left, nil
}

// RevokeMandate takes a mandate of the plugin back (the plugin revokes it).
func (b sdkMandates) RevokeMandate(ctx context.Context, pluginID, site, id string) error {
	a := b.in.Site(site)
	if a == nil {
		return errNoMandate
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var uid int64
		err := tx.QueryRow(ctx, `UPDATE sdk_mandates SET revoked_at = now(), revoked_by = 'plugin' WHERE id = $1::uuid AND plugin_id = $2 AND revoked_at IS NULL RETURNING user_id`,
			id, pluginID).Scan(&uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoMandate
		}
		if err != nil {
			return err
		}
		actx, err := pluginActor(ctx, tx, pluginID, a.Site)
		if err != nil {
			return err
		}
		return audit.Log(actx, tx, "plugin.mandate.revoke", "user", uid, nil, map[string]any{"plugin": pluginID, "mandate": id, "by": "plugin"})
	})
}

// Mandate is a mandate of an SDK plugin as the person and the
// administration see it.
type Mandate struct {
	ID         string            `json:"id"`
	Plugin     string            `json:"plugin"`
	UserID     int64             `json:"user_id"`
	Person     string            `json:"person,omitempty"`
	Purpose    string            `json:"purpose"`
	Label      map[string]string `json:"label"`
	NotAfter   time.Time         `json:"not_after"`
	UsesLeft   int               `json:"uses_left"`
	CreatedAt  time.Time         `json:"created_at"`
	LastUsedAt *time.Time        `json:"last_used_at,omitempty"`
}

// ListMandates lists the open mandates (not revoked, not used up, not
// ended): of the person of ctx, or with plugin of that plugin for the
// administration (at most 1000, newest first).
func (a *App) ListMandates(ctx context.Context, plugin string, all bool) ([]Mandate, error) {
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	rows, err := a.DB.Query(ctx, `SELECT m.id::text, m.plugin_id, m.user_id, u.display_name, m.purpose, m.label, m.not_after, m.uses_left, m.created_at, m.last_used_at
		FROM sdk_mandates m JOIN users u ON u.id = m.user_id
		WHERE m.revoked_at IS NULL AND m.uses_left > 0 AND m.not_after > now() AND ($1 OR m.user_id = $2) AND ($3 = '' OR m.plugin_id = $3)
		ORDER BY m.created_at DESC LIMIT 1000`, all, p.UserID, plugin)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Mandate, error) {
		var m Mandate
		err := r.Scan(&m.ID, &m.Plugin, &m.UserID, &m.Person, &m.Purpose, &m.Label, &m.NotAfter, &m.UsesLeft, &m.CreatedAt, &m.LastUsedAt)
		return m, err
	})
}

// RevokeMandate revokes a mandate: the person their own, the
// administration (all) any. Audited.
func (a *App) RevokeMandate(ctx context.Context, id string, all bool) error {
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return apperr.ErrUnauthorized
	}
	by := "person"
	if all {
		by = "admin"
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var plugin string
		var uid int64
		err := tx.QueryRow(ctx, `UPDATE sdk_mandates SET revoked_at = now(), revoked_by = $3 WHERE id::text = $1 AND revoked_at IS NULL AND ($4 OR user_id = $2)
			RETURNING plugin_id, user_id`, id, p.UserID, by, all).Scan(&plugin, &uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("mandate")
		}
		if err != nil {
			return fmt.Errorf("revoke mandate: %w", err)
		}
		return audit.Log(ctx, tx, "plugin.mandate.revoke", "user", uid, nil, map[string]any{"plugin": plugin, "mandate": id, "by": by})
	})
}
