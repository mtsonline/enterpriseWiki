package core_properties

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/webhook"
)

// Value is a stored value as shown.
type Value struct {
	Key   string          `json:"key"`
	Type  string          `json:"type"`
	DefID *int64          `json:"def_id"`
	Label string          `json:"label"` // free properties: their name
	Value json.RawMessage `json:"value"`
}

// Input is the field "core.properties" of an editor or PUT /elements/{id}:
// the values to set (null removes one) and, for new free properties, their
// type and name. Keys that are not sent stay as they are (also those the
// caller cannot see).
type Input struct {
	Values map[string]json.RawMessage `json:"values"`
	Free   map[string]FreeMeta        `json:"free"`
}

// FreeMeta describes a new free property.
type FreeMeta struct {
	Type  string `json:"type"`
	Label string `json:"label"`
}

// change is a checked change, stored by Store.
type change struct {
	Set []setValue `json:"set"`
	Del []string   `json:"del"`
	// definitions computed on store (numbering, formulas) and defaults of a new element
	Auto []int64 `json:"auto"`
	New  bool    `json:"new"`
	// Block: the values of this block of the content ("" for the page)
	Block string `json:"block,omitempty"`
	// Status: a status is set or removed; the watchers of the page are told
	// (decision of the project owner of 13.12.2026)
	Status bool `json:"-"`
}

// keys returns the changed properties.
func (c *change) keys() []string {
	out := []string{}
	for _, v := range c.Set {
		out = append(out, v.Key)
	}
	return append(out, c.Del...)
}

type setValue struct {
	Key   string          `json:"key"`
	Type  string          `json:"type"`
	DefID *int64          `json:"def_id"`
	Label string          `json:"label"`
	Raw   json.RawMessage `json:"raw"`
}

// load returns the stored values of elements.
func (p *Plugin) load(ctx context.Context, q db.Querier, ids []int64) (map[int64][]Value, error) {
	rows, err := q.Query(ctx, `SELECT element_id, key, type, def_id, label, raw FROM plugin_prop_values WHERE element_id = ANY($1) AND block = '' ORDER BY element_id, position, key`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]Value{}
	for rows.Next() {
		var id int64
		var v Value
		if err := rows.Scan(&id, &v.Key, &v.Type, &v.DefID, &v.Label, &v.Value); err != nil {
			return nil, err
		}
		out[id] = append(out[id], v)
	}
	return out, rows.Err()
}

// field is the ElementField of the editors.
type field struct{ p *Plugin }

func (field) ID() string { return "core.properties" }

// Always: defaults and computed properties also apply to elements created
// without the field (API, other plugins).
func (field) Always() bool { return true }

func (f field) Check(ctx context.Context, svc *content.Service, elementID, categoryID int64, typ string, raw json.RawMessage) (json.RawMessage, error) {
	ch, err := f.p.checkInput(ctx, svc, elementID, categoryID, typ, raw)
	if err != nil || ch == nil {
		return nil, err
	}
	return json.Marshal(ch)
}

// ReadValues gives the properties of an element with a value that the
// reader (ctx) may see, as the page shows them (content.ElementFieldReader;
// values only editors see stay out).
func (f field) ReadValues(ctx context.Context, elementID, categoryID int64, typ, lang string) (map[string]json.RawMessage, error) {
	items, err := f.p.visible(ctx, elementID, categoryID, typ, lang, false)
	if err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	for _, it := range items {
		if len(it.Value) > 0 && string(it.Value) != "null" {
			out[it.Key] = it.Value
		}
	}
	return out, nil
}

func (f field) Store(ctx context.Context, tx pgx.Tx, elementID int64, raw json.RawMessage) error {
	var ch change
	if err := json.Unmarshal(raw, &ch); err != nil {
		return err
	}
	return f.p.store(ctx, tx, elementID, &ch)
}

// checkInput validates an Input (raw nil: nothing sent) with the rights of the caller.
func (p *Plugin) checkInput(ctx context.Context, svc *content.Service, elementID, categoryID int64, typ string, raw json.RawMessage) (*change, error) {
	var in Input
	sent := len(raw) > 0 && string(raw) != "null"
	if sent {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return nil, apperr.BadRequest("properties: %v", err)
		}
	}
	defs, err := p.defsFor(ctx, p.host.DB, categoryID, typ)
	if err != nil {
		return nil, err
	}
	pr := identity.From(ctx)
	ch := &change{New: elementID == 0}
	var groupRefs []int64 // values of the type group (checked below)
	existing := map[string]Value{}
	if elementID != 0 {
		m, err := p.load(ctx, p.host.DB, []int64{elementID})
		if err != nil {
			return nil, err
		}
		for _, v := range m[elementID] {
			existing[v.Key] = v
		}
	}
	free, err := p.freeSetting(ctx, p.host.DB, categoryID)
	if err != nil {
		return nil, err
	}
	canFree := func() bool {
		if elementID != 0 {
			return p.host.CanElement(ctx, elementID, categoryID, "core.properties.free")
		}
		return p.host.Can(ctx, categoryID, "core.properties.free")
	}
	mayFree := free && canFree()
	keys := make([]string, 0, len(in.Values))
	for k := range in.Values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if len(keys) > MaxProps {
		return nil, apperr.BadRequest("at most %d properties", MaxProps)
	}
	if err := p.withPersonal(ctx, p.host.DB, defs, keys); err != nil {
		return nil, err
	}
	for _, k := range keys {
		v := in.Values[k]
		if !keyRe.MatchString(k) {
			return nil, apperr.BadRequest("invalid property key %q", k)
		}
		if slices.Contains(Builtins, k) {
			return nil, apperr.BadRequest("%q is a built-in property (saved with the element)", k)
		}
		remove := len(v) == 0 || string(v) == "null"
		if d, ok := defs[k]; ok {
			if !d.canEdit(pr) {
				return nil, apperr.Forbidden("you may not change the property %q", d.Label("en"))
			}
			// a personal status is placed on a page by its owner only;
			// once there, whoever may edit the page changes it
			if _, had := existing[k]; d.OwnerID != nil && !had && !remove && pr.ID() != *d.OwnerID {
				return nil, apperr.Forbidden("only its owner places the personal property %q", d.Label("en"))
			}
			t, _ := TypeByID(d.Type)
			if t.Computed {
				if !remove {
					return nil, apperr.BadRequest("%s is computed", d.Label("en"))
				}
				continue
			}
			tv, err := p.checkValue(ctx, d.Label("en"), t, d.Options, v)
			if err != nil {
				return nil, err
			}
			if err := guardValue(ctx, k, elementID, categoryID, existing, tv); err != nil {
				return nil, err
			}
			if tv == nil {
				if d.Required {
					return nil, apperr.BadRequest("%s is required", d.Label("en"))
				}
				if _, had := existing[k]; had {
					ch.Del = append(ch.Del, k)
					ch.Status = ch.Status || d.Type == "status"
				}
				continue
			}
			if old, had := existing[k]; d.Type == "status" && (!had || !jsonEqual(old.Value, tv.Raw)) {
				ch.Status = true
			}
			if d.Type == "group" {
				groupRefs = append(groupRefs, tv.Refs...)
			}
			sv := setValue{Key: k, Type: d.Type, DefID: &d.ID, Raw: tv.Raw}
			if d.OwnerID != nil {
				sv.Label = d.Label("en") // kept if the owner's account goes
			}
			ch.Set = append(ch.Set, sv)
			continue
		}
		// a free property. A new one never takes the key of a personal
		// status; one that was a personal status (its definition or its
		// owner went) stays changeable and removable.
		old, had := existing[k]
		if personalKeyRe.MatchString(k) && !had {
			return nil, apperr.BadRequest("unknown personal property %q", k)
		}
		if remove {
			if had {
				if old.DefID == nil && !canFree() {
					return nil, apperr.Forbidden("you may not change free properties here")
				}
				if err := guardValue(ctx, k, elementID, categoryID, existing, nil); err != nil {
					return nil, err
				}
				ch.Del = append(ch.Del, k)
				ch.Status = ch.Status || old.Type == "status"
			}
			continue
		}
		if !mayFree {
			return nil, apperr.Forbidden("only defined properties can be used here; %q is not defined", k)
		}
		meta := in.Free[k]
		tname, label := meta.Type, strings.TrimSpace(meta.Label)
		if had {
			if tname == "" {
				tname = old.Type
			}
			if label == "" {
				label = old.Label
			}
		}
		t, ok := TypeByID(tname)
		if !ok || t.Computed || (!had && !p.typeExists(tname)) {
			return nil, apperr.BadRequest("%s: choose a type", k)
		}
		if label == "" {
			label = k
		}
		if utf8.RuneCountInString(label) > MaxLabelLen || strings.ContainsAny(label, "\r\n\x00") {
			return nil, apperr.BadRequest("%s: name too long", k)
		}
		tv, err := p.checkValue(ctx, label, t, Options{Multiple: true}, v)
		if err != nil {
			return nil, err
		}
		if err := guardValue(ctx, k, elementID, categoryID, existing, tv); err != nil {
			return nil, err
		}
		if tv == nil {
			if had {
				ch.Del = append(ch.Del, k)
			}
			continue
		}
		if tname == "group" {
			groupRefs = append(groupRefs, tv.Refs...)
		}
		if tname == "status" && (!had || !jsonEqual(old.Value, tv.Raw)) {
			ch.Status = true
		}
		ch.Set = append(ch.Set, setValue{Key: k, Type: tname, Label: label, Raw: tv.Raw})
	}
	// values set by content policies of extensions win over what the
	// person entered
	if pp := content.PolicyPropertiesFrom(ctx); pp != nil {
		groupRefs = p.applyPolicySets(ctx, pp, categoryID, defs, existing, in.Values, ch, groupRefs)
	}
	// a group of a category: only as a value of a page where it applies
	if svc != nil {
		if _, err := svc.SiteGroupsAt(ctx, categoryID, groupRefs); err != nil {
			return nil, err
		}
	}
	for k := range in.Free {
		if _, ok := in.Values[k]; !ok {
			return nil, apperr.BadRequest("free property %q without value", k)
		}
	}
	setKeys := map[string]bool{}
	for _, s := range ch.Set {
		setKeys[s.Key] = true
	}
	for _, d := range sortedDefs(defs, "en") {
		t, _ := TypeByID(d.Type)
		switch {
		case t.Computed:
			ch.Auto = append(ch.Auto, d.ID)
		case setKeys[d.Key]:
		case ch.New && len(d.Default) > 0:
			ch.Set = append(ch.Set, setValue{Key: d.Key, Type: d.Type, DefID: &d.ID, Raw: d.Default})
		case sent && d.Required && d.canEdit(pr) && !slices.Contains(ch.Del, d.Key):
			if _, had := existing[d.Key]; !had {
				return nil, apperr.BadRequest("%s is required", d.Label("en"))
			}
		}
	}
	if len(existing)+len(ch.Set) > MaxProps*2 {
		return nil, apperr.BadRequest("too many properties")
	}
	if len(ch.Set) == 0 && len(ch.Del) == 0 && len(ch.Auto) == 0 {
		return nil, nil
	}
	return ch, nil
}

// store writes a checked change (in the transaction of the element).
func (p *Plugin) store(ctx context.Context, tx pgx.Tx, elementID int64, ch *change) error {
	uid := identity.From(ctx).ID()
	var by *int64
	if uid != 0 {
		by = &uid
	}
	for _, k := range ch.Del {
		tag, err := tx.Exec(ctx, `DELETE FROM plugin_prop_values WHERE element_id=$1 AND key=$2 AND block=$3`, elementID, k, ch.Block)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO plugin_prop_history(element_id, key, block, raw, changed_by) VALUES ($1,$2,$3,NULL,$4)`, elementID, k, ch.Block, by); err != nil {
				return err
			}
		}
	}
	for i, s := range ch.Set {
		if err := p.put(ctx, tx, elementID, ch.Block, s, i, by); err != nil {
			return err
		}
	}
	if len(ch.Auto) > 0 {
		if err := p.compute(ctx, tx, elementID, ch.Auto, by); err != nil {
			return err
		}
	}
	return nil
}

// put writes one value of the page or of a block (typed columns from its
// type) and its history.
func (p *Plugin) put(ctx context.Context, tx pgx.Tx, elementID int64, block string, s setValue, pos int, by *int64) error {
	t, _ := TypeByID(s.Type)
	var tv *Typed
	switch {
	case t.Computed:
		tv = computedTyped(t, s.Raw)
	case t.Group == GroupPlugin:
		var err error
		if tv, err = keptPluginValue(s.Key, s.Raw); err != nil {
			return apperr.BadRequest("%s: invalid stored value", s.Key)
		}
	default:
		var err error
		if tv, err = CheckValue(s.Key, t, Options{Multiple: true}, s.Raw); err != nil || tv == nil {
			return apperr.BadRequest("%s: invalid stored value", s.Key)
		}
	}
	var same bool
	_ = tx.QueryRow(ctx, `SELECT raw = $3::jsonb FROM plugin_prop_values WHERE element_id=$1 AND key=$2 AND block=$4`, elementID, s.Key, []byte(tv.Raw), block).Scan(&same)
	if _, err := tx.Exec(ctx, `INSERT INTO plugin_prop_values(element_id, key, type, def_id, label, position, raw, txt, num, ts, ts_end, arr, refs, updated_by, block)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT (element_id, key, block) DO UPDATE SET type=EXCLUDED.type, def_id=EXCLUDED.def_id, label=EXCLUDED.label, raw=EXCLUDED.raw, txt=EXCLUDED.txt,
			num=EXCLUDED.num, ts=EXCLUDED.ts, ts_end=EXCLUDED.ts_end, arr=EXCLUDED.arr, refs=EXCLUDED.refs,
			updated_at = CASE WHEN plugin_prop_values.raw = EXCLUDED.raw THEN plugin_prop_values.updated_at ELSE now() END,
			updated_by = CASE WHEN plugin_prop_values.raw = EXCLUDED.raw THEN plugin_prop_values.updated_by ELSE EXCLUDED.updated_by END`,
		elementID, s.Key, s.Type, s.DefID, s.Label, pos, []byte(tv.Raw), tv.Txt, tv.Num, tv.TS, tv.TSEnd, tv.Arr, tv.Refs, by, block); err != nil {
		return err
	}
	if !same {
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_prop_history(element_id, key, block, raw, changed_by) VALUES ($1,$2,$3,$4,$5)`, elementID, s.Key, block, []byte(tv.Raw), by); err != nil {
			return err
		}
	}
	return nil
}

func computedTyped(t TypeDef, raw json.RawMessage) *Typed {
	tv := &Typed{Raw: raw}
	if t.ID == "autonumber" {
		var s string
		_ = json.Unmarshal(raw, &s)
		tv.Txt = &s
		digits := strings.TrimLeftFunc(s, func(r rune) bool { return r < '0' || r > '9' })
		if n, err := strconv.ParseFloat(digits, 64); err == nil {
			tv.Num = &n
		}
	} else {
		var f float64
		_ = json.Unmarshal(raw, &f)
		tv.Num = &f
	}
	return tv
}

// compute sets automatic numbers (once) and formulas of an element.
func (p *Plugin) compute(ctx context.Context, tx pgx.Tx, elementID int64, defIDs []int64, by *int64) error {
	rows, err := tx.Query(ctx, `SELECT `+defCols+` FROM plugin_prop_defs d WHERE d.id = ANY($1)`, defIDs)
	if err != nil {
		return err
	}
	defs, err := pgx.CollectRows(rows, scanDef)
	if err != nil {
		return err
	}
	var nums map[string]float64
	for _, d := range defs {
		switch d.Type {
		case "autonumber":
			var has bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_prop_values WHERE element_id=$1 AND key=$2 AND block = '')`, elementID, d.Key).Scan(&has); err != nil {
				return err
			}
			if has {
				continue
			}
			var n int64
			if err := tx.QueryRow(ctx, `INSERT INTO plugin_prop_seq(def_id, next) VALUES ($1, 2) ON CONFLICT (def_id) DO UPDATE SET next = plugin_prop_seq.next + 1
				RETURNING next - 1`, d.ID).Scan(&n); err != nil {
				return err
			}
			s := strconv.FormatInt(n, 10)
			for len(s) < d.Options.Digits {
				s = "0" + s
			}
			id := d.ID
			if err := p.put(ctx, tx, elementID, "", setValue{Key: d.Key, Type: d.Type, DefID: &id, Raw: mustJSON(d.Options.Prefix + s)}, 1000, by); err != nil {
				return err
			}
		case "formula":
			if nums == nil {
				if nums, err = numbers(ctx, tx, elementID); err != nil {
					return err
				}
			}
			f, err := p.formula(d.Options.Formula)
			if err != nil {
				continue
			}
			x, err := f.Eval(nums)
			id := d.ID
			if err != nil {
				if _, err := tx.Exec(ctx, `DELETE FROM plugin_prop_values WHERE element_id=$1 AND key=$2 AND block = ''`, elementID, d.Key); err != nil {
					return err
				}
				continue
			}
			if d.Options.Decimals != nil {
				pw := math.Pow(10, float64(*d.Options.Decimals))
				x = math.Round(x*pw) / pw
			}
			if err := p.put(ctx, tx, elementID, "", setValue{Key: d.Key, Type: d.Type, DefID: &id, Raw: mustJSON(x)}, 1000, by); err != nil {
				return err
			}
			nums[d.Key] = x
		}
	}
	return nil
}

// numbers are the values of an element for formulas: numbers, dates as
// days since 1970-01-01, yes/no as 1/0.
func numbers(ctx context.Context, q db.Querier, elementID int64) (map[string]float64, error) {
	rows, err := q.Query(ctx, `SELECT key, num, ts FROM plugin_prop_values WHERE element_id=$1 AND block = ''`, elementID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var k string
		var n *float64
		var ts *time.Time
		if err := rows.Scan(&k, &n, &ts); err != nil {
			return nil, err
		}
		switch {
		case n != nil:
			out[k] = *n
		case ts != nil:
			out[k] = math.Floor(float64(ts.Unix()) / 86400)
		}
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- shown values

// Shown is a property as shown for an element.
type Shown struct {
	Key   string          `json:"key"`
	Label string          `json:"label"`
	Type  string          `json:"type"`
	DefID *int64          `json:"def_id"`
	Value json.RawMessage `json:"value"`
	// HTML: a formatted text rendered for the reader (cleaned as a page)
	HTML       string   `json:"html,omitempty"`
	Options    *Options `json:"options,omitempty"`
	Group      string   `json:"group,omitempty"`
	Help       string   `json:"help,omitempty"`
	Required   bool     `json:"required,omitempty"`
	ShowOnPage bool     `json:"show_on_page"`
	CanEdit    bool     `json:"can_edit"`
}

// Ref is the name of a referenced user, group, element or category.
type Ref struct {
	Name string `json:"name"`
	Link string `json:"link,omitempty"`
}

// visible returns the properties of an element the caller may see (with
// the definitions without a value, for editors).
func (p *Plugin) visible(ctx context.Context, elementID, categoryID int64, typ, lang string, canEditElement bool) ([]Shown, error) {
	defs, err := p.defsFor(ctx, p.host.DB, categoryID, typ)
	if err != nil {
		return nil, err
	}
	vals, err := p.load(ctx, p.host.DB, []int64{elementID})
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(vals[elementID]))
	for _, v := range vals[elementID] {
		keys = append(keys, v.Key)
	}
	// personal statuses placed on the page: shown to all with name and colour
	if err := p.withPersonal(ctx, p.host.DB, defs, keys); err != nil {
		return nil, err
	}
	pr := identity.From(ctx)
	out := []Shown{}
	seen := map[string]bool{}
	for _, d := range sortedDefs(defs, lang) {
		if !d.canView(pr) {
			continue
		}
		seen[d.Key] = true
		o := d.Options
		s := Shown{Key: d.Key, Label: d.Label(lang), Type: d.Type, DefID: &d.ID, Options: &o, Group: d.Group, Help: pick(d.Help, lang),
			Required: d.Required, ShowOnPage: d.ShowOnPage, CanEdit: canEditElement && d.canEdit(pr)}
		for _, v := range vals[elementID] {
			if v.Key == d.Key {
				s.Value = v.Value
			}
		}
		out = append(out, s)
	}
	for _, v := range vals[elementID] {
		if seen[v.Key] {
			continue
		}
		if v.DefID != nil {
			continue // a definition that does not apply any more or is hidden
		}
		out = append(out, Shown{Key: v.Key, Label: v.Label, Type: v.Type, Value: v.Value, ShowOnPage: true, CanEdit: canEditElement})
	}
	// formatted texts: rendered for this reader (blocks with their rights)
	rc := content.RenderContext{ElementID: elementID, CategoryID: categoryID, Lang: lang, Principal: pr, Service: p.host.Content}
	for i := range out {
		var md string
		if out[i].Type == "richtext" && json.Unmarshal(out[i].Value, &md) == nil {
			out[i].HTML = p.richHTML(ctx, rc, md)
		}
	}
	return out, nil
}

// refs returns the names of referenced users, groups, elements and
// categories; elements and categories only if the caller may see them.
func (p *Plugin) refs(ctx context.Context, list []Shown, lang string) (map[string]Ref, error) {
	ids := map[string][]int64{}
	for _, s := range list {
		switch s.Type {
		case "user", "group", "element", "category":
			if x, ok := asIDs(s.Value); ok {
				ids[s.Type] = append(ids[s.Type], x...)
			}
		}
	}
	return p.refNames(ctx, ids, lang)
}

func (p *Plugin) refNames(ctx context.Context, ids map[string][]int64, lang string) (map[string]Ref, error) {
	out := map[string]Ref{}
	pr := identity.From(ctx)
	q := func(kind, sql string, list []int64, link func(int64) string) error {
		if len(list) == 0 {
			return nil
		}
		rows, err := p.host.DB.Query(ctx, sql, list)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				return err
			}
			r := Ref{Name: name}
			if link != nil {
				r.Link = link(id)
			}
			out[kind+":"+strconv.FormatInt(id, 10)] = r
		}
		return rows.Err()
	}
	// names of people only for signed-in readers; the link to the person
	// page only for who may open the person (core.people.view and the
	// rules for finding people)
	if pr != nil && pr.UserID != 0 {
		refs, err := p.host.Content.PeopleRefs(ctx, ids["user"])
		if err != nil {
			return nil, err
		}
		for id, r := range refs {
			x := Ref{Name: r.Name}
			if r.ID != nil {
				x.Link = "/app/people/" + strconv.FormatInt(*r.ID, 10)
			}
			out["user:"+strconv.FormatInt(id, 10)] = x
		}
		if err := q("group", `SELECT id, name FROM groups WHERE id = ANY($1)`, ids["group"], nil); err != nil {
			return nil, err
		}
	}
	if len(ids["element"]) > 0 {
		// acl: checked below (ElementFilter)
		rows, err := p.host.DB.Query(ctx, `SELECT e.id, e.category_id, COALESCE(e.titles->>$2, e.titles->>e.original_lang, '') FROM elements e
			JOIN categories c ON c.id = e.category_id WHERE e.id = ANY($1) AND e.deleted_at IS NULL AND c.deleted_at IS NULL`, ids["element"], lang)
		if err != nil {
			return nil, err
		}
		type el struct {
			id, cat int64
			title   string
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (el, error) {
			var x el
			return x, r.Scan(&x.id, &x.cat, &x.title)
		})
		if err != nil {
			return nil, err
		}
		f, err := p.host.ACL.ElementFilter(ctx, pr, acl.View)
		if err != nil {
			return nil, err
		}
		for _, x := range list {
			if f.Allows(x.id, x.cat) {
				out["element:"+strconv.FormatInt(x.id, 10)] = Ref{Name: x.title, Link: "/e/" + strconv.FormatInt(x.id, 10)}
			}
		}
	}
	if len(ids["category"]) > 0 {
		ok, err := p.host.ACL.Filter(ctx, pr, ids["category"], acl.View)
		if err != nil {
			return nil, err
		}
		if err := q("category", `SELECT id, COALESCE(titles->>'`+safeLang(lang)+`', titles->>'en', '') FROM categories WHERE id = ANY($1) AND deleted_at IS NULL`, ok,
			func(id int64) string { return "/c/" + strconv.FormatInt(id, 10) }); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// safeLang returns lang if it is a plain language code (it is put into SQL as a literal key).
func safeLang(lang string) string {
	if langRe.MatchString(lang) && !strings.ContainsAny(lang, "'\\") {
		return lang
	}
	return "en"
}

func (p *Plugin) routesValues() {
	host := p.host
	// GET /elements/{id}?lang= – the properties of an element (and
	// definitions without value), names of references, whether the caller
	// may change them and add free properties
	// action: core.properties.get
	host.Handle("GET", "/elements/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		lang := r.URL.Query().Get("lang")
		cat, err := host.Content.ElementCategory(ctx, id, acl.View)
		if err != nil {
			return nil, err
		}
		var typ string
		// acl: checked above (ElementCategory)
		if err := host.DB.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, id).Scan(&typ); err != nil {
			return nil, err
		}
		// as in the editor: also through the instance the element belongs to
		_, editErr := host.Content.ElementAccess(ctx, id, acl.Edit)
		canEdit := editErr == nil
		items, err := p.visible(ctx, id, cat, typ, lang, canEdit)
		if err != nil {
			return nil, err
		}
		names, err := p.refs(ctx, items, lang)
		if err != nil {
			return nil, err
		}
		free, err := p.freeSetting(ctx, host.DB, cat)
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": items, "refs": names, "can_edit": canEdit,
			"can_add_free": canEdit && free && host.CanElement(ctx, id, cat, "core.properties.free"), "category_id": cat}, nil
	})
	// GET /new?category=ID&type=T&lang= – the definitions for a new element
	// action: core.properties.new
	host.Handle("GET", "/new", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		cat, _ := strconv.ParseInt(r.URL.Query().Get("category"), 10, 64)
		typ := r.URL.Query().Get("type")
		lang := r.URL.Query().Get("lang")
		if err := host.Content.Require(ctx, cat, acl.Create); err != nil {
			return nil, err
		}
		defs, err := p.defsFor(ctx, host.DB, cat, typ)
		if err != nil {
			return nil, err
		}
		pr := identity.From(ctx)
		items := []Shown{}
		for _, d := range sortedDefs(defs, lang) {
			if !d.canView(pr) {
				continue
			}
			o := d.Options
			items = append(items, Shown{Key: d.Key, Label: d.Label(lang), Type: d.Type, DefID: &d.ID, Options: &o, Group: d.Group, Help: pick(d.Help, lang),
				Required: d.Required, ShowOnPage: d.ShowOnPage, CanEdit: d.canEdit(pr), Value: d.Default})
		}
		names, err := p.refs(ctx, items, lang)
		if err != nil {
			return nil, err
		}
		free, err := p.freeSetting(ctx, host.DB, cat)
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": items, "refs": names, "can_edit": true, "can_add_free": free && host.Can(ctx, cat, "core.properties.free"), "category_id": cat}, nil
	})
	// PUT /elements/{id} – change properties without a new version of the
	// element (Input: values, free)
	// action: core.properties.set
	host.Handle("PUT", "/elements/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		// the same rights as saving the element in the editor (also those
		// of the instance it was created through, e.g. a task list)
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
		set, err := p.apply(ctx, id, cat, typ, raw)
		if err != nil {
			return nil, err
		}
		lang := r.URL.Query().Get("lang")
		items, err := p.visible(ctx, id, cat, typ, lang, true)
		if err != nil {
			return nil, err
		}
		names, err := p.refs(ctx, items, lang)
		if err != nil {
			return nil, err
		}
		// what content policies set over the person's values (shown to them)
		return map[string]any{"items": items, "refs": names, "can_edit": true, "policy_properties": set}, nil
	})
	// GET /refs?user=1,2&group=…&element=…&category=… – names for pickers
	// action: core.properties.refs
	host.Handle("GET", "/refs", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ids := map[string][]int64{}
		n := 0
		for _, kind := range []string{"user", "group", "element", "category"} {
			for _, s := range strings.Split(r.URL.Query().Get(kind), ",") {
				if id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && id > 0 {
					ids[kind] = append(ids[kind], id)
					n++
				}
			}
		}
		if n > 500 {
			return nil, apperr.BadRequest("too many ids")
		}
		return p.refNames(r.Context(), ids, r.URL.Query().Get("lang"))
	})
	// GET /history/{id} – changes of the visible properties of an element
	// action: core.properties.history
	host.Handle("GET", "/history/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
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
		hidden, err := p.hiddenKeys(ctx, cat, typ)
		if err != nil {
			return nil, err
		}
		rows, err := host.DB.Query(ctx, `SELECT h.key, h.block, h.reason, h.raw, h.changed_at, COALESCE(u.display_name, '') FROM plugin_prop_history h
			LEFT JOIN users u ON u.id = h.changed_by WHERE h.element_id=$1 AND NOT (h.key = ANY($2)) ORDER BY h.changed_at DESC, h.id DESC LIMIT 200`, id, hidden)
		if err != nil {
			return nil, err
		}
		// the page and its blocks share one history (block "" is the page)
		type change struct {
			Key    string          `json:"key"`
			Block  string          `json:"block,omitempty"`
			Reason string          `json:"reason,omitempty"`
			Value  json.RawMessage `json:"value"`
			At     time.Time       `json:"at"`
			By     string          `json:"by"`
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[change])
	})
}

// hiddenKeys are the keys of definitions the caller may not see there.
func (p *Plugin) hiddenKeys(ctx context.Context, categoryID int64, typ string) ([]string, error) {
	defs, err := p.defsFor(ctx, p.host.DB, categoryID, typ)
	if err != nil {
		return nil, err
	}
	pr := identity.From(ctx)
	out := []string{}
	for _, d := range defs {
		if !d.canView(pr) {
			out = append(out, d.Key)
		}
	}
	return out, nil
}

// apply checks the values raw ({"values": {…}}) of element id as in the
// editor (types, guards, who may change a property) and stores them with
// their audit entry and webhooks in one transaction. The caller checked
// the right to change the element.
func (p *Plugin) apply(ctx context.Context, id, cat int64, typ string, raw json.RawMessage) (*content.PolicyProperties, error) {
	return p.applyWith(ctx, id, cat, typ, raw, nil)
}

// applyWith is apply with inTx run in the same transaction (a hidden
// value that becomes visible leaves plugin_prop_hidden there).
func (p *Plugin) applyWith(ctx context.Context, id, cat int64, typ string, raw json.RawMessage, inTx func(tx pgx.Tx) error) (*content.PolicyProperties, error) {
	host := p.host
	// content policies that set properties keep their values here too
	// (else a classification could be changed back past them)
	ctx, note, err := host.Content.PolicyPropertiesFor(ctx, id, raw)
	if err != nil {
		return nil, err
	}
	ch, err := p.checkInput(ctx, host.Content, id, cat, typ, raw)
	if err != nil || ch == nil {
		return note.Properties(), err
	}
	before, _ := p.load(ctx, host.DB, []int64{id})
	var after func()
	err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
		// acl: internal – row lock after the check
		if _, err := tx.Exec(ctx, `SELECT 1 FROM elements WHERE id=$1 FOR UPDATE`, id); err != nil {
			return err
		}
		if err := p.store(ctx, tx, id, ch); err != nil {
			return err
		}
		if host.Webhooks != nil { // with the change: webhooks and workflows ("status becomes …")
			host.Webhooks.EmitTx(ctx, tx, webhook.Event{Name: "element.properties", CategoryID: cat,
				Object: webhook.Object{Type: "element", ID: id, URL: fmt.Sprintf("/e/%d", id)}, Data: map[string]any{"keys": ch.keys()}})
		}
		if err := audit.Log(ctx, tx, "element.properties", "element", id, map[string]any{"properties": before[id]}, ch); err != nil {
			return err
		}
		if err := note.Log(ctx, tx, "element", id); err != nil {
			return err
		}
		if inTx != nil {
			if err := inTx(tx); err != nil {
				return err
			}
		}
		// a switched status reaches the watchers of the page (as a change
		// of the page, in this transaction; their own watch settings apply)
		if ch.Status {
			var err error
			after, err = host.Content.TouchTx(ctx, tx, id)
			return err
		}
		return nil
	})
	if err == nil && after != nil {
		after() // announced only once the change is committed
	}
	return note.Properties(), err
}

// SetValues changes properties of an element for a plugin that checked
// the caller's right to do so itself (e.g. the status of a task changed
// by the person it is assigned to, core.tasks): the values are checked as
// in the editor and stored with audit entry and webhooks in one
// transaction. The caller must be allowed to view the element.
func SetValues(ctx context.Context, elementID int64, values map[string]json.RawMessage) error {
	p := instances.Get(ctx)
	if p == nil {
		return apperr.NotFound("plugin core.properties")
	}
	cat, err := p.host.Content.ElementAccess(ctx, elementID, acl.View)
	if err != nil {
		return err
	}
	var typ string
	// acl: checked above (ElementAccess)
	if err := p.host.DB.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, elementID).Scan(&typ); err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{"values": values})
	if err != nil {
		return err
	}
	_, err = p.apply(ctx, elementID, cat, typ, raw)
	return err
}

func readBody(r *http.Request) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := h.Decode(r, &raw); err != nil {
		var ae *apperr.Error
		if errors.As(err, &ae) {
			return nil, err
		}
		return nil, apperr.BadRequest("invalid JSON")
	}
	return raw, nil
}

// applyPolicySets applies the values content policies set (the
// administration let each plugin set these properties): over what the
// person entered and without the person's rights on the property. A
// property that is not defined for the page is defined in the category of
// the page when the administration lets the policy do so (create), else it
// is skipped and noted, as one that is personal, computed, or gets a value
// that does not fit its type; nothing else stops the save. Each change is
// noted with the value before (the entered or stored one) for the person
// and the audit log.
func (p *Plugin) applyPolicySets(ctx context.Context, pp *content.PolicyProperties, categoryID int64, defs map[string]*Def, existing map[string]Value,
	entered map[string]json.RawMessage, ch *change, groupRefs []int64) []int64 {
	lang := "en"
	if pr := identity.From(ctx); pr != nil && pr.Language != "" {
		lang = pr.Language
	}
	skip := func(s content.PolicySet, reason string) {
		pp.Skipped = append(pp.Skipped, content.PolicyPropertySkip{Key: s.Key, Reason: reason, Plugin: s.Plugin, Policy: s.Policy})
	}
	for _, s := range pp.Sets {
		d, ok := defs[s.Key]
		if !ok && s.Create {
			nd, err := p.definePolicyProperty(ctx, categoryID, s)
			if err != nil {
				p.host.Log.Warn("a property of a content policy was not defined", "plugin", s.Plugin, "policy", s.Policy, "key", s.Key, "err", err)
			} else {
				d, ok = nd, true
				defs[s.Key] = nd
			}
		}
		if !ok || d.OwnerID != nil {
			skip(s, "missing")
			continue
		}
		t, _ := TypeByID(d.Type)
		if t.Computed {
			skip(s, "computed")
			continue
		}
		tv, err := p.checkValue(ctx, d.Label("en"), t, d.Options, s.Value)
		if err != nil || tv == nil {
			skip(s, "invalid")
			continue
		}
		old := json.RawMessage("null")
		if v, ok := entered[s.Key]; ok && len(v) > 0 {
			old = v
		} else if v, ok := existing[s.Key]; ok {
			old = v.Value
		}
		ch.Set = slices.DeleteFunc(ch.Set, func(v setValue) bool { return v.Key == s.Key })
		ch.Del = slices.DeleteFunc(ch.Del, func(k string) bool { return k == s.Key })
		ch.Set = append(ch.Set, setValue{Key: s.Key, Type: d.Type, DefID: &d.ID, Raw: tv.Raw})
		if prev, had := existing[s.Key]; d.Type == "status" && (!had || !jsonEqual(prev.Value, tv.Raw)) {
			ch.Status = true
		}
		if d.Type == "group" {
			groupRefs = append(groupRefs, tv.Refs...)
		}
		if !jsonEqual(old, tv.Raw) {
			pp.Changed = append(pp.Changed, content.PolicyPropertyChange{Key: s.Key, Label: d.Label(lang), Old: old, New: tv.Raw,
				Plugin: s.Plugin, PluginNames: s.PluginNames, Policy: s.Policy, Labels: s.Labels})
		}
	}
	return groupRefs
}

// PolicyPropertyValues are the values of the properties of a page after a
// save, for the content policies: the stored ones with what the save
// sends (content.PolicyPropertyReader).
func (f field) PolicyPropertyValues(ctx context.Context, elementID int64, sent json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	if elementID != 0 {
		m, err := f.p.load(ctx, f.p.host.DB, []int64{elementID})
		if err != nil {
			return nil, err
		}
		for _, v := range m[elementID] {
			out[v.Key] = v.Value
		}
	}
	if len(sent) > 0 && string(sent) != "null" {
		var in Input
		if err := json.Unmarshal(sent, &in); err != nil {
			return out, nil // the field refuses it when it is checked
		}
		for k, v := range in.Values {
			if len(v) == 0 || string(v) == "null" {
				delete(out, k)
			} else {
				out[k] = v
			}
		}
	}
	return out, nil
}

// definePolicyProperty defines the property a content policy sets in the
// category of the page (the administration let the policy do so): a text
// with the key as its name, for all element types, not shown on the page;
// the administration can change it afterwards. It is defined in the name
// of the plugin (audit via plugin), not with the rights of the person who
// saves, and before the save, so it stays if the save fails.
func (p *Plugin) definePolicyProperty(ctx context.Context, categoryID int64, s content.PolicySet) (*Def, error) {
	host := p.host
	var n int
	if err := host.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_prop_defs WHERE category_id=$1 AND owner_id IS NULL`, categoryID).Scan(&n); err != nil {
		return nil, err
	}
	if n >= MaxDefs {
		return nil, apperr.BadRequest("at most %d definitions", MaxDefs)
	}
	cat := categoryID
	d := &Def{CategoryID: &cat, Key: s.Key, Labels: map[string]string{"en": s.Key}, Type: "text"}
	if err := p.check(d); err != nil {
		return nil, err
	}
	actx := audit.ThroughPlugin(ctx, s.Plugin)
	opts, _ := json.Marshal(d.Options)
	err := db.Tx(actx, host.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(actx, `INSERT INTO plugin_prop_defs(category_id, key, labels, help, type, options, required, default_value, element_types, grp, position, show_on_page, view_subjects, edit_subjects)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id`,
			d.CategoryID, d.Key, d.Labels, d.Help, d.Type, opts, d.Required, nullJSON(d.Default), d.ElementTypes, d.Group, d.Position, d.ShowOnPage, d.ViewSubjects, d.EditSubjects).Scan(&d.ID); err != nil {
			return err
		}
		if err := p.reassign(actx, tx, d.CategoryID, d.Key, d.Label("en")); err != nil {
			return err
		}
		return audit.Log(actx, tx, "properties.define", "property", d.ID, nil, map[string]any{"def": d, "policy": s.Policy})
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}
