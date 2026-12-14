package sdkplugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The plugin's own data about a person (manifest: person_data, plan
// plan-sdk-daten-verbindungen.md, part 1b): the wiki keeps one value per
// plugin, person and key on the site of the call, checked against the
// schema of its key. Because the wiki keeps it, the wiki counts, copies
// and erases it with the person (kind core.plugin_data); the plugin
// describes each key as personal data of the same name (purpose, basis).

// personDataMax is the most keys a plugin declares.
const personDataMax = 20

// checkPersonData: keys like those of personal data, each listed once,
// each also a kind of personal_data (which says what it is for), and a
// schema that compiles; a value is a JSON object.
func checkPersonData(mf *pluginv1.Manifest) (map[string]*jsonschema.Schema, error) {
	defs := mf.GetPersonData()
	if len(defs) > personDataMax {
		return nil, fmt.Errorf("person_data: at most %d keys", personDataMax)
	}
	out := map[string]*jsonschema.Schema{}
	for _, d := range defs {
		key := d.GetKey()
		switch {
		case !personalNameRe.MatchString(key):
			return nil, fmt.Errorf("person_data %q: a key of lower-case letters, digits, - and _ (at most 40)", key)
		case out[key] != nil:
			return nil, fmt.Errorf("person_data %s is listed twice", key)
		case !slices.ContainsFunc(mf.GetPersonalData(), func(p *pluginv1.PersonalDataDef) bool { return p.GetName() == key }):
			return nil, fmt.Errorf("person_data %s: describe it as personal_data of the same name (what, purpose, basis)", key)
		case d.GetPortable():
			return nil, fmt.Errorf("person_data %s: portable is only for element_data", key)
		}
		s, err := compileSchema(d.GetSchema().GetJson())
		if err != nil {
			return nil, fmt.Errorf("person_data %s: schema: %w", key, err)
		}
		if s == nil {
			return nil, fmt.Errorf("person_data %s: a schema is required", key)
		}
		var top struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(d.GetSchema().GetJson()), &top) != nil || top.Type != "object" {
			return nil, fmt.Errorf("person_data %s: the schema must describe an object (\"type\": \"object\")", key)
		}
		out[key] = s
	}
	return out, nil
}

// errNoPersonDataKey answers a key the plugin did not declare.
var errNoPersonDataKey = errors.New("not a key of person_data in the manifest")

// PersonDataSchema is the schema of a key of person_data of a usable
// plugin; the error says why there is none.
func (m *Manager) PersonDataSchema(pluginID, key string) (*jsonschema.Schema, error) {
	if m == nil {
		return nil, errNoPersonDataKey
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.info.ID != pluginID || e.info.Error != "" || e.manifest == nil {
			continue
		}
		if s := e.personData[key]; s != nil {
			return s, nil
		}
	}
	return nil, errNoPersonDataKey
}
