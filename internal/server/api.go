package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

func (s *Server) handle(pattern string, fn h.Handler) {
	h.RecordRoute(pattern)
	if meAccount[pattern] {
		fn = accountOnly(fn)
	}
	if meEveryday[pattern] {
		fn = keyMayWrite(fn)
	}
	s.app.Mux.HandleFunc(pattern, h.JSON(fn))
}

// meAccount are the changing routes of /api/v1/me that manage the account
// itself: its name and profile, password, addresses, sign-ins, alias,
// keys, second factor and sessions. A key (API, feed, office or plugin
// key) never does that: a key limited to reading could otherwise widen
// itself, for example with an SSH key into a full session. meEveryday are
// the other changing routes of /api/v1/me: with a key only with an API key
// that may edit (a key limited to reading changes nothing, R1). Every
// changing route of /api/v1/me is in one of the two (TestMeRoutesClassified).
var (
	meAccount = map[string]bool{
		"PUT /api/v1/me":                       true,
		"PUT /api/v1/me/password":              true,
		"PUT /api/v1/me/acting/{plugin}/{way}": true,
		"PUT /api/v1/me/calendar":              true,
		"DELETE /api/v1/me/calendar":           true,
		"PUT /api/v1/me/calendar/busy":         true, // consent to share busy times
		"PUT /api/v1/me/profile":               true,
		"PUT /api/v1/me/alias":                 true,
		"POST /api/v1/me/emails":               true,
		"POST /api/v1/me/emails/{id}/resend":   true,
		"POST /api/v1/me/emails/{id}/primary":  true,
		"DELETE /api/v1/me/emails/{id}":        true,
		"DELETE /api/v1/me/identities":         true,
		"POST /api/v1/me/identities/link":      true,
		"POST /api/v1/me/api-keys":             true,
		"DELETE /api/v1/me/api-keys/{id}":      true,
		"PUT /api/v1/me/api-keys/{id}/rate":    true,
		"POST /api/v1/me/ssh-keys":             true,
		"DELETE /api/v1/me/ssh-keys/{id}":      true,
		"POST /api/v1/me/feed-keys":            true,
		"DELETE /api/v1/me/feed-keys":          true,
		"DELETE /api/v1/me/feed-keys/{id}":     true,
		"POST /api/v1/me/mfa/{method}/begin":   true,
		"POST /api/v1/me/mfa/{method}/finish":  true,
		"DELETE /api/v1/me/sessions":           true,
		"DELETE /api/v1/me/sessions/{id}":      true,
		// a copy of all one's data: never through a key
		"POST /api/v1/me/privacy/exports": true,
		// a request to delete one's data and its withdrawal: never through a key
		"POST /api/v1/me/privacy/erase-requests":        true,
		"DELETE /api/v1/me/privacy/erase-requests/{id}": true,
		// a connection lets a plugin act in one's name at another service:
		// connecting and disconnecting it is never done through a key
		"POST /api/v1/me/connections/{plugin}/{name}/start": true,
		"PUT /api/v1/me/connections/{plugin}/{name}/key":    true,
		"DELETE /api/v1/me/connections/{plugin}/{name}":     true,
		// a change asked for in chat is confirmed or refused by the person
		// in the wiki, never through a key (the key could be the plugin's)
		"POST /api/v1/me/confirmations/{code}/confirm": true,
		"POST /api/v1/me/confirmations/{code}/refuse":  true,
		// a channel of an extension gets the texts of one's notifications:
		// switching it on is never done through a key
		"PUT /api/v1/me/notify-channels/{plugin}/{channel}": true,
		// a mandate lets a plugin act in one's name: revoking it is done by
		// the person, never through a key (the key could be the plugin's)
		"DELETE /api/v1/me/mandates/{id}": true,
	}
	meEveryday = map[string]bool{
		"PUT /api/v1/me/notifications":          true,
		"POST /api/v1/me/inbox/read":            true,
		"DELETE /api/v1/me/inbox/{id}":          true,
		"PUT /api/v1/me/watches":                true,
		"DELETE /api/v1/me/watches/{id}":        true,
		"PUT /api/v1/me/watch-assignments/{id}": true,
		"POST /api/v1/me/consent":               true,
	}
)

// MeRouteClass tells whether a changing route of /api/v1/me is account
// management (never with a key) or everyday work (TestMeRoutesClassified).
func MeRouteClass(pattern string) (account, everyday bool) {
	return meAccount[pattern], meEveryday[pattern]
}

// MeRoutesListed are the routes named in both lists.
func MeRoutesListed() []string {
	out := make([]string, 0, len(meAccount)+len(meEveryday))
	for r := range meAccount {
		out = append(out, r)
	}
	for r := range meEveryday {
		out = append(out, r)
	}
	return out
}

// accountOnly refuses managing the account with a key.
func accountOnly(fn h.Handler) h.Handler {
	return func(w http.ResponseWriter, r *http.Request) (any, error) {
		if identity.From(r.Context()).ViaKey() {
			return nil, apperr.Forbidden("the account is managed only when signed in as the person, never with a key")
		}
		return fn(w, r)
	}
}

// keyMayWrite refuses the everyday changes of /api/v1/me to a key that
// may not edit.
func keyMayWrite(fn h.Handler) h.Handler {
	return func(w http.ResponseWriter, r *http.Request) (any, error) {
		if !identity.From(r.Context()).KeyMayWrite() {
			return nil, apperr.Forbidden("this key may not change anything")
		}
		return fn(w, r)
	}
}

// adminPerms maps administrative routes to the global permission they need
// (longest prefix wins; an entry may start with a method). Routes without
// an entry are for administrators only.
var adminPerms = []struct{ prefix, perm string }{
	{"/api/v1/admin/users", "core.users.manage"},
	{"/api/v1/admin/user-fields", "core.users.manage"},
	{"/api/v1/admin/keys", "core.keys.view"},
	{"PUT /api/v1/admin/keys/policies", "core.keys.manage"},
	{"POST /api/v1/admin/keys/requests", "core.keys.manage"},
	{"POST /api/v1/admin/keys/requests/", "core.keys.view"}, // votes: checked per vote
	{"POST /api/v1/admin/keys/requests/{id}/emergency", "core.keys.manage"},
	{"POST /api/v1/admin/keys/requests/{id}/backup", "core.keys.manage"},
	{"POST /api/v1/admin/keys/backup/test", "core.keys.manage"},
	{"PUT /api/v1/admin/keys/log/anchor", "core.keys.manage"},
	{"PUT /api/v1/admin/keys/log/anchor/ots", "core.keys.manage"},
	{"PUT /api/v1/admin/keys/log/anchor/s3", "core.keys.manage"},
	{"POST /api/v1/admin/keys/log/anchor/run", "core.keys.manage"},
	{"/api/v1/admin/groups", "core.groups.manage"},
	{"/api/v1/admin/roles", "core.roles.manage"},
	{"/api/v1/admin/permissions", "core.roles.manage"},
	{"/api/v1/admin/settings", "core.settings.manage"},
	{"/api/v1/admin/auth/login", "core.settings.manage"},
	{"/api/v1/admin/limits", "core.settings.manage"},
	{"/api/v1/admin/templates", "core.settings.manage"},
	{"/api/v1/admin/data", "core.settings.manage"},
	{"/api/v1/admin/consent", "core.settings.manage"},
	{"/api/v1/admin/privacy", "core.settings.manage"},
	{"/api/v1/admin/privacy/erase-requests", "core.users.manage"},
	{"/api/v1/admin/privacy/erase", "core.users.manage"},
	{"/api/v1/admin/consents", "core.audit.view"},
	{"/api/v1/admin/languages", "core.i18n.manage"},
	{"/api/v1/admin/retention", "core.settings.manage"},
	{"/api/v1/admin/audit/settings", "core.audit.manage"},
	{"/api/v1/admin/audit/forward", "core.audit.manage"},
	{"/api/v1/admin/audit", "core.audit.view"},
	{"/api/v1/admin/plugins", "core.plugins.manage"},
	// the connections of the instance (the connection of the wiki): the
	// handlers also let the administration of the instance in
	{"GET /api/v1/admin/plugins/sdk/{id}/connections", "core.plugins.connections.shared.manage"},
	{"/api/v1/admin/connections", "core.plugins.connections.shared.manage"},
	{"PUT /api/v1/admin/plugins/sdk/{id}/connections/{name}/key", "core.plugins.connections.shared.manage"},
	{"POST /api/v1/admin/plugins/sdk/{id}/connections/{name}/start", "core.plugins.connections.shared.manage"},
	{"DELETE /api/v1/admin/plugins/sdk/{id}/connections/{name}", "core.plugins.connections.shared.manage"},
	{"/api/v1/admin/mandates", "core.plugins.manage"},
	{"/api/v1/admin/restart", "core.plugins.manage"},
	{"/api/v1/admin/updates", "core.plugins.manage"},
	{"/api/v1/admin/jobs", "core.plugins.manage"},
	{"/api/v1/admin/mail", "core.mail.manage"},
	{"/api/v1/admin/webhooks", "core.webhooks.manage"},
	{"/api/v1/admin/watch-assignments", "core.watches.assign"},
	{"/api/v1/admin/license", "core.license.manage"},
	{"/api/v1/admin/imports", "core.import.run"},
	{"/api/v1/admin/cache", "core.system.manage"},
	{"/api/v1/admin/database", "core.system.manage"},
	// /api/v1/admin/i18n: checked per language by the i18n service (core.i18n.manage or core.i18n.translate.<lang>)
	{"/api/v1/prerender", "core.settings.manage"},
}

// routePerm returns the permission of an administrative route pattern.
func routePerm(pattern string) string {
	method, path, _ := strings.Cut(pattern, " ")
	best := -1
	key := ""
	for _, e := range adminPerms {
		// an entry may name a method ("PUT /api/…"): it wins over the
		// same path without one
		p, n := e.prefix, len(e.prefix)
		if m, rest, ok := strings.Cut(p, " "); ok {
			if m != method {
				continue
			}
			p, n = rest, len(rest)+1
		}
		if strings.HasPrefix(path, p) && n > best {
			best, key = n, e.perm
		}
	}
	return key
}

// requireAdmin checks the permission of the requested administrative route
// (see adminPerms); administrators may use all of them.
func requireAdmin(r *http.Request) error {
	p := identity.From(r.Context())
	if p == nil {
		return apperr.ErrUnauthorized
	}
	if key := routePerm(r.Pattern); key != "" {
		return perm.Require(r.Context(), key)
	}
	if !p.Admin() {
		return apperr.ErrForbidden
	}
	return nil
}

func requireUser(r *http.Request) (*identity.Principal, error) {
	p := identity.From(r.Context())
	if p == nil {
		return nil, apperr.ErrUnauthorized
	}
	return p, nil
}

func (s *Server) routes() {
	s.routesSSO()
	s.routesConnections()
	s.routesLinkPreviews()
	s.routesEditorCommands()
	s.routesPublishOptions()
	s.routesNotifyChannels()
	s.routesActing()
	s.routesCalendars()
	s.routesFiles()
	s.routesFilePreviews()
	s.routesPluginViews()
	s.routesExports()
	s.routesChatConfirm()
	s.routesLogin()
	s.routesMedia()
	s.routesOffice()
	s.routesDemo()
	s.routesCollab()
	s.routesIdentity()
	s.routesAlias()
	s.routesSignatures()
	s.routesSessions()
	s.routesMandates()
	s.routesProviderAdmin()
	s.routesSCIM()
	s.routesMFA()
	s.routesPasswordless()
	s.routesScimAdmin()
	s.routesMacroList()
	s.routesOverview()
	s.routesMail()
	s.routesMailUnsubscribe()
	s.routesJobs()
	s.routesPrivacy()
	s.routesSDKJobs()
	s.routesNotificationSettings()
	s.routesWatches()
	s.routesFeeds()
	s.routesProfile()
	s.routesUserFields()
	s.routesCache()
	s.routesLookup()
	s.routesInventory()
	s.routesPrerender()
	s.routesWebhooks()
	s.routesSites()
	s.routesCluster()
	s.routesDatabaseState()
	s.routesLicense()
	s.routesPermissions()
	s.routesAccess()
	s.routesCategoryGroups()
	s.routesAudit()
	s.routesLimits()
	s.routesTemplates()
	s.routesKeyLimits()
	s.routesSecrets()
	s.routesKeys()
	s.routesDrafts()
	s.routesInstances()
	s.routesElementRights()
	s.routesMaintenance()
	s.routesConsent()
	s.routesScheme()
	s.routesData()
	s.routesPlacements()
	s.routesNotifications()
	s.routesWatchAssignments()
	s.routesSystem()
	s.routesAuth()
	s.routesMe()
	s.routesUsers()
	s.routesCategories()
	s.routesElements()
	s.routesSwitches()
	s.routesTrashSearch()
	s.routesI18n()
	s.routesSettings()
	s.routesSettingsTransfer()
	s.routesPlugins()
	s.routesSDKPlugins()
	s.routesSDKPublicForms()
	s.routesSDKPackages()
	s.routesImports()
}

func asAppErr(err error, target **apperr.Error) bool { return errors.As(err, target) }

// SettingsUpdate is the subset of the configuration editable in the UI.
// Server, database and mode settings require a restart and are changed in
// config.yaml or with "ewiki config set".
type SettingsUpdate struct {
	UI             *config.UI                `json:"ui"`
	I18n           *config.I18n              `json:"i18n"`
	Auth           *config.Auth              `json:"auth"`
	Retention      *config.Retention         `json:"retention"`
	Media          *config.Media             `json:"media"`
	Lists          *config.Lists             `json:"lists"`
	People         *config.People            `json:"people"`
	Macros         *config.MacroSecurity     `json:"macros"`
	Mail           *config.Mail              `json:"mail"`
	Catalog        []config.CatalogEntry     `json:"catalog"`
	PluginSettings map[string]map[string]any `json:"plugin_settings"`
}

// clip shortens a text to at most n bytes (whole runes).
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s[:n])
	return string(r[:len(r)-1]) + "…"
}
