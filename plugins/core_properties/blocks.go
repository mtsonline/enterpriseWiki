package core_properties

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/webhook"
)

// Values per block (decision of the project owner of 13.12.2026, plan
// "Umschaltbarer Status", part 3): a block in the content of a page (a
// status in a table row, for example) has a value of its own of a defined
// property. Such values live in the same table as the properties of the
// page, with the id of the block (empty for the page), so history, trends
// and reports cover both. Only defined properties have values per block:
// no free ones, no computed ones, none another plugin guards (those keep
// their meaning on the page). The rights are those of the page: whoever
// sees it sees the values, whoever may edit it changes them (and a
// definition can restrict both); a personal status is placed by its owner
// only.

// blockRe is the id of a block (as in the column plugin_prop_values.block).
var blockRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// maxBlocks is the number of blocks with values one page may have.
const maxBlocks = 2000

// BlockValues are the values of the blocks of a page the caller may see,
// with what is needed to show them.
type BlockValues struct {
	// Values by block and key.
	Values map[string]map[string]json.RawMessage `json:"values"`
	// Defs by key: name, type, options and whether the caller may change it.
	Defs map[string]BlockDef `json:"defs"`
}

// BlockDef describes a property with values per block.
type BlockDef struct {
	Label   string  `json:"label"`
	Type    string  `json:"type"`
	Options Options `json:"options"`
	CanEdit bool    `json:"can_edit"`
}

// loadBlocks returns the values of the blocks of element id as stored
// (every key), by block and key.
func loadBlocks(ctx context.Context, q db.Querier, id int64) (map[string]map[string]json.RawMessage, error) {
	rows, err := q.Query(ctx, `SELECT block, key, raw FROM plugin_prop_values WHERE element_id = $1 AND block <> '' ORDER BY block, key LIMIT $2`, id, maxBlocks*10)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]json.RawMessage{}
	for rows.Next() {
		var block, key string
		var raw json.RawMessage
		if err := rows.Scan(&block, &key, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		if out[block] == nil {
			out[block] = map[string]json.RawMessage{}
		}
		out[block][key] = raw
	}
	return out, rows.Err()
}

// blockDefs returns the definitions that apply to keys on element of type
// typ in categoryID: those of the category (inherited, global) and the
// personal ones among keys.
func (p *Plugin) blockDefs(ctx context.Context, categoryID int64, typ string, keys []string) (map[string]*Def, error) {
	defs, err := p.defsFor(ctx, p.host.DB, categoryID, typ)
	if err != nil {
		return nil, err
	}
	return defs, p.withPersonal(ctx, p.host.DB, defs, keys)
}

// visibleBlocks returns the values of the blocks of element id the caller
// may see, with the definitions of their keys and of extra (keys a page
// shows without a value yet: the choices of the first switch).
func (p *Plugin) visibleBlocks(ctx context.Context, id, categoryID int64, typ, lang string, canEditElement bool, extra []string) (BlockValues, error) {
	stored, err := loadBlocks(ctx, p.host.DB, id)
	if err != nil {
		return BlockValues{}, err
	}
	keys := slices.Clone(extra)
	for _, m := range stored {
		for k := range m {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	defs, err := p.blockDefs(ctx, categoryID, typ, keys)
	if err != nil {
		return BlockValues{}, err
	}
	pr := identity.From(ctx)
	out := BlockValues{Values: map[string]map[string]json.RawMessage{}, Defs: map[string]BlockDef{}}
	for _, k := range keys {
		d := defs[k]
		if d == nil || !d.canView(pr) {
			continue // a definition that does not apply any more, or hidden
		}
		out.Defs[k] = BlockDef{Label: d.Label(lang), Type: d.Type, Options: d.Options, CanEdit: canEditElement && d.canEdit(pr)}
	}
	for block, m := range stored {
		for k, v := range m {
			if _, ok := out.Defs[k]; !ok {
				continue
			}
			if out.Values[block] == nil {
				out.Values[block] = map[string]json.RawMessage{}
			}
			out.Values[block][k] = v
		}
	}
	return out, nil
}

// checkBlockInput validates the values raw ({"values": {…}}) of one block
// of element id with the rights of the caller.
func (p *Plugin) checkBlockInput(ctx context.Context, id, categoryID int64, typ, block string, raw json.RawMessage) (*change, error) {
	var in Input
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return nil, apperr.BadRequest("properties: %v", err)
	}
	if len(in.Free) > 0 {
		return nil, apperr.BadRequest("a block has values of defined properties only")
	}
	if len(in.Values) > MaxProps {
		return nil, apperr.BadRequest("at most %d properties", MaxProps)
	}
	keys := make([]string, 0, len(in.Values))
	for k := range in.Values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	defs, err := p.blockDefs(ctx, categoryID, typ, keys)
	if err != nil {
		return nil, err
	}
	stored, err := loadBlocks(ctx, p.host.DB, id)
	if err != nil {
		return nil, err
	}
	existing := stored[block]
	if existing == nil && len(stored) >= maxBlocks {
		return nil, apperr.BadRequest("at most %d blocks with values on a page", maxBlocks)
	}
	pr := identity.From(ctx)
	ch := &change{Block: block}
	for _, k := range keys {
		v := in.Values[k]
		d := defs[k]
		if d == nil {
			return nil, apperr.BadRequest("%q is not a defined property here", k)
		}
		t, _ := TypeByID(d.Type)
		if t.Computed || valueGuard(k) != nil {
			return nil, apperr.BadRequest("%s has no values per block", d.Label("en"))
		}
		if !d.canEdit(pr) {
			return nil, apperr.Forbidden("you may not change the property %q", d.Label("en"))
		}
		_, had := existing[k]
		tv, err := CheckValue(d.Label("en"), t, d.Options, v)
		if err != nil {
			return nil, err
		}
		if tv == nil {
			if had {
				ch.Del = append(ch.Del, k)
				ch.Status = ch.Status || d.Type == "status"
			}
			continue
		}
		if d.Type == "status" && (!had || !jsonEqual(existing[k], tv.Raw)) {
			ch.Status = true
		}
		// a personal status is placed by its owner only (as on the page)
		if d.OwnerID != nil && !had && pr.ID() != *d.OwnerID {
			return nil, apperr.Forbidden("only its owner places the personal property %q", d.Label("en"))
		}
		sv := setValue{Key: k, Type: d.Type, DefID: &d.ID, Raw: tv.Raw}
		if d.OwnerID != nil {
			sv.Label = d.Label("en") // kept if the owner's account goes
		}
		ch.Set = append(ch.Set, sv)
	}
	if len(ch.Set) == 0 && len(ch.Del) == 0 {
		return nil, nil
	}
	return ch, nil
}

func (p *Plugin) routesBlocks() {
	host := p.host
	// GET /elements/{id}/blocks?lang=&keys= – the values of the blocks of a
	// page (keys: definitions to include without a value)
	// action: core.properties.blocks
	host.Handle("GET", "/elements/{id}/blocks", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		cat, err := host.Content.ElementCategory(ctx, id, acl.View)
		if err != nil {
			return nil, err
		}
		var typ string
		// acl: checked above (ElementCategory)
		if err := host.DB.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, id).Scan(&typ); err != nil {
			return nil, err
		}
		var extra []string
		if q := r.URL.Query().Get("keys"); q != "" {
			for _, k := range strings.Split(q, ",") {
				if !keyRe.MatchString(k) || len(extra) >= MaxProps {
					return nil, apperr.BadRequest("keys: up to %d keys of properties, separated by commas", MaxProps)
				}
				extra = append(extra, k)
			}
		}
		// as in the editor: also through the instance the element belongs to
		_, editErr := host.Content.ElementAccess(ctx, id, acl.Edit)
		return p.visibleBlocks(ctx, id, cat, typ, r.URL.Query().Get("lang"), editErr == nil, extra)
	})
	// PUT /elements/{id}/blocks/{block} {"values": {…}} – change the values
	// of one block without a new version of the page
	// action: core.properties.blocks.set
	host.Handle("PUT", "/elements/{id}/blocks/{block}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		block := r.PathValue("block")
		if !blockRe.MatchString(block) {
			return nil, apperr.BadRequest("block: lower-case letters, digits, _ and -, at most 64")
		}
		ctx := r.Context()
		// the same rights as changing the properties of the page
		cat, err := host.Content.ElementAccess(ctx, id, acl.Edit)
		if err != nil {
			return nil, err
		}
		var typ string
		// acl: checked above (ElementAccess)
		if err := host.DB.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, id).Scan(&typ); err != nil {
			return nil, err
		}
		raw, err := readBody(r)
		if err != nil {
			return nil, err
		}
		ch, err := p.checkBlockInput(ctx, id, cat, typ, block, raw)
		if err != nil {
			return nil, err
		}
		if ch != nil {
			var after func()
			err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
				// acl: internal – row lock after the check
				if _, err := tx.Exec(ctx, `SELECT 1 FROM elements WHERE id=$1 FOR UPDATE`, id); err != nil {
					return err
				}
				if err := p.store(ctx, tx, id, ch); err != nil {
					return err
				}
				if host.Webhooks != nil { // with the change, as for the page
					host.Webhooks.EmitTx(ctx, tx, webhook.Event{Name: "element.properties", CategoryID: cat,
						Object: webhook.Object{Type: "element", ID: id, URL: fmt.Sprintf("/e/%d", id)}, Data: map[string]any{"keys": ch.keys(), "block": block}})
				}
				if err := audit.Log(ctx, tx, "element.properties", "element", id, nil, ch); err != nil {
					return err
				}
				if ch.Status { // the watchers learn about a switched status, as for the page
					var err error
					after, err = host.Content.TouchTx(ctx, tx, id)
					return err
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			if after != nil {
				after()
			}
		}
		return p.visibleBlocks(ctx, id, cat, typ, r.URL.Query().Get("lang"), true, nil)
	})
}

// keepBlocks implements content.StatusBlocksKeeper: the values of blocks
// that are no longer on the page (in none of its languages) are removed in
// the transaction of the saved version, each with an entry "block_removed"
// in the history, which keeps the last value readable there.
func keepBlocks(ctx context.Context, tx pgx.Tx, id int64, keep []string) error {
	_, err := tx.Exec(ctx, `WITH gone AS (
			DELETE FROM plugin_prop_values WHERE element_id = $1 AND block <> '' AND NOT (block = ANY($2)) RETURNING key, block)
		INSERT INTO plugin_prop_history(element_id, key, block, raw, changed_by, reason)
		SELECT $1, key, block, NULL, $3, 'block_removed' FROM gone`, id, keep, nullUser(ctx))
	return err
}

// nullUser is the account of ctx, nil for none.
func nullUser(ctx context.Context) *int64 {
	if id := identity.From(ctx).ID(); id != 0 {
		return &id
	}
	return nil
}

// loadBlockValues returns the values of the blocks of the elements ids, by
// element and block, as stored (the caller filters by the definitions it
// may see), for the rows of a query with Query.Blocks.
func loadBlockValues(ctx context.Context, q db.Querier, ids []int64) (map[int64]map[string][]Value, error) {
	rows, err := q.Query(ctx, `SELECT element_id, block, key, type, def_id, label, raw FROM plugin_prop_values
		WHERE element_id = ANY($1) AND block <> '' ORDER BY element_id, block, position, key`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]map[string][]Value{}
	for rows.Next() {
		var id int64
		var block string
		var v Value
		if err := rows.Scan(&id, &block, &v.Key, &v.Type, &v.DefID, &v.Label, &v.Value); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string][]Value{}
		}
		out[id][block] = append(out[id][block], v)
	}
	return out, rows.Err()
}
