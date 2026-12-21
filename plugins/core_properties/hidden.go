package core_properties

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// Values only for those who may edit a page (decision of the project
// owner of 21.12.2026): fields of an imported page that the source did not
// show its readers, which may hold notes of the editors. They live in
// plugin_prop_hidden, which nothing that shows or lists properties reads;
// only the routes here show them, and only with the right to edit the
// page. Made visible, a value becomes a free property of the page, through
// the same checks as one entered by hand.

// HiddenValue is a value only editors see.
type HiddenValue struct {
	Key   string          `json:"key"`
	Label string          `json:"label"`
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value"`
	Group string          `json:"group,omitempty"`
	// Text is the value as text (a formatted text without its marks)
	Text string `json:"text"`
}

// hiddenOf lists the hidden values of an element (the caller checked the
// right to edit it).
func (p *Plugin) hiddenOf(ctx context.Context, q db.Querier, id int64) ([]HiddenValue, error) {
	// acl: checked by the caller (edit)
	rows, err := q.Query(ctx, `SELECT key, label, type, raw, grp FROM plugin_prop_hidden WHERE element_id = $1 ORDER BY grp, key LIMIT $2`, id, MaxProps*2)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (HiddenValue, error) {
		var v HiddenValue
		err := r.Scan(&v.Key, &v.Label, &v.Type, &v.Value, &v.Group)
		return v, err
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		var s string
		if json.Unmarshal(out[i].Value, &s) == nil {
			if out[i].Type == "richtext" {
				s = RichTextPlain(s)
			}
			out[i].Text = s
		} else {
			out[i].Text = string(out[i].Value)
		}
	}
	return out, nil
}

// routesHidden adds the routes of hidden values.
func (p *Plugin) routesHidden() {
	host := p.host
	// editable checks that the caller may edit the element and returns its
	// category and type
	editable := func(r *http.Request) (int64, int64, string, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return 0, 0, "", err
		}
		cat, err := host.Content.ElementAccess(r.Context(), id, acl.Edit)
		if err != nil {
			return 0, 0, "", err
		}
		var typ string
		// acl: checked above (ElementAccess)
		if err := host.DB.QueryRow(r.Context(), `SELECT type FROM elements WHERE id=$1`, id).Scan(&typ); err != nil {
			return 0, 0, "", err
		}
		return id, cat, typ, nil
	}
	// GET /elements/{id}/hidden – values only editors see
	// action: core.properties.hidden.list
	host.Handle("GET", "/elements/{id}/hidden", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, _, _, err := editable(r)
		if err != nil {
			return nil, err
		}
		items, err := p.hiddenOf(r.Context(), host.DB, id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": items}, nil
	})
	// POST /elements/{id}/hidden/{key}/show – make a value visible: it
	// becomes a free property of the page (needs free properties there)
	// action: core.properties.hidden.show
	host.Handle("POST", "/elements/{id}/hidden/{key}/show", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, cat, typ, err := editable(r)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		key := r.PathValue("key")
		var v HiddenValue
		// acl: checked above (edit)
		err = host.DB.QueryRow(ctx, `SELECT key, label, type, raw FROM plugin_prop_hidden WHERE element_id = $1 AND key = $2`, id, key).Scan(&v.Key, &v.Label, &v.Type, &v.Value)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.NotFound("hidden value")
		}
		if err != nil {
			return nil, err
		}
		// a property with the key stays as it is: nothing is overwritten
		existing, err := p.load(ctx, host.DB, []int64{id})
		if err != nil {
			return nil, err
		}
		for _, x := range existing[id] {
			if x.Key == key {
				return nil, apperr.Conflict("the page has a property %q already", key)
			}
		}
		in := Input{Values: map[string]json.RawMessage{key: v.Value}, Free: map[string]FreeMeta{key: {Type: v.Type, Label: v.Label}}}
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		_, err = p.applyWith(ctx, id, cat, typ, raw, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `DELETE FROM plugin_prop_hidden WHERE element_id = $1 AND key = $2`, id, key)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return apperr.Conflict("the value changed meanwhile")
			}
			return audit.Log(ctx, tx, "element.property_shown", "element", id, nil, map[string]any{"key": key})
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})
	// DELETE /elements/{id}/hidden/{key} – remove a hidden value
	// action: core.properties.hidden.delete
	host.Handle("DELETE", "/elements/{id}/hidden/{key}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, _, _, err := editable(r)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		key := r.PathValue("key")
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			var before json.RawMessage
			// acl: checked above (edit)
			err := tx.QueryRow(ctx, `DELETE FROM plugin_prop_hidden WHERE element_id = $1 AND key = $2 RETURNING raw`, id, key).Scan(&before)
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("hidden value")
			}
			if err != nil {
				return err
			}
			return audit.Log(ctx, tx, "element.property_hidden_deleted", "element", id, map[string]any{"key": key, "value": before}, nil)
		})
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
}
