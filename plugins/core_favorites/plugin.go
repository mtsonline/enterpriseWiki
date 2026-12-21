// Package core_favorites lets signed-in users mark pages and categories as
// favorites. The list only shows what the user may (still) see.
package core_favorites

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

//go:embed plugin.json
var manifest []byte

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed locales/*.json
var locales embed.FS

// Max is the maximum number of favorites per user.
const Max = 200

// Plugin is the favorites plugin.
type Plugin struct{ host *coreplugin.Host }

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Favorite is one entry of the list.
type Favorite struct {
	Type   string            `json:"type"` // element | category
	ID     int64             `json:"id"`
	Titles map[string]string `json:"titles"`
	URL    string            `json:"url"`  // readable path in the default language (or /e/12)
	URLs   map[string]string `json:"urls"` // readable path per language
}

type item struct {
	Type string `json:"type"`
	ID   int64  `json:"id"`
}

func me(ctx context.Context) (int64, error) {
	p := identity.From(ctx)
	if p == nil || p.ID() == 0 {
		return 0, apperr.ErrUnauthorized
	}
	if !perm.Has(ctx, "core.favorites.use") {
		return 0, apperr.ErrForbidden
	}
	return p.ID(), nil
}

// visible checks that the caller may view the target.
func (p *Plugin) visible(ctx context.Context, typ string, id int64) error {
	switch typ {
	case "element":
		_, err := p.host.Content.ElementCategory(ctx, id, acl.View)
		return err
	case "category":
		return p.host.Content.Require(ctx, id, acl.View)
	}
	return apperr.BadRequest("type must be element or category")
}

// List is the answer of all routes: the favorites. Where the list is shown
// is decided by the placement of the block core.favorites (default: sidebar;
// hidden there, the list is only in the profile).
type List struct {
	Items []Favorite `json:"items"`
}

func (p *Plugin) list(ctx context.Context, uid int64) (*List, error) {
	items, err := p.items(ctx, uid)
	if err != nil {
		return nil, err
	}
	return &List{Items: items}, nil
}

// items returns the visible favorites of the caller in their order.
func (p *Plugin) items(ctx context.Context, uid int64) ([]Favorite, error) {
	// acl: checked per item below (visible: ElementCategory)
	rows, err := p.host.DB.Query(ctx, `SELECT f.target_type, f.target_id,
			COALESCE(CASE f.target_type WHEN 'element' THEN (SELECT e.titles FROM elements e WHERE e.id=f.target_id AND e.deleted_at IS NULL)
				ELSE (SELECT c.titles FROM categories c WHERE c.id=f.target_id AND c.deleted_at IS NULL) END, 'null'::jsonb)
		FROM plugin_favorites f WHERE f.user_id=$1 ORDER BY f.position, f.created_at`, uid)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Favorite, error) {
		var f Favorite
		return f, r.Scan(&f.Type, &f.ID, &f.Titles)
	})
	if err != nil {
		return nil, err
	}
	out := make([]Favorite, 0, len(all))
	for _, f := range all {
		if f.Titles == nil || p.visible(ctx, f.Type, f.ID) != nil {
			continue // deleted or no longer visible (kept, it may come back)
		}
		f.URLs = p.host.Content.Paths(ctx, f.Type, f.ID)
		f.URL = f.URLs[p.host.Config.Get().I18n.DefaultLanguage]
		if f.URL == "" {
			f.URL = fmt.Sprintf("/%s/%d", f.Type[:1], f.ID)
		}
		out = append(out, f)
	}
	return out, nil
}

// Setup implements coreplugin.SetupPlugin.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("favorites", "plugin_favorites.user_id:own")
	p.host = host
	host.Content.SetMarkImporter("favorite", host.Manifest.ID, p.importFavorite)
	// GET / – my favorites
	// action: core.favorites.list
	host.Handle("GET", "/", func(w http.ResponseWriter, r *http.Request) (any, error) {
		uid, err := me(r.Context())
		if err != nil {
			return nil, err
		}
		return p.list(r.Context(), uid)
	})
	// POST / {"type": "element", "id": 12} – add (at the end)
	// action: core.favorites.add
	host.Handle("POST", "/", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		uid, err := me(ctx)
		if err != nil {
			return nil, err
		}
		var in item
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := p.visible(ctx, in.Type, in.ID); err != nil {
			return nil, err
		}
		var n int
		if err := host.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_favorites WHERE user_id=$1`, uid).Scan(&n); err != nil {
			return nil, err
		}
		if n >= Max {
			return nil, apperr.BadRequest("at most %d favorites", Max)
		}
		if _, err := host.DB.Exec(ctx, `INSERT INTO plugin_favorites(user_id, target_type, target_id, position)
			VALUES ($1,$2,$3,(SELECT COALESCE(max(position)+1, 0) FROM plugin_favorites WHERE user_id=$1)) ON CONFLICT DO NOTHING`, uid, in.Type, in.ID); err != nil {
			return nil, err
		}
		return p.list(ctx, uid)
	})
	// DELETE /{type}/{id} – remove
	// action: core.favorites.remove
	host.Handle("DELETE", "/{type}/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		uid, err := me(ctx)
		if err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err := host.DB.Exec(ctx, `DELETE FROM plugin_favorites WHERE user_id=$1 AND target_type=$2 AND target_id=$3`, uid, r.PathValue("type"), id); err != nil {
			return nil, err
		}
		return p.list(ctx, uid)
	})
	// PUT /order {"items": [{"type": "element", "id": 12}, …]} – new order
	// action: core.favorites.order
	host.Handle("PUT", "/order", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		uid, err := me(ctx)
		if err != nil {
			return nil, err
		}
		var in struct {
			Items []item `json:"items"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
			for i, it := range in.Items {
				if _, err := tx.Exec(ctx, `UPDATE plugin_favorites SET position=$4 WHERE user_id=$1 AND target_type=$2 AND target_id=$3`, uid, it.Type, it.ID, i); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return p.list(ctx, uid)
	})
	return nil
}

// importFavorite writes a favorite of the full import for the person of
// the context, with the same checks as adding one (the permission, the
// target visible to the person, the limit), at the end of the list.
func (p *Plugin) importFavorite(ctx context.Context, in content.ImportedMark) error {
	uid, err := me(ctx)
	if err != nil {
		return err
	}
	if in.TargetType != "element" && in.TargetType != "category" {
		return apperr.BadRequest("type must be element or category")
	}
	if in.Test {
		return nil
	}
	if err := p.visible(ctx, in.TargetType, in.TargetID); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		var n int
		var there bool
		if err := tx.QueryRow(ctx, `SELECT count(*), bool_or(target_type=$2 AND target_id=$3) IS TRUE FROM plugin_favorites WHERE user_id=$1`,
			uid, in.TargetType, in.TargetID).Scan(&n, &there); err != nil {
			return err
		}
		if there {
			return nil // already a favorite (also when the import goes on)
		}
		if n >= Max {
			return apperr.BadRequest("at most %d favorites", Max)
		}
		_, err := tx.Exec(ctx, `INSERT INTO plugin_favorites(user_id, target_type, target_id, position, created_at)
			VALUES ($1,$2,$3,(SELECT COALESCE(max(position)+1, 0) FROM plugin_favorites WHERE user_id=$1),$4) ON CONFLICT DO NOTHING`,
			uid, in.TargetType, in.TargetID, in.At)
		return err
	})
}
