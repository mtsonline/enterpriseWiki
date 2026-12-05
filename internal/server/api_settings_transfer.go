package server

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// The settings file (kind: settings) carries the settings of the settings
// page from one wiki to another. It holds the sections the general
// settings route changes, with its checks: other settings have routes
// with checks of their own (limits, website templates …) and are not
// carried yet. Values fixed by config.yaml are neither exported nor
// imported; secrets leave the wiki only as placeholders.

// transferPlaces are the settings a settings file carries.
var transferPlaces = []string{"ui", "i18n", "auth", "retention", "media", "lists", "people", "mail", "plugin_settings", "plugins.catalog"}

// secretNew shows a secret an import brings.
const secretNew = "(new secret)"

// settingsFileMax is the largest settings file accepted (bytes).
const settingsFileMax = 1 << 20

// routesSettingsTransfer registers the export and the import.
func (s *Server) routesSettingsTransfer() {
	// action: core.settings.export
	s.handle("GET /api/v1/admin/settings/export", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		file, err := s.exportSettings()
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "settings.export", "settings", 0, nil, nil)
		return map[string]string{"file": string(file), "name": "ewiki-settings-" + s.app.Site + ".yaml"}, nil
	})
	// action: core.settings.import
	s.handle("POST /api/v1/admin/settings/import", s.importSettings)
}

// exportSettings writes the settings that differ from the defaults, without
// the values config.yaml fixes, secrets masked.
func (s *Server) exportSettings() ([]byte, error) {
	c := s.app.Config.Raw()
	maskConfig(c)
	cur, err := config.ToDocument(c)
	if err != nil {
		return nil, err
	}
	def, err := config.ToDocument(config.Defaults())
	if err != nil {
		return nil, err
	}
	doc := config.Diff(cur, def)
	config.Keep(doc, transferPlaces...)
	s.app.Config.DropLocked(doc)
	return config.EncodeSettingsFile(config.SettingsFile{Site: s.app.Site, Exported: time.Now().UTC().Truncate(time.Second), Settings: doc})
}

// importRequest: the content of a settings file; without apply only the
// changes are shown.
type importRequest struct {
	File  string `json:"file"`
	Apply bool   `json:"apply"`
}

// importAnswer: what the import changes (secrets masked) and what it leaves
// out: values config.yaml fixes, and settings a settings file does not carry.
type importAnswer struct {
	Changes []config.Change `json:"changes"`
	Locked  []string        `json:"locked"`
	Skipped []string        `json:"skipped"`
	Applied bool            `json:"applied"`
}

func (s *Server) importSettings(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := requireAdmin(r); err != nil {
		return nil, err
	}
	var in importRequest
	if err := h.Decode(r, &in); err != nil {
		return nil, err
	}
	if len(in.File) > settingsFileMax {
		return nil, apperr.BadRequest("the settings file is larger than %d KiB", settingsFileMax/1024)
	}
	f, err := config.DecodeSettingsFile([]byte(in.File))
	if err != nil {
		return nil, err
	}
	doc := f.Settings
	// lists, never null: the interface shows them as they are
	ans := importAnswer{Changes: []config.Change{}, Skipped: nonNil(config.Keep(doc, transferPlaces...)), Locked: nonNil(s.app.Config.DropLocked(doc))}
	// the settings after the import, as the settings page would send them:
	// the current ones (secrets masked) with the values of the file
	cur := s.app.Config.Raw()
	maskConfig(cur)
	before, err := config.ToDocument(cur)
	if err != nil {
		return nil, err
	}
	after, err := config.ToDocument(cur)
	if err != nil {
		return nil, err
	}
	config.Merge(after, doc)
	// both sides are shown with every secret masked; a secret the file
	// brings is shown as new (never its value)
	_ = config.MapSecrets(before, func(_, _ string) (string, error) { return secretMask, nil })
	shown, _ := config.DeepCopy(after).(map[string]any)
	_ = config.MapSecrets(shown, func(_, v string) (string, error) {
		if v == secretMask {
			return v, nil
		}
		return secretNew, nil
	})
	if c := config.Changes(before, shown); c != nil {
		ans.Changes = c
	}
	if !in.Apply || len(ans.Changes) == 0 {
		return ans, nil
	}
	next, err := config.FromDocument(after)
	if err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	if err := s.applySettings(r, transferUpdate(doc, next, ans.Changes)); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(ans.Changes))
	for _, c := range ans.Changes {
		keys = append(keys, c.Key)
	}
	_ = audit.Log(r.Context(), s.app.DB, "settings.import", "settings", 0, nil, map[string]any{"keys": keys, "site": f.Site})
	ans.Applied = true
	return ans, nil
}

// transferUpdate is the update of the settings page for the sections the
// import changes, taken from the settings after the import. A section
// without a change is left out: its values are not checked again (a
// program chosen as viewer that is switched off since does not stop the
// import of other settings).
func transferUpdate(doc map[string]any, next *config.Config, changes []config.Change) SettingsUpdate {
	var u SettingsUpdate
	changed := func(place string) bool {
		return slices.ContainsFunc(changes, func(c config.Change) bool { return c.Key == place || strings.HasPrefix(c.Key, place+".") })
	}
	has := func(k string) bool { _, ok := doc[k]; return ok && changed(k) }
	if has("ui") {
		u.UI = &next.UI
	}
	if has("i18n") {
		u.I18n = &next.I18n
	}
	if has("auth") {
		u.Auth = &next.Auth
	}
	if has("retention") {
		u.Retention = &next.Retention
	}
	if has("media") {
		u.Media = &next.Media
	}
	if has("lists") {
		u.Lists = &next.Lists
	}
	if has("people") {
		u.People = &next.People
	}
	if has("mail") {
		u.Mail = &next.Mail
	}
	if has("plugins") {
		u.Catalog = next.Plugins.Catalog
	}
	if ps, ok := doc["plugin_settings"].(map[string]any); ok {
		u.PluginSettings = map[string]map[string]any{}
		for id := range ps {
			if changed("plugin_settings." + id) {
				u.PluginSettings[id] = next.Settings[id]
			}
		}
	}
	return u
}
