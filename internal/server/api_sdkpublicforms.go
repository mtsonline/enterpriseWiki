package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Public forms and confirmation pages of SDK plugins (plan
// plan-sdk-oeffentliche-formulare-technik.md). Both are open to guests, so:
//   - the browser names only the page, the number of the block and the
//     fields; the settings come from the page as the person may see it
//     (app.PublicFormCall);
//   - every attempt counts against a limit per address and one per form
//     (core.plugins.sdk_public_form_hour, …_forms_hour), before any check;
//   - the plugin's public action is called through the same checks as
//     every call (forwardMatched: schemas, audit, no cookies);
//   - the person sees only texts of the manifest or a neutral error, never
//     what the plugin answered: an answer could tell whether an address is
//     known.

// confirmTokenRe is what a token of a confirmation link may be.
var confirmTokenRe = app.PublicTokenRe

func (s *Server) routesSDKPublicForms() {
	// action: core.plugins.sdk.forms.submit (send a public form of an SDK plugin: guests too)
	s.handle("POST /api/v1/plugins/forms/{plugin}/{form}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		plugin, form := r.PathValue("plugin"), r.PathValue("form")
		if err := s.publicFormLimit(w, r, plugin+"/"+form); err != nil {
			return nil, err
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var in struct {
			Element int64          `json:"element"`
			Index   int            `json:"index"`
			Lang    string         `json:"lang"`
			Fields  map[string]any `json:"fields"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if in.Element < 1 || in.Fields == nil || len(in.Lang) > 16 {
			return nil, apperr.BadRequest("element, index and fields are required")
		}
		call, err := s.app.PublicFormCall(r.Context(), plugin, form, in.Element, in.Index, in.Lang, in.Fields)
		if err != nil {
			return nil, err
		}
		status, err := s.callPublicAction(r.WithContext(withFormPage(r.Context(), call.Page)), plugin, call.Form.Action.GetId(), call.Path, call.Body)
		if err != nil {
			return nil, err
		}
		if status >= 300 {
			return nil, apperr.BadRequest("the form could not be sent; please check what you entered")
		}
		return map[string]any{"message": call.Done}, nil
	})
	// action: core.plugins.sdk.confirm.get (the texts of a confirmation page of an SDK plugin)
	s.handle("GET /api/v1/plugins/confirm/{plugin}/{name}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		page, err := s.confirmPage(r)
		if err != nil {
			return nil, err
		}
		lang := requestLanguage(r, identity.From(r.Context()))
		d := page.Def
		return map[string]any{"title": localText(d.GetTitle().GetText(), lang), "text": localText(d.GetText().GetText(), lang),
			"button": localText(d.GetButton().GetText(), lang)}, nil
	})
	// action: core.plugins.sdk.confirm.post (confirm a link of an SDK plugin: guests too)
	s.handle("POST /api/v1/plugins/confirm/{plugin}/{name}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		page, err := s.confirmPage(r)
		if err != nil {
			return nil, err
		}
		if err := s.publicFormLimit(w, r, ""); err != nil {
			return nil, err
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		var in struct {
			Token string `json:"token"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if !confirmTokenRe.MatchString(in.Token) {
			return nil, apperr.BadRequest("the link is not complete")
		}
		body, _ := json.Marshal(map[string]string{"token": in.Token})
		status, err := s.callPublicAction(r, page.Plugin, page.Action.GetId(), page.Action.GetPath(), body)
		if err != nil {
			return nil, err
		}
		lang := requestLanguage(r, identity.From(r.Context()))
		if status >= 300 {
			return map[string]any{"confirmed": false, "message": localText(page.Def.GetFailed().GetText(), lang)}, nil
		}
		return map[string]any{"confirmed": true, "message": localText(page.Def.GetDone().GetText(), lang)}, nil
	})
}

// confirmPage finds the confirmation page of the request among the usable
// plugins.
func (s *Server) confirmPage(r *http.Request) (*sdkplugins.ConfirmPage, error) {
	if s.app.Instance == nil {
		return nil, apperr.NotFound("page")
	}
	for _, p := range s.app.Instance.SDK.ConfirmPages() {
		if p.Plugin == r.PathValue("plugin") && p.Def.GetName() == r.PathValue("name") && p.Action != nil {
			return &p, nil
		}
	}
	return nil, apperr.NotFound("page")
}

// publicFormLimit counts an attempt: per address (IPv6 by its /64
// network) and, for a form, per form for all addresses together.
func (s *Server) publicFormLimit(w http.ResponseWriter, r *http.Request, form string) error {
	c := s.app.Config.Get()
	now := time.Now()
	perAddr := float64(limits.Value(c, limits.SDKPublicFormHour))
	ok, wait := s.publicForms.take("a:"+auth.LimitAddr(s.clientIP(r)), perAddr/3600, int(perAddr), now)
	if ok && form != "" {
		perForm := float64(limits.Value(c, limits.SDKPublicFormsHour))
		ok, wait = s.publicForms.take("f:"+form, perForm/3600, int(perForm), now)
	}
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
		return &apperr.Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Msg: "too many requests; please try again later"}
	}
	return nil
}

// publicViewLimit counts a guest's request for a public view of a plugin
// per address (IPv6 by its /64 network).
func (s *Server) publicViewLimit(w http.ResponseWriter, r *http.Request) error {
	per := float64(limits.Value(s.app.Config.Get(), limits.SDKPublicViewHour))
	if ok, wait := s.publicForms.take("v:"+auth.LimitAddr(s.clientIP(r)), per/3600, int(per), time.Now()); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
		return &apperr.Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Msg: "too many requests; please try again later"}
	}
	return nil
}

// callPublicAction calls the public action id of a plugin with a POST to
// path and body, through the checks of every call (forwardMatched), and
// returns the status of the plugin's answer; its body is dropped.
func (s *Server) callPublicAction(r *http.Request, plugin, id, path string, body []byte) (int, error) {
	m := s.app.Instance.SDK
	mt, err := m.Find(r.Context(), plugin, http.MethodPost, path)
	switch {
	case errors.Is(err, sdkplugins.ErrNotRunning):
		return 0, &apperr.Error{Status: http.StatusServiceUnavailable, Code: "plugin_unavailable", Msg: "the plugin does not run"}
	case err != nil || mt.Action.GetId() != id || !mt.Action.GetPublic():
		// the manifest check makes this impossible; never call another action
		return 0, apperr.NotFound("form")
	}
	in := r.Clone(r.Context())
	in.Method = http.MethodPost
	in.URL = &url.URL{Path: "/api/v1/x/" + plugin + "/" + path}
	in.RequestURI = in.URL.Path
	in.Header = r.Header.Clone()
	in.Header.Set("Content-Type", "application/json")
	in.Body = io.NopCloser(bytes.NewReader(body))
	in.ContentLength = int64(len(body))
	in.SetPathValue("plugin", plugin)
	in.SetPathValue("path", path)
	out := &statusOnly{header: http.Header{}}
	if err := s.forwardMatched(out, in, m, mt); err != nil {
		var ae *apperr.Error
		if errors.As(err, &ae) && ae.Status < 500 {
			// the request did not fit the action (for example its schema)
			return http.StatusBadRequest, nil
		}
		return 0, err
	}
	if out.status == 0 {
		out.status = http.StatusOK
	}
	if out.status >= 500 {
		return 0, &apperr.Error{Status: http.StatusBadGateway, Code: "plugin_unavailable", Msg: "the plugin did not answer"}
	}
	return out.status, nil
}

// statusOnly keeps the status of a plugin's answer and drops the rest.
type statusOnly struct {
	header http.Header
	status int
}

func (s *statusOnly) Header() http.Header { return s.header }

func (s *statusOnly) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
}

func (s *statusOnly) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return len(b), nil
}

// localText is a text of a manifest in lang, or in English.
func localText(m map[string]string, lang string) string {
	if t := m[lang]; t != "" {
		return t
	}
	return m["en"]
}

// formPageKey carries the page of a public form to the call of its action.
type formPageKey struct{}

func withFormPage(ctx context.Context, p *pluginv1.FormPage) context.Context {
	return context.WithValue(ctx, formPageKey{}, p)
}

// formPageOf is the page of a public form of the request (nil elsewhere).
func formPageOf(ctx context.Context) *pluginv1.FormPage {
	p, _ := ctx.Value(formPageKey{}).(*pluginv1.FormPage)
	return p
}
