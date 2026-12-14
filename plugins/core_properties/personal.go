package core_properties

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Personal definitions (decision of the project owner of 13.12.2026, plan
// "Umschaltbarer Status", part 1): a status of one person with its own
// choices and colours, managed in the profile. Only its owner places it on
// a page (checkInput); everyone who reads the page sees its value with
// name and colour (visible); whoever may edit the page changes the value.
// They never apply by category (defsFor leaves them out), and the
// administration does not change them (loadSharedDef). The stored key is
// u<owner>_<key>, which only personal definitions may use (a rule of the
// database), so keys never collide.

// limitPersonalDefs is the expert setting for the personal definitions of
// one person (declared in plugin.json).
const limitPersonalDefs = "core.properties.personal_defs"

// personalOwner returns the signed-in person for their own definitions:
// a person (also on the command line with --as), and a key only if it may
// change the person's everyday data (KeyMayWrite) when write is true.
func personalOwner(r *http.Request, write bool) (*identity.Principal, error) {
	pr := identity.From(r.Context())
	if pr == nil {
		return nil, apperr.ErrUnauthorized
	}
	if pr.ID() == 0 {
		return nil, apperr.BadRequest("personal properties belong to a person: on the command line give --as USER")
	}
	if write && !pr.KeyMayWrite() {
		return nil, apperr.ErrForbidden
	}
	return pr, nil
}

// personalKey is the stored key of the personal definition key of uid.
func personalKey(uid int64, key string) string { return fmt.Sprintf("u%d_%s", uid, key) }

// loadOwnDef loads a personal definition of uid; NotFound for any other.
func (p *Plugin) loadOwnDef(ctx context.Context, uid, id int64) (*Def, error) {
	d, err := p.loadDef(ctx, id)
	if err == nil && (d.OwnerID == nil || *d.OwnerID != uid) {
		return nil, apperr.NotFound("property definition")
	}
	return d, err
}

// checkPersonal validates a personal definition of uid: a status without
// category, element types, restrictions, default or requirement; the key
// as given gets the prefix of the owner.
func (p *Plugin) checkPersonal(uid int64, d *Def, key string) error {
	key = strings.ToLower(strings.TrimSpace(key))
	if !keyRe.MatchString(key) {
		return apperr.BadRequest("key: lower-case letters, digits and _, starting with a letter (max. 63)")
	}
	d.Key = personalKey(uid, key)
	if len(d.Key) > 63 {
		return apperr.BadRequest("key: at most %d characters", 63-len(personalKey(uid, "")))
	}
	if d.Type == "" {
		d.Type = "status"
	}
	if d.Type != "status" {
		return apperr.BadRequest("a personal property is a status")
	}
	d.OwnerID, d.CategoryID = &uid, nil
	d.ElementTypes, d.ViewSubjects, d.EditSubjects = nil, nil, nil
	d.Required, d.Default = false, nil
	if err := p.check(d); err != nil {
		return err
	}
	if len(d.Options.Choices) == 0 {
		return apperr.BadRequest("a status needs at least one choice")
	}
	return nil
}

func (p *Plugin) routesPersonal() {
	host := p.host
	// GET /me/defs – one's personal definitions
	// action: core.properties.personal.list
	host.Handle("GET", "/me/defs", func(w http.ResponseWriter, r *http.Request) (any, error) {
		pr, err := personalOwner(r, false)
		if err != nil {
			return nil, err
		}
		rows, err := host.DB.Query(r.Context(), `SELECT `+defCols+` FROM plugin_prop_defs d WHERE d.owner_id = $1 ORDER BY d.position, d.key`, pr.ID())
		if err != nil {
			return nil, err
		}
		list, err := pgx.CollectRows(rows, scanDef)
		if err != nil {
			return nil, err
		}
		return map[string]any{"defs": list, "palette": Palette, "prefix": personalKey(pr.ID(), ""), "max": host.Limit(limitPersonalDefs)}, nil
	})
	// POST /me/defs – a new personal definition {key, labels, options}
	// action: core.properties.personal.create
	host.Handle("POST", "/me/defs", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		pr, err := personalOwner(r, true)
		if err != nil {
			return nil, err
		}
		var d Def
		if err := h.Decode(r, &d); err != nil {
			return nil, err
		}
		uid := pr.ID()
		if err := p.checkPersonal(uid, &d, d.Key); err != nil {
			return nil, err
		}
		opts, _ := json.Marshal(d.Options)
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			// the count under a lock of the person's row: two requests at
			// once never pass the limit
			var n int64
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM plugin_prop_defs WHERE owner_id = (SELECT id FROM users WHERE id = $1 FOR UPDATE)`, uid).Scan(&n); err != nil {
				return err
			}
			if max := host.Limit(limitPersonalDefs); n >= max {
				return apperr.BadRequest("at most %d personal properties (expert setting %s)", max, limitPersonalDefs)
			}
			if err := tx.QueryRow(ctx, `INSERT INTO plugin_prop_defs(category_id, key, labels, help, type, options, position, show_on_page, owner_id)
				VALUES (NULL, $1, $2, $3, $4, $5, $6, true, $7) RETURNING id`, d.Key, d.Labels, d.Help, d.Type, opts, d.Position, uid).Scan(&d.ID); err != nil {
				if db.IsUniqueViolation(err) {
					return apperr.Conflict("you have a personal property %q already", strings.TrimPrefix(d.Key, personalKey(uid, "")))
				}
				return err
			}
			return audit.Log(ctx, tx, "properties.personal.define", "property", d.ID, nil, d)
		})
		if err != nil {
			return nil, err
		}
		return h.Created{V: d}, nil
	})
	// PUT /me/defs/{id} – change one's personal definition (the key stays)
	// action: core.properties.personal.update
	host.Handle("PUT", "/me/defs/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		pr, err := personalOwner(r, true)
		if err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		old, err := p.loadOwnDef(ctx, pr.ID(), id)
		if err != nil {
			return nil, err
		}
		var d Def
		if err := h.Decode(r, &d); err != nil {
			return nil, err
		}
		d.ID = old.ID
		if err := p.checkPersonal(pr.ID(), &d, strings.TrimPrefix(old.Key, personalKey(pr.ID(), ""))); err != nil {
			return nil, err
		}
		opts, _ := json.Marshal(d.Options)
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE plugin_prop_defs SET labels=$2, help=$3, options=$4, position=$5, updated_at=now() WHERE id=$1 AND owner_id=$6`,
				id, d.Labels, d.Help, opts, d.Position, pr.ID()); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "properties.personal.define", "property", id, old, d)
		})
		if err != nil {
			return nil, err
		}
		return d, nil
	})
	// DELETE /me/defs/{id} – remove one's personal definition; values on
	// pages stay as free properties with its name (nothing is lost)
	// action: core.properties.personal.delete
	host.Handle("DELETE", "/me/defs/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		pr, err := personalOwner(r, true)
		if err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		old, err := p.loadOwnDef(ctx, pr.ID(), id)
		if err != nil {
			return nil, err
		}
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			if err := keepPersonalValues(ctx, tx, []int64{id}); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM plugin_prop_defs WHERE id=$1 AND owner_id=$2`, id, pr.ID()); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "properties.personal.undefine", "property", id, old, nil)
		})
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
}

// A value of a personal definition also stores the name of the
// definition (checkInput): when the account of its owner is deleted, the
// database deletes the definition and the value stays a free property with
// that name.

// keepPersonalValues turns the values of personal definitions into free
// properties with the name of the definition (in English, as elsewhere),
// before the definitions go: the values on pages are never lost. The key
// keeps its prefix, so it cannot collide with another property.
func keepPersonalValues(ctx context.Context, tx pgx.Tx, ids []int64) error {
	_, err := tx.Exec(ctx, `UPDATE plugin_prop_values v SET def_id = NULL,
			label = COALESCE(NULLIF(d.labels->>'en', ''), NULLIF(d.labels->>'de', ''), d.key)
		FROM plugin_prop_defs d WHERE v.def_id = d.id AND d.id = ANY($1)`, ids)
	return err
}
