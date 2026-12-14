package sdkplugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Settings of SDK plugins live like those of core plugins under
// plugin_settings.<plugin-id> (in the database; config.yaml can fix single
// values). The host checks them against the schema of the manifest and
// asks the plugin (ValidateSettings) before they are saved, hands them only
// to the plugin itself (Host.GetSettings), and tells the plugin when they
// changed (SettingsChanged), on every node.

// settingsCaller is what a running plugin offers for its settings (the
// client of sdkhost.Plugin on Linux).
type settingsCaller interface {
	ValidateSettings(ctx context.Context, settingsJSON string) ([]*pluginv1.ErrorInfo, error)
	SettingsChanged(ctx context.Context, site, settingsJSON string) error
}

// maxProblems and maxProblemText bound what a plugin can put into the
// answer of a refused save.
const (
	maxProblems    = 20
	maxProblemText = 300
)

// IsSDK reports whether id is a configured SDK plugin.
func (m *Manager) IsSDK(id string) bool {
	return m.entry(id) != nil
}

// entry returns the loaded plugin with the id (nil if there is none or
// its configuration is invalid).
func (m *Manager) entry(id string) *entry {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.info.ID == id && e.info.Error == "" {
			return e
		}
	}
	return nil
}

// CheckSettings checks settings an administrator wants to save for an SDK
// plugin: against the schema of its manifest (a plugin without a schema
// takes no settings), then, if the plugin runs and answers, by the plugin.
// The returned error is meant for the administrator.
func (m *Manager) CheckSettings(ctx context.Context, id string, settings map[string]any) error {
	e := m.entry(id)
	if e == nil {
		return fmt.Errorf("%s is not an SDK plugin", id)
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	if e.settings == nil {
		if len(settings) > 0 {
			return fmt.Errorf("the plugin %s has no settings", id)
		}
		return nil
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if err := e.settings.Validate(doc); err != nil {
		return fmt.Errorf("settings of %s: %v", id, err)
	}
	m.mu.Lock()
	sc, _ := e.plugin.(settingsCaller)
	m.mu.Unlock()
	if sc == nil {
		return nil // not running here: the schema is the check
	}
	problems, err := sc.ValidateSettings(ctx, string(raw))
	switch {
	case status.Code(err) == codes.Unimplemented:
		return nil
	case err != nil:
		return fmt.Errorf("the plugin %s could not check its settings", id)
	case len(problems) == 0:
		return nil
	}
	var out []string
	for i, p := range problems {
		if i == maxProblems {
			out = append(out, "…")
			break
		}
		text := clean(p.GetMessage())
		if f := clean(p.GetField()); f != "" {
			text = f + ": " + text
		}
		out = append(out, text)
	}
	return fmt.Errorf("the plugin %s refuses the settings: %s", id, strings.Join(out, "; "))
}

// clean keeps a text of a plugin printable and short.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if len(s) > maxProblemText {
		s = s[:maxProblemText] + "…"
	}
	return strings.TrimSpace(s)
}

// SettingsChanged tells every running plugin whose settings changed the
// new ones. It runs after each load of the settings, on every node: with
// site "" for the instance settings (also those of the site main; every
// plugin), with the name of another site for that site's settings (only
// plugins with settings_per_site; the others use the main site's).
func (m *Manager) SettingsChanged(ctx context.Context, site string, settings map[string]map[string]any) {
	if m == nil {
		return
	}
	type change struct {
		sc  settingsCaller
		id  string
		raw string
	}
	var changes []change
	m.mu.Lock()
	for _, e := range m.entries {
		if e.info.Error != "" || (site != "" && !e.manifest.GetSettingsPerSite()) {
			continue
		}
		raw, err := json.Marshal(settings[e.info.ID])
		if err != nil {
			continue
		}
		sum := sha256.Sum256(raw)
		old, seen := e.settingsSums[site]
		if seen && sum == old {
			continue
		}
		if e.settingsSums == nil {
			e.settingsSums = map[string][32]byte{}
		}
		e.settingsSums[site] = sum
		sc, _ := e.plugin.(settingsCaller)
		if sc != nil && seen {
			changes = append(changes, change{sc, e.info.ID, string(raw)})
		}
	}
	m.mu.Unlock()
	for _, c := range changes {
		if err := c.sc.SettingsChanged(ctx, site, c.raw); err != nil && status.Code(err) != codes.Unimplemented {
			m.log.Warn("SDK plugin did not take its new settings", "plugin", c.id, "site", site, "err", err)
		}
	}
}

// PerSite reports whether the plugin id has settings per site (manifest:
// settings_per_site).
func (m *Manager) PerSite(id string) bool {
	e := m.entry(id)
	return e != nil && e.manifest != nil && e.manifest.GetSettingsPerSite()
}

// Limits returns the plugin's limits: the default of each limit its
// manifest declares, or the value of the expert settings within the
// declared range.
func (m *Manager) Limits(id string, configured map[string]int64) map[string]int64 {
	e := m.entry(id)
	if e == nil {
		return nil
	}
	out := map[string]int64{}
	for _, l := range e.manifest.GetLimits() {
		v := l.GetDefault()
		if c, ok := configured[l.GetKey()]; ok && c >= l.GetMin() && c <= l.GetMax() {
			v = c
		}
		out[l.GetKey()] = v
	}
	return out
}
