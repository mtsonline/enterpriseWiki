package sdkplugins

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"unicode/utf8"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Personal data of SDK plugins (plan "Datenschutz-Übersicht", step 4): a
// plugin that keeps personal data declares each kind in its manifest
// (personal_data) and serves Privacy, so the wiki lists the kinds in the
// register and in the overview of every person, and fetches the plugin's
// part of a copy of a person's data (ExportPersonalData) and erases it in
// the guided erasure of a person (ErasePersonalData).

// ServesPrivacy is the extension service of personal data.
const ServesPrivacy = "Privacy"

// personalNameRe is the key of a kind within its plugin.
var personalNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// checkPersonalData: personal_data exactly with serves: [Privacy]; each
// kind with a key, and with its name, what, purpose and retention in
// English (they are shown to every person), of a readable length.
func checkPersonalData(mf *pluginv1.Manifest) error {
	defs := mf.GetPersonalData()
	serves := slices.Contains(mf.GetServes(), ServesPrivacy)
	switch {
	case len(defs) > 0 && !serves:
		return errors.New("personal_data needs serves: [Privacy]")
	case serves && len(defs) == 0:
		return errors.New("serves Privacy, but the manifest lists no personal_data")
	case len(defs) > 20:
		return errors.New("personal_data: at most 20 kinds")
	}
	seen := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		if !personalNameRe.MatchString(name) {
			return fmt.Errorf("personal_data %q: a key of lower-case letters, digits, - and _ (at most 40)", name)
		}
		if seen[name] {
			return fmt.Errorf("personal_data %s is listed twice", name)
		}
		seen[name] = true
		for field, t := range map[string]*pluginv1.LocalizedText{"label": d.GetLabel(), "what": d.GetWhat(), "purpose": d.GetPurpose(), "retention": d.GetRetention(), "basis": d.GetBasis()} {
			if field != "basis" && t.GetText()["en"] == "" {
				return fmt.Errorf("personal_data %s: %s in English is required", name, field)
			}
			for lang, v := range t.GetText() {
				if len(lang) > 35 || utf8.RuneCountInString(v) > 500 {
					return fmt.Errorf("personal_data %s: %s: a text of at most 500 characters per language", name, field)
				}
			}
		}
		if len(d.GetRecipients()) > 20 {
			return fmt.Errorf("personal_data %s: at most 20 recipients", name)
		}
	}
	return nil
}

// PersonalKinds are the kinds of personal data of one SDK plugin.
type PersonalKinds struct {
	Plugin string
	Defs   []*pluginv1.PersonalDataDef
}

// PersonalData lists the kinds of personal data of the usable SDK plugins.
func (m *Manager) PersonalData() []PersonalKinds {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []PersonalKinds
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || len(e.manifest.GetPersonalData()) == 0 {
			continue
		}
		out = append(out, PersonalKinds{Plugin: e.info.ID, Defs: e.manifest.GetPersonalData()})
	}
	return out
}

// ExportPersonalData asks the plugin for its part of a copy of a person's
// data, as a stream of files; the caller sets the deadline and limits.
func (m *Manager) ExportPersonalData(ctx context.Context, pluginID string, req *pluginv1.PersonalDataRequest) (pluginv1.Privacy_ExportPersonalDataClient, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.ExportPersonalData(ctx, req)
}

// ErasePersonalData asks the plugin to erase what it keeps about a person,
// starting it if needed; the caller sets the deadline and asks again until
// the plugin confirms.
func (m *Manager) ErasePersonalData(ctx context.Context, pluginID string, req *pluginv1.ErasePersonalDataRequest) (*pluginv1.ErasePersonalDataResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.ErasePersonalData(ctx, req)
}
