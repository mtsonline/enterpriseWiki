package content

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// Values of SDK plugins on elements (manifest: element_data; plan
// plan-sdk-elementdaten-technik.md). A plugin keeps one value per element
// and key, for the element as a whole: in element_data with the kind
// "<plugin>.<key>", the source = the plugin, lang "" (no language
// version) and idx 1; rev is the version of the value.
//
//   - The kinds come from a provider (SetPluginKinds), read at every use:
//     the kinds of a plugin that is gone or not usable disappear from
//     reports, their values stay like other data of a plugin.
//   - Such a kind is Opaque: reports show only its fields with a column
//     (the manifest marks them with x-ewiki-column), and a search in a
//     report looks only at the label. The other fields are the plugin's.
//   - Reading needs the right to view the element, writing the right to
//     edit it, both as the person of the call; an element the person may
//     not see answers like one that does not exist.
//   - Saving a page replaces only the data of its blocks (sources macro
//     and text), never these values; they go with the element.
//   - A copy of the element, and an export of its space, take the values
//     of portable kinds; an import takes them where the kind is known
//     and the value still matches its schema. An export and an import
//     leave out the fields that name a person or a page by its number
//     (it means something else in another wiki).

// SourceType: values of element_data that an element type of an SDK
// plugin gives when it renders a version (its language); replaced by the
// next save of that language.
const SourceType = "type"

// TypeDataer is implemented by element types whose versions carry values
// of element_data (SDK element types: RenderElementResponse.data); it
// returns them by kind from a stored body.
type TypeDataer interface {
	TypeData(body json.RawMessage) map[string]json.RawMessage
}

// PluginLang is the language of a plugin's value: none.
const PluginLang = ""

// pluginIdx: a plugin keeps one value per element and key.
const pluginIdx = 1

// SetPluginKinds sets the provider of the kinds of SDK plugins with
// element_data: of the usable plugins, or with all of every plugin the
// wiki knows (also one switched off: its values stay, and erasing a
// person must still find them); nil: none.
func (s *Service) SetPluginKinds(f func(all bool) []DataKind) {
	s.data.mu.Lock()
	defer s.data.mu.Unlock()
	s.data.plugin = f
}

// pluginKinds returns the kinds of the usable SDK plugins by kind; the
// caller holds s.data.mu (read).
func (s *Service) pluginKinds() map[string]DataKind { return s.pluginKindsOf(false) }

// pluginKindsOf returns the kinds of SDK plugins by kind, with all those
// of plugins that are not usable; the caller holds s.data.mu (read).
func (s *Service) pluginKindsOf(all bool) map[string]DataKind {
	if s.data.plugin == nil {
		return nil
	}
	out := map[string]DataKind{}
	for _, k := range s.data.plugin(all) {
		k.Opaque = true
		out[k.Kind] = k
	}
	return out
}

// PluginValue is a plugin's value on an element.
type PluginValue struct {
	Value   json.RawMessage
	Version int64
}

// pluginKindOf returns the kind of key of the SDK plugin pluginID.
func (s *Service) pluginKindOf(pluginID, key string) (DataKind, error) {
	s.data.mu.RLock()
	k, ok := s.pluginKinds()[pluginID+"."+key]
	s.data.mu.RUnlock()
	if !ok || k.Plugin != pluginID {
		return DataKind{}, apperr.BadRequest("%q is not a key of element_data of the plugin", key)
	}
	return k, nil
}

// pluginElement loads the element id and checks the right want of the
// caller; without the right to view it answers "not found".
func (s *Service) pluginElement(ctx context.Context, id int64, want acl.Perm) (*Element, error) {
	e, err := s.loadElement(ctx, s.pool, id, false)
	if err != nil {
		return nil, err
	}
	if err := s.requireElement(ctx, e, acl.View); err != nil {
		return nil, apperr.NotFound("element")
	}
	if want != acl.View {
		if err := s.requireElement(ctx, e, want); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// GetPluginValue reads the value of key of the plugin on an element the
// caller may view.
func (s *Service) GetPluginValue(ctx context.Context, pluginID string, elementID int64, key string) (*PluginValue, error) {
	k, err := s.pluginKindOf(pluginID, key)
	if err != nil {
		return nil, err
	}
	if _, err := s.pluginElement(ctx, elementID, acl.View); err != nil {
		return nil, err
	}
	var v PluginValue
	// acl: checked (pluginElement)
	err = s.pool.QueryRow(ctx, `SELECT data, rev FROM element_data WHERE element_id = $1 AND lang = $2 AND kind = $3 AND source = $4 AND idx = $5`,
		elementID, PluginLang, k.Kind, pluginID, pluginIdx).Scan(&v.Value, &v.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("value")
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// checkPluginValue checks a value against its kind: the plugin's schema
// first, then the fields (types, the indexed columns). It returns the
// value as kept.
func checkPluginValue(k DataKind, raw []byte) (dataRow, error) {
	var in map[string]any
	if err := json.Unmarshal(raw, &in); err != nil || in == nil {
		return dataRow{}, apperr.BadRequest("the value is a JSON object")
	}
	if k.Validate != nil {
		if err := k.Validate(raw); err != nil {
			return dataRow{}, apperr.BadRequest("the value does not match the schema of the key")
		}
	}
	return checkData(k, in)
}

// PutPluginValue writes the value of key of the plugin on an element the
// caller may edit: base 0 creates it, otherwise base must be the current
// version (409 on a conflict). The audit entry names the key; the
// context names the plugin (audit.ThroughPlugin).
func (s *Service) PutPluginValue(ctx context.Context, pluginID string, elementID int64, key string, raw []byte, base int64) (*PluginValue, error) {
	k, err := s.pluginKindOf(pluginID, key)
	if err != nil {
		return nil, err
	}
	if base < 0 {
		return nil, apperr.BadRequest("base_version is 0 or a version")
	}
	r, err := checkPluginValue(k, raw)
	if err != nil {
		return nil, err
	}
	if _, err := s.pluginElement(ctx, elementID, acl.Edit); err != nil {
		return nil, err
	}
	var version int64
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		args := []any{elementID, PluginLang, k.Kind, pluginID, pluginIdx, r.data, r.state, r.day, r.at, r.person, r.num, r.ref, r.label}
		var err error
		if base == 0 {
			err = tx.QueryRow(ctx, `INSERT INTO element_data(element_id, lang, kind, source, idx, rev, data, state, day, at, person, num, ref, label)
				VALUES ($1,$2,$3,$4,$5,1,$6,$7,$8,$9,$10,$11,$12,$13) ON CONFLICT DO NOTHING RETURNING rev`, args...).Scan(&version)
		} else {
			err = tx.QueryRow(ctx, `UPDATE element_data SET rev = rev + 1, data = $6, state = $7, day = $8, at = $9, person = $10, num = $11, ref = $12, label = $13, updated_at = now()
				WHERE element_id = $1 AND lang = $2 AND kind = $3 AND source = $4 AND idx = $5 AND rev = $14 RETURNING rev`, append(args, base)...).Scan(&version)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Conflict("the value changed meanwhile; read it again")
		}
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, "plugin.element_data.put", "element", elementID, nil, map[string]any{"key": k.Kind, "version": version})
	})
	if err != nil {
		return nil, err
	}
	return &PluginValue{Value: r.data, Version: version}, nil
}

// DeletePluginValue removes the value of key of the plugin from an
// element the caller may edit; a value that is not there is no error.
func (s *Service) DeletePluginValue(ctx context.Context, pluginID string, elementID int64, key string) error {
	k, err := s.pluginKindOf(pluginID, key)
	if err != nil {
		return err
	}
	if _, err := s.pluginElement(ctx, elementID, acl.Edit); err != nil {
		return err
	}
	return db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM element_data WHERE element_id = $1 AND lang = $2 AND kind = $3 AND source = $4 AND idx = $5`,
			elementID, PluginLang, k.Kind, pluginID, pluginIdx)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return audit.Log(ctx, tx, "plugin.element_data.delete", "element", elementID, nil, map[string]any{"key": k.Kind})
	})
}

// portableKinds are the kinds of SDK plugins whose values go with a copy
// or an export, by kind, and their names.
func (s *Service) portableKinds() (map[string]DataKind, []string) {
	s.data.mu.RLock()
	defer s.data.mu.RUnlock()
	out := map[string]DataKind{}
	var names []string
	for _, k := range s.pluginKinds() {
		if k.Portable {
			out[k.Kind] = k
			names = append(names, k.Kind)
		}
	}
	sort.Strings(names)
	return out, names
}

// withoutIDs leaves out the fields of a value that name a person or a
// page by its number: such a number means something else in another
// wiki, so an export does not carry it and an import does not take it.
func withoutIDs(k DataKind, raw []byte) (json.RawMessage, error) {
	var v map[string]json.RawMessage
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	for _, f := range k.Fields {
		if f.Type == DataPerson || f.Type == DataPage {
			delete(v, f.Key)
		}
	}
	return json.Marshal(v)
}

// copyPluginValues copies the values of portable kinds from element from
// to its copy to (each starting again at version 1).
func (s *Service) copyPluginValues(ctx context.Context, tx pgx.Tx, from, to int64) error {
	_, kinds := s.portableKinds()
	if len(kinds) == 0 {
		return nil
	}
	// acl: internal – copy; callers check the element
	_, err := tx.Exec(ctx, `INSERT INTO element_data(element_id, lang, kind, source, idx, rev, data, state, day, at, person, num, ref, label)
		SELECT $2, lang, kind, source, idx, 1, data, state, day, at, person, num, ref, label FROM element_data
		WHERE element_id = $1 AND lang = $3 AND kind = ANY($4) AND idx = $5 AND source NOT IN ('macro', 'text')`, from, to, PluginLang, kinds, pluginIdx)
	return err
}

// exportPluginValues returns the values of portable kinds of the
// elements ids, by element and kind (for the export of a space).
func (s *Service) exportPluginValues(ctx context.Context, ids []int64) (map[int64]map[string]json.RawMessage, error) {
	known, kinds := s.portableKinds()
	if len(kinds) == 0 || len(ids) == 0 {
		return nil, nil
	}
	// acl: internal – export; ExportTree filters the elements
	rows, err := s.pool.Query(ctx, `SELECT element_id, kind, data FROM element_data
		WHERE element_id = ANY($1) AND lang = $2 AND kind = ANY($3) AND idx = $4 AND source NOT IN ('macro', 'text')`,
		ids, PluginLang, kinds, pluginIdx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]map[string]json.RawMessage{}
	for rows.Next() {
		var id int64
		var kind string
		var data json.RawMessage
		if err := rows.Scan(&id, &kind, &data); err != nil {
			return nil, err
		}
		if data, err = withoutIDs(known[kind], data); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]json.RawMessage{}
		}
		out[id][kind] = data
	}
	return out, rows.Err()
}

// importPluginValues writes the values of an imported element: only of
// portable kinds known now, each checked again (a package is not
// trusted); the kinds of the others are returned as skipped.
func (s *Service) importPluginValues(ctx context.Context, id int64, values map[string]json.RawMessage) (skipped []string, err error) {
	if len(values) == 0 {
		return nil, nil
	}
	known, _ := s.portableKinds()
	kinds := make([]string, 0, len(values))
	for kind := range values {
		kinds = append(kinds, kind)
	}
	slices.Sort(kinds)
	batch := &pgx.Batch{}
	for _, kind := range kinds {
		k, ok := known[kind]
		if !ok {
			skipped = append(skipped, kind)
			continue
		}
		raw, err := withoutIDs(k, values[kind])
		if err != nil {
			skipped = append(skipped, kind)
			continue
		}
		r, err := checkPluginValue(k, raw)
		if err != nil {
			skipped = append(skipped, kind)
			continue
		}
		// acl: internal – import; the element was just created by the caller
		batch.Queue(`INSERT INTO element_data(element_id, lang, kind, source, idx, rev, data, state, day, at, person, num, ref, label)
			VALUES ($1,$2,$3,$4,$5,1,$6,$7,$8,$9,$10,$11,$12,$13)`, id, PluginLang, k.Kind, k.Plugin, pluginIdx, r.data, r.state, r.day, r.at, r.person, r.num, r.ref, r.label)
	}
	if batch.Len() == 0 {
		return skipped, nil
	}
	return skipped, s.pool.SendBatch(ctx, batch).Close()
}

// CheckPluginKind checks a kind of an SDK plugin as RegisterDataKind
// checks those of core plugins (the name, the fields, their columns),
// filling in the defaults.
func CheckPluginKind(pluginID string, k *DataKind) error { return checkDataKind(pluginID, k) }

// CheckPluginValue checks a value of the kind of key of the SDK plugin
// pluginID as PutPluginValue does (for a rendering that gives values).
func (s *Service) CheckPluginValue(pluginID, key string, raw []byte) error {
	k, err := s.pluginKindOf(pluginID, key)
	if err != nil {
		return err
	}
	_, err = checkPluginValue(k, raw)
	return err
}

// writeTypeData replaces the values of element_data that the element type
// gives for the version rev in lang (in tx, the transaction of the
// version). A value whose kind is unknown now or that no longer matches is
// left out: the save already checked it (CheckPluginValue).
func (s *Service) writeTypeData(ctx context.Context, tx pgx.Tx, id int64, typ, lang string, rev int, body json.RawMessage) error {
	if _, err := tx.Exec(ctx, `DELETE FROM element_data WHERE element_id = $1 AND lang = $2 AND source = $3`, id, lang, SourceType); err != nil {
		return err
	}
	td, ok := s.Type(typ).(TypeDataer)
	if !ok {
		return nil
	}
	values := td.TypeData(body)
	if len(values) == 0 {
		return nil
	}
	s.data.mu.RLock()
	known := s.pluginKinds()
	s.data.mu.RUnlock()
	kinds := make([]string, 0, len(values))
	for kind := range values {
		kinds = append(kinds, kind)
	}
	slices.Sort(kinds)
	batch := &pgx.Batch{}
	for _, kind := range kinds {
		k, ok := known[kind]
		if !ok {
			continue
		}
		r, err := checkPluginValue(k, values[kind])
		if err != nil {
			continue
		}
		batch.Queue(`INSERT INTO element_data(element_id, lang, kind, source, idx, rev, data, state, day, at, person, num, ref, label)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`, id, lang, k.Kind, SourceType, pluginIdx, rev, r.data, r.state, r.day, r.at, r.person, r.num, r.ref, r.label)
	}
	if batch.Len() == 0 {
		return nil
	}
	return tx.SendBatch(ctx, batch).Close()
}
