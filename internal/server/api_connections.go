package server

import (
	"net/http"
	"slices"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
)

// routesConnections: connections of SDK plugins to other services
// (plan-sdk-verbindungen-technik.md). A person connects their own account
// (profile), an administrator the instance's and sets up the OAuth 2.0
// client of a connection (SDK plugins in the administration). The wiki's
// page shows what a sign-in at a service asks for before the person agrees;
// the service sends the person back to the callback. Credentials never
// appear in an answer.
func (s *Server) routesConnections() {
	// a connection of a running plugin, by the path {plugin}/{name}
	conn := func(r *http.Request, plugin string) (sdkplugins.Connection, error) {
		if s.app.Instance == nil {
			return sdkplugins.Connection{}, apperr.NotFound("connection")
		}
		c, err := s.app.Instance.SDK.Connection(plugin, r.PathValue("name"))
		if err != nil {
			return c, apperr.NotFound("connection")
		}
		return c, nil
	}
	mine := func(r *http.Request) (*identity.Principal, sdkplugins.Connection, error) {
		p, err := requireUser(r)
		if err != nil {
			return nil, sdkplugins.Connection{}, err
		}
		if p.DemoVisitor && r.Method != http.MethodGet {
			return nil, sdkplugins.Connection{}, apperr.Forbidden("the demo account cannot connect services")
		}
		c, err := conn(r, r.PathValue("plugin"))
		if err != nil {
			return nil, c, err
		}
		if !c.Def.GetPerPerson() {
			return nil, c, apperr.NotFound("connection")
		}
		return p, c, nil
	}
	// action: core.me.connections.list (one's connections to other services, of the plugins that offer them)
	s.handle("GET /api/v1/me/connections", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := requireUser(r)
		if err != nil {
			return nil, err
		}
		list, err := s.app.MyConnections(r.Context(), p.UserID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"connections": list}, nil
	})
	// action: core.me.connections.start (start signing in at a service; answers the wiki's page to agree on)
	s.handle("POST /api/v1/me/connections/{plugin}/{name}/start", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, c, err := mine(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			ReturnPath string `json:"return_path"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		state, err := s.app.StartConnect(r.Context(), c, p.UserID, false, in.ReturnPath)
		if err != nil {
			return nil, err
		}
		return map[string]string{"url": "/app/connect/" + state}, nil
	})
	// action: core.me.connections.key (enter the key of a service for oneself)
	s.handle("PUT /api/v1/me/connections/{plugin}/{name}/key", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, c, err := mine(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			Key string `json:"key"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.SetConnectionKey(r.Context(), c, p.UserID, in.Key); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	// action: core.me.connections.disconnect (remove one's connection; revoked at the service where it can)
	s.handle("DELETE /api/v1/me/connections/{plugin}/{name}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, c, err := mine(r)
		if err != nil {
			return nil, err
		}
		if err := s.app.DisconnectPerson(r.Context(), c, p.UserID); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})

	// action: core.plugins.connections.consent (what a sign-in at a service asks for)
	s.handle("GET /api/v1/plugins/connections/consent/{state}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		return s.app.ConnectInfo(r.Context(), r.PathValue("state"))
	})
	// action: core.plugins.connections.agree (agree; answers the address of the service to sign in at)
	s.handle("POST /api/v1/plugins/connections/consent/{state}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, err := requireUser(r); err != nil {
			return nil, err
		}
		u, err := s.app.ConnectAuthorize(r.Context(), r.PathValue("state"))
		if err != nil {
			return nil, err
		}
		return map[string]string{"url": u}, nil
	})
	// Called by the service after the sign-in (a redirect of the browser).
	// action: core.plugins.connections.callback
	h.RecordRoute("GET /api/v1/plugins/connections/callback")
	s.app.Mux.HandleFunc("GET /api/v1/plugins/connections/callback", func(w http.ResponseWriter, r *http.Request) {
		if identity.From(r.Context()) == nil {
			http.Redirect(w, r, "/app/login", http.StatusSeeOther)
			return
		}
		q := r.URL.Query()
		back, err := s.app.ConnectCallback(r.Context(), q.Get("state"), q.Get("code"), q.Get("error"))
		if err != nil {
			s.log.Warn("plugin connection: callback", "err", err)
			back = "/app/profile?connection_error=sign-in"
		}
		// a path of this site only (checked when the sign-in started)
		http.Redirect(w, r, back, http.StatusSeeOther) // #nosec G710 -- a local path checked by localPath when the sign-in started
	})

	// the administration: the client and the connections of the instance
	admin := func(r *http.Request) (sdkplugins.Connection, error) {
		if err := requireInstance(r); err != nil {
			return sdkplugins.Connection{}, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return sdkplugins.Connection{}, err
		}
		return conn(r, id)
	}
	// the connections of the instance (the connection of the wiki): the
	// administration of the instance, or on the main site who has the
	// permission core.plugins.connections.shared.manage
	shared := func(r *http.Request) (sdkplugins.Connection, error) {
		if err := s.requireSharedManage(r); err != nil {
			return sdkplugins.Connection{}, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return sdkplugins.Connection{}, err
		}
		return conn(r, id)
	}
	// action: core.plugins.connections.shared.list (the SDK plugins with connections of the wiki, for who sets them up)
	s.handle("GET /api/v1/admin/connections", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := s.requireSharedManage(r); err != nil {
			return nil, err
		}
		plugins := []string{}
		for _, c := range s.app.Instance.SDK.Connections("") {
			if !c.Def.GetPerPerson() && !slices.Contains(plugins, c.Plugin) {
				plugins = append(plugins, c.Plugin)
			}
		}
		slices.Sort(plugins)
		return map[string]any{"plugins": plugins}, nil
	})
	// action: core.plugins.sdk.connections.list (the connections of an SDK plugin: client set up, the instance's state)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/connections", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := s.requireSharedManage(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		list, err := s.app.AdminConnections(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"connections": list}, nil
	})
	// action: core.plugins.sdk.connections.client (set the OAuth 2.0 client of a connection; the secret is kept sealed)
	s.handle("PUT /api/v1/admin/plugins/sdk/{id}/connections/{name}/client", func(w http.ResponseWriter, r *http.Request) (any, error) {
		c, err := admin(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			ClientID     string  `json:"client_id"`
			ClientSecret *string `json:"client_secret"` // nil: keep the stored one
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.SetConnectionClient(r.Context(), c, in.ClientID, in.ClientSecret); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	// action: core.plugins.sdk.connections.key (enter the key of a service for the instance)
	s.handle("PUT /api/v1/admin/plugins/sdk/{id}/connections/{name}/key", func(w http.ResponseWriter, r *http.Request) (any, error) {
		c, err := shared(r)
		if err != nil {
			return nil, err
		}
		if c.Def.GetPerPerson() {
			return nil, apperr.BadRequest("each person connects this one for themselves")
		}
		var in struct {
			Key string `json:"key"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.app.SetConnectionKey(r.Context(), c, 0, in.Key); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	// action: core.plugins.sdk.connections.start (sign the instance in at a service; answers the wiki's page to agree on)
	s.handle("POST /api/v1/admin/plugins/sdk/{id}/connections/{name}/start", func(w http.ResponseWriter, r *http.Request) (any, error) {
		c, err := shared(r)
		if err != nil {
			return nil, err
		}
		if c.Def.GetPerPerson() {
			return nil, apperr.BadRequest("each person connects this one for themselves")
		}
		state, err := s.app.StartConnect(r.Context(), c, identity.From(r.Context()).UserID, true, "/app/admin/plugins")
		if err != nil {
			return nil, err
		}
		return map[string]string{"url": "/app/connect/" + state}, nil
	})
	// action: core.plugins.sdk.connections.disconnect (remove the instance's connection; revoked at the service where it can)
	s.handle("DELETE /api/v1/admin/plugins/sdk/{id}/connections/{name}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		c, err := shared(r)
		if err != nil {
			return nil, err
		}
		if err := s.app.DisconnectInstance(r.Context(), c); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
}

// requireSharedManage: the connections of the instance are set up by the
// administration of the instance or, on the main site, by who has the
// permission core.plugins.connections.shared.manage (decision of the
// project owner of 16.12.2026). Such a connection serves every reader of
// a page that uses it, guests too.
func (s *Server) requireSharedManage(r *http.Request) error {
	p := identity.From(r.Context())
	if p == nil {
		return apperr.ErrUnauthorized
	}
	if p.Instance() {
		return nil
	}
	if s.app.Site != "main" {
		return apperr.Forbidden("connections of the wiki are set up on the main site")
	}
	return perm.Require(r.Context(), "core.plugins.connections.shared.manage")
}
