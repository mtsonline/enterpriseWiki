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
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/tplsettings"
)

// The settings file (kind: settings) carries the settings of a wiki to
// another. Each part is checked as its own page checks it: the settings
// page (settings route), the sign-in page (login), the expert settings
// (limits, only by administrators of the instance) and the settings of the
// website templates (template_settings). Values fixed by config.yaml are
// neither exported nor imported; secrets leave the wiki only as
// placeholders.

// transferPlaces are the settings a settings file carries.
var transferPlaces = []string{"ui", "i18n", "auth", "retention", "media", "lists", "people", "mail", "plugin_settings", "plugins.catalog",
	"login", "limits", "template_settings"}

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
	// the expert settings apply to the whole instance: only its
	// administrators change them
	if !s.limitsEditable(r) {
		ans.Skipped = append(ans.Skipped, config.Keep(doc, slices.DeleteFunc(slices.Clone(transferPlaces), func(p string) bool { return p == "limits" })...)...)
	}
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
	if len(ans.Changes) == 0 {
		return ans, nil
	}
	next, err := config.FromDocument(after)
	if err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	// the parts with pages of their own are checked first (also in the
	// preview), so that an import that would be refused changes nothing
	more, err := s.transferParts(r, doc, next, ans.Changes)
	if err != nil || !in.Apply {
		return ans, err
	}
	if err := s.applySettings(r, transferUpdate(doc, next, ans.Changes)); err != nil {
		return nil, err
	}
	for _, apply := range more {
		if err := apply(); err != nil {
			return nil, err
		}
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
	changed := func(place string) bool { return changedIn(changes, place) }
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

// changedIn reports whether a change lies at place or inside it.
func changedIn(changes []config.Change, place string) bool {
	return slices.ContainsFunc(changes, func(c config.Change) bool { return c.Key == place || strings.HasPrefix(c.Key, place+".") })
}

// transferParts checks the parts of an import that have pages of their own
// (sign-in page, expert settings, settings of website templates) with the
// checks of those pages, and returns how each is stored.
func (s *Server) transferParts(r *http.Request, doc map[string]any, next *config.Config, changes []config.Change) ([]func() error, error) {
	var apply []func() error
	if _, ok := doc["login"]; ok && changedIn(changes, "login") {
		login, before := next.Login, s.app.Config.Get().Login
		if err := s.checkLogin(r.Context(), &login, before); err != nil {
			return nil, err
		}
		apply = append(apply, func() error {
			if err := s.app.Config.Update(func(c *config.Config) error { c.Login = login; return nil }); err != nil {
				return err
			}
			_ = audit.Log(r.Context(), s.app.DB, "auth.login_page.update", "settings", 0, before, login)
			return nil
		})
	}
	if l, ok := doc["limits"].(map[string]any); ok && changedIn(changes, "limits") {
		values := map[string]int64{}
		for k, v := range l {
			_, known := limits.Get(k)
			n, isInt := v.(int)
			if !known {
				return nil, apperr.BadRequest("unknown limit %q", k)
			}
			if !isInt {
				return nil, apperr.BadRequest("limit %s must be a whole number", k)
			}
			if err := limits.Check(k, int64(n)); err != nil {
				return nil, apperr.BadRequest("%v", err)
			}
			values[k] = int64(n)
		}
		apply = append(apply, func() error {
			before, after := map[string]int64{}, map[string]int64{}
			err := s.app.Instance.Config.Update(func(c *config.Config) error {
				for k, v := range values {
					d, _ := limits.Get(k)
					before[k] = limits.Value(c, k)
					after[k] = v
					if v == d.Default {
						delete(c.Limits, k)
						continue
					}
					if c.Limits == nil {
						c.Limits = map[string]int64{}
					}
					c.Limits[k] = v
				}
				if len(c.Limits) == 0 {
					c.Limits = nil
				}
				return nil
			})
			if err == nil {
				_ = audit.Log(r.Context(), s.app.DB, "settings.limits", "settings", 0, before, after)
			}
			return err
		})
	}
	if ts, ok := doc["template_settings"].(map[string]any); ok {
		for id, raw := range ts {
			values, _ := raw.(map[string]any)
			if values == nil || !changedIn(changes, "template_settings."+id) {
				continue
			}
			t, err := s.template(r.Context(), id)
			if err != nil {
				return nil, err
			}
			checked, err := tplsettings.Check(t.settings, values, s.uploadedImage(r))
			if err != nil {
				return nil, apperr.BadRequest("template %s: %v", id, err)
			}
			apply = append(apply, func() error {
				_, err := s.storeTemplateSettings(r, id, t, func(m map[string]any) { applyChanges(m, values, checked) })
				return err
			})
		}
	}
	return apply, nil
}
