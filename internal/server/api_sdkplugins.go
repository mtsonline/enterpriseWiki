package server

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// routesSDKPlugins forwards requests to the actions of SDK plugins:
// /api/v1/x/<plugin-id>/<path>. Routes of core plugins below /api/v1/x/
// are more specific and win. Before a plugin sees a request, the host
// checks everything itself (concept 5.3): the action exists in the
// plugin's manifest, the caller may use it (signed in, public, or the
// permission of the action), and the path, query and body match the
// action's schemas. Cookies, Authorization and the caller's address never
// reach the plugin (sdkhost.ForwardHTTP).
func (s *Server) routesSDKPlugins() {
	for _, pattern := range []string{
		// action: core.plugins.sdk.call.get
		"GET /api/v1/x/{plugin}/{path...}",
		// action: core.plugins.sdk.call.post
		"POST /api/v1/x/{plugin}/{path...}",
		// action: core.plugins.sdk.call.put
		"PUT /api/v1/x/{plugin}/{path...}",
		// action: core.plugins.sdk.call.patch
		"PATCH /api/v1/x/{plugin}/{path...}",
		// action: core.plugins.sdk.call.delete
		"DELETE /api/v1/x/{plugin}/{path...}",
	} {
		h.RecordRoute(pattern)
		limits.RouteBody(pattern, limits.SDKCallBody)
		s.app.Mux.HandleFunc(pattern, s.callSDKPlugin)
	}
}

// callSDKPlugin checks a request and hands it to the plugin. Errors before
// the plugin answers come from the host as JSON, like every API error.
func (s *Server) callSDKPlugin(w http.ResponseWriter, r *http.Request) {
	if err := s.forwardSDK(w, r); err != nil {
		h.WriteError(w, r, err)
	}
}

func (s *Server) forwardSDK(w http.ResponseWriter, r *http.Request) error {
	var m *sdkplugins.Manager
	if s.app.Instance != nil {
		m = s.app.Instance.SDK
	}
	pluginID := r.PathValue("plugin")
	mt, err := m.Find(r.Context(), pluginID, r.Method, r.PathValue("path"))
	switch {
	case errors.Is(err, sdkplugins.ErrNotRunning):
		s.app.Log.Warn("SDK plugin does not run", "plugin", pluginID, "err", err)
		return &apperr.Error{Status: http.StatusServiceUnavailable, Code: "plugin_unavailable", Msg: "the plugin does not run"}
	case err != nil:
		return apperr.NotFound("action")
	}
	return s.forwardMatched(w, r, m, mt)
}

// forwardMatched checks a request for the action mt and hands it to the
// plugin (forwardSDK, and the public forms of api_sdkpublicforms.go).
func (s *Server) forwardMatched(w http.ResponseWriter, r *http.Request, m *sdkplugins.Manager, mt *sdkplugins.Match) error {
	pluginID := r.PathValue("plugin")
	a := mt.Action
	if a.GetInbound() != nil {
		// another system, never a person: only its signature decides
		return s.forwardInbound(w, r, m, mt)
	}
	p := identity.From(r.Context())
	switch key := a.GetPermission().GetKey(); {
	case key != "":
		if err := s.sdkPermission(r, mt, p, key); err != nil {
			return err
		}
	case a.GetSignedIn():
		if p == nil || p.UserID == 0 {
			return apperr.ErrUnauthorized
		}
	case a.GetPublic():
	default:
		return apperr.ErrForbidden // the manifest check refuses this; never let it through
	}
	// a key limited to reading changes nothing (an action that says it
	// changes something, and every method but GET), and no key manages the
	// account it belongs to (security review R1; as for core plugins)
	if (a.GetSafety().GetChanges() || r.Method != http.MethodGet) && !p.KeyMayWrite() {
		return apperr.Forbidden("this key may not change anything")
	}
	if path := r.PathValue("path"); r.Method != http.MethodGet && (path == "me" || strings.HasPrefix(path, "me/")) && p.ViaKey() {
		return apperr.Forbidden("the account is managed only when signed in as the person, never with a key")
	}
	if a.GetSafety().GetRecentSignIn() {
		// a critical action: a fresh browser sign-in or the command line on
		// the server; API keys and older sessions are refused
		if err := auth.RequireFreshSession(r.Context()); err != nil {
			return err
		}
	}
	c := s.app.Config.Get()
	// the expert setting, the action's own limit up to the ceiling, or less
	// where the manifest asks for less
	maxBody := sdkMaxBody(m, pluginID, a, c)
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return apperr.BadRequest("the request could not be read")
	}
	if int64(len(body)) > maxBody {
		return &apperr.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Msg: "request body too large"}
	}
	if err := mt.Check(r.URL.Query(), body); err != nil {
		return apperr.BadRequest("invalid request: %v", err)
	}
	// files in the body: their type and content, then the upload scanners
	// of the wiki, as for every file it stores
	files, err := mt.Files(body)
	if err != nil {
		return apperr.BadRequest("invalid request: %v", err)
	}
	for _, f := range files {
		if err := s.app.ScanData(r.Context(), f.Name, f.Type, f.Data); err != nil {
			return err
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	params, _ := json.Marshal(mt.PathParams)
	call := sdkhost.Call{
		RequestID: newRequestID(), Principal: app.PluginPrincipal(p), Site: s.app.Site, SiteURL: c.Server.BaseURL, Language: requestLanguage(r, p),
		ActionID: a.GetId(), Path: r.PathValue("path"), PathParamsJSON: string(params),
		MaxBody: maxBody, MaxResponse: limits.Bytes(c, limits.SDKCallAnswer), Identity: p, FormPage: formPageOf(r.Context()),
	}
	// every change is audited: one the action declares, and every call by
	// a method other than GET or HEAD, declared or not
	if a.GetSafety().GetChanges() || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		if err := audit.Log(r.Context(), s.app.DB, "plugin.call", "plugin", 0, nil,
			map[string]string{"plugin": pluginID, "action": a.GetId()}); err != nil {
			return err
		}
	}
	err = m.Forward(mt, w, r, call)
	switch {
	case err == nil:
		return nil
	case sdkhost.AnswerStarted(err):
		// the answer is under way: nothing more can be written
		s.app.Log.Warn("SDK plugin answer broken off", "plugin", pluginID, "action", a.GetId(), "err", err)
		return nil
	case sdkhost.IsTooLarge(err):
		return &apperr.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Msg: "request body too large"}
	}
	s.app.Log.Warn("SDK plugin did not answer", "plugin", pluginID, "action", a.GetId(), "err", err)
	return &apperr.Error{Status: http.StatusBadGateway, Code: "plugin_unavailable", Msg: "the plugin did not answer"}
}

// sdkPermission checks the permission of an action for exactly the
// identity of the request (the limits of an API key and of --as hold):
// a global permission, or one on the category or element the request
// names. A category or element the caller cannot see answers 404, as
// everywhere in the wiki.
func (s *Server) sdkPermission(r *http.Request, mt *sdkplugins.Match, p *identity.Principal, key string) error {
	denied := apperr.ErrForbidden
	if p == nil {
		denied = apperr.ErrUnauthorized
	}
	kind, id, err := mt.Scope(r.URL.Query())
	if err != nil {
		return apperr.BadRequest("invalid request: %v", err)
	}
	ctx := r.Context()
	switch kind {
	case "category":
		if !s.app.ACL.Can(ctx, p, id, acl.View) {
			if p == nil {
				return apperr.ErrUnauthorized
			}
			return apperr.NotFound("category")
		}
		if !s.app.ACL.CanKey(ctx, p, id, key) {
			return denied
		}
	case "element":
		// 401, 404 or 403 like every request for an element
		cat, err := s.app.Content.ElementCategory(ctx, id, acl.View)
		if err != nil {
			return err
		}
		if d, _ := perm.Lookup(key); d.Instance != "" {
			// a permission of instances: on this instance, and only if the
			// element is one of that type
			inst, err := s.app.Content.Instance(ctx, id)
			if err != nil || inst.Type != d.Instance || !s.app.ACL.CanInstance(ctx, p, inst, key) {
				return denied
			}
			return nil
		}
		if !s.app.ACL.CanElementKey(ctx, p, id, cat, key) {
			return denied
		}
	default:
		if p == nil {
			return apperr.ErrUnauthorized
		}
		if !perm.HasP(p, key) {
			return apperr.ErrForbidden
		}
	}
	return nil
}

// requestLanguage is the language of the person, else of the browser.
func requestLanguage(r *http.Request, p *identity.Principal) string {
	if p != nil && p.Language != "" {
		return p.Language
	}
	return apperr.RequestLanguage(r)
}

// newRequestID names one forwarded request (for the plugin's logs).
func newRequestID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// sdkMaxBody is the largest request body of the action a of an SDK plugin
// (limitBody before the router, the forwarding after it).
func sdkMaxBody(m *sdkplugins.Manager, pluginID string, a *pluginv1.Action, c *config.Config) int64 {
	return m.MaxBody(pluginID, a, c.Limits, limits.Bytes(c, limits.SDKCallBody), limits.Bytes(c, limits.SDKCallBodyMax))
}
