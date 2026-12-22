package core_properties

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// importProperties writes the properties of an element of the full import
// (decisions of the project owner of 21.12.2026): the visible ones as
// free properties, with the checks of a value entered by hand and the
// rights of who imports; the hidden ones for the editors of the page only.
// A category the run created allows free properties. Nothing is sent
// outside (no webhook, no notification). The test run checks the values
// and, outside a category of the run, whether free properties may be set.
func (p *Plugin) importProperties(ctx context.Context, in content.ImportedProperties) error {
	visible := Input{Values: map[string]json.RawMessage{}, Free: map[string]FreeMeta{}}
	var hidden []content.ImportedProperty
	for _, x := range in.Props {
		if x.Hidden {
			hidden = append(hidden, x)
			continue
		}
		visible.Values[x.Key] = x.Value
		visible.Free[x.Key] = FreeMeta{Type: x.Type, Label: x.Label}
	}
	raw, err := json.Marshal(visible)
	if err != nil {
		return err
	}
	if in.Test {
		for _, x := range in.Props {
			t, ok := TypeByID(x.Type)
			if !ok {
				return badType(x)
			}
			if t.Storage == StoreRefs {
				continue // its elements get their numbers only when written
			}
			if _, err := p.checkValue(ctx, x.Key, t, Options{Multiple: true}, x.Value); err != nil {
				return err
			}
		}
		if in.OwnCategory || len(visible.Values) == 0 {
			return nil // the category the run creates allows them
		}
		_, err := p.checkInput(ctx, p.host.Content, 0, in.CategoryID, in.Type, raw)
		return err
	}
	if in.OwnCategory {
		// acl: internal – a category the run created (who imports manages it)
		if _, err := p.host.DB.Exec(ctx, `INSERT INTO plugin_prop_settings(category_id, free) VALUES ($1, 'allow') ON CONFLICT (category_id) DO NOTHING`, in.CategoryID); err != nil {
			return err
		}
	}
	var ch *change
	if len(visible.Values) > 0 {
		if ch, err = p.checkInput(ctx, p.host.Content, in.ElementID, in.CategoryID, in.Type, raw); err != nil {
			return err
		}
	}
	return db.Tx(ctx, p.host.DB, func(tx pgx.Tx) error {
		if ch != nil {
			if err := p.store(ctx, tx, in.ElementID, ch); err != nil {
				return err
			}
		}
		for _, x := range hidden {
			// acl: internal – an element the run wrote
			if _, err := tx.Exec(ctx, `INSERT INTO plugin_prop_hidden(element_id, key, label, type, raw, grp) VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (element_id, key) DO NOTHING`, in.ElementID, x.Key, x.Label, x.Type, []byte(x.Value), x.Group); err != nil {
				return err
			}
		}
		return audit.Log(ctx, tx, "element.properties_import", "element", in.ElementID, nil, map[string]any{"run": in.Run, "properties": len(visible.Values), "hidden": len(hidden)})
	})
}

// badType is the error for a type the plugin does not know.
func badType(x content.ImportedProperty) error {
	return apperr.BadRequest("%s: unknown type %q", x.Key, x.Type)
}
