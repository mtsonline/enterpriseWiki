package core_properties

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// The values the macro "status" shows with the parameter property (plan
// "Umschaltbarer Status", part 4; content.StatusProvider). All statuses of
// a page are loaded once per rendering (content.Memo), so a table with a
// status in every row costs a handful of queries, not one per row. The
// macro is rendered for a viewer who may see the page; the rights of each
// property apply on top.

// pageStatuses are the values and definitions of one page for one viewer.
type pageStatuses struct {
	cat     int64
	typ     string
	defs    map[string]*Def
	page    map[string]json.RawMessage
	blocks  map[string]map[string]json.RawMessage
	canEdit bool // the viewer may edit the page
}

// loadStatuses reads the values of the page and its blocks with the
// definitions that apply to them.
func (p *Plugin) loadStatuses(ctx context.Context, id int64) (*pageStatuses, error) {
	host := p.host
	cat, err := host.Content.ElementCategory(ctx, id, acl.View)
	if err != nil {
		return nil, err
	}
	ps := &pageStatuses{cat: cat, page: map[string]json.RawMessage{}}
	// acl: checked above (ElementCategory)
	if err := host.DB.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, id).Scan(&ps.typ); err != nil {
		return nil, err
	}
	vals, err := p.load(ctx, host.DB, []int64{id})
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, v := range vals[id] {
		ps.page[v.Key] = v.Value
		keys = append(keys, v.Key)
	}
	if ps.blocks, err = loadBlocks(ctx, host.DB, id); err != nil {
		return nil, err
	}
	for _, m := range ps.blocks {
		for k := range m {
			keys = append(keys, k)
		}
	}
	if ps.defs, err = p.blockDefs(ctx, cat, ps.typ, keys); err != nil {
		return nil, err
	}
	// as in the editor: also through the instance the element belongs to
	_, editErr := host.Content.ElementAccess(ctx, id, acl.Edit)
	ps.canEdit = editErr == nil
	return ps, nil
}

// statusOf implements content.StatusProvider.
func (p *Plugin) statusOf(ctx context.Context, rc content.RenderContext, key, block string) (content.StatusShown, bool) {
	if rc.ElementID <= 0 {
		return content.StatusShown{}, false // a preview without a page: no values
	}
	ps, err := content.Memo(ctx, fmt.Sprintf("core.properties.status:%d", rc.ElementID), func() (*pageStatuses, error) {
		return p.loadStatuses(ctx, rc.ElementID)
	})
	if err != nil || ps == nil {
		return content.StatusShown{}, false
	}
	d := ps.defs[key]
	if d == nil && personalKeyRe.MatchString(key) {
		// a personal status its owner has not given a value here yet
		one := map[string]*Def{}
		if err := p.withPersonal(ctx, p.host.DB, one, []string{key}); err == nil {
			d = one[key]
		}
	}
	pr := identity.From(ctx)
	if d == nil || d.Type != "status" || !d.canView(pr) {
		return content.StatusShown{}, false
	}
	raw := ps.page[key]
	if block != "" {
		raw = ps.blocks[block][key]
	}
	var value string
	_ = json.Unmarshal(raw, &value)
	st := content.StatusShown{Name: d.Label(rc.Lang), Value: value}
	for _, c := range d.Options.Choices {
		if c.Value == value {
			st.Label, st.Color = pick(c.Labels, rc.Lang), c.Color
			if st.Label == "" {
				st.Label = c.Value
			}
		}
	}
	if st.Label == "" {
		st.Label = value // a value whose choice was removed: shown as stored
	}
	// a personal status is placed by its owner only; once there, whoever
	// may edit the page switches it
	st.CanEdit = ps.canEdit && d.canEdit(pr) && (d.OwnerID == nil || value != "" || pr.ID() == *d.OwnerID)
	return st, true
}
