package server

import (
	"io"
	"net/http"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routesMailUnsubscribe registers leaving list mail of an SDK plugin in
// one click (mail/unsubscribe.go): the path names the plugin, the
// plugin's number of the subscription and the wiki's mark of both. The
// address is in each message (List-Unsubscribe and the link in the text).
// It is authenticated by its mark alone: sessions and keys never count,
// and the POST of a mail program (RFC 8058) carries no CSRF header, so the
// route is declared signed. A GET changes nothing (mail scanners open
// links): a browser is sent to the page with the button.
func (s *Server) routesMailUnsubscribe() {
	signed := func(pattern string) string {
		h.RecordRoute(pattern)
		h.RegisterSigned(pattern)
		return pattern
	}
	s.app.Mux.HandleFunc(signed(
		// action: core.mail.unsubscribe.show
		"GET /api/v1/mail/unsubscribe/{plugin}/{sub}/{mark}"), func(w http.ResponseWriter, r *http.Request) {
		plugin, sub, err := s.unsubscribeTarget(r)
		if err != nil {
			h.WriteError(w, r, err)
			return
		}
		if r.Header.Get(csrfHeader) != csrfValue && strings.Contains(r.Header.Get("Accept"), "text/html") {
			// opened from a mail program: the page asks before leaving
			http.Redirect(w, r, "/app/unsubscribe/"+strings.TrimPrefix(r.URL.Path, "/api/v1/mail/unsubscribe/"), http.StatusSeeOther)
			return
		}
		h.JSON(func(http.ResponseWriter, *http.Request) (any, error) {
			left, err := s.app.ListLeft(r.Context(), plugin, sub)
			return map[string]any{"plugin": plugin, "name": s.sdkPluginName(plugin), "left": left}, err
		})(w, r)
	})
	s.app.Mux.HandleFunc(signed(
		// action: core.mail.unsubscribe
		"POST /api/v1/mail/unsubscribe/{plugin}/{sub}/{mark}"), h.JSON(func(w http.ResponseWriter, r *http.Request) (any, error) {
		plugin, sub, err := s.unsubscribeTarget(r)
		if err != nil {
			return nil, err
		}
		// the body of a one-click POST ("List-Unsubscribe=One-Click") says
		// nothing more than the address; read a little and ignore it
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1024))
		if err := s.app.LeaveList(r.Context(), plugin, sub); err != nil {
			return nil, err
		}
		return map[string]any{"plugin": plugin, "name": s.sdkPluginName(plugin), "left": true}, nil
	}))
}

// unsubscribeTarget checks the mark of an unsubscribe address. A wrong
// one answers like an unknown address.
func (s *Server) unsubscribeTarget(r *http.Request) (string, int64, error) {
	plugin := r.PathValue("plugin")
	sub, err := h.PathID(r, "sub")
	if err != nil {
		return "", 0, apperr.NotFound("address")
	}
	ok, err := s.app.Mail.CheckUnsubscribe(r.Context(), plugin, sub, r.PathValue("mark"))
	if err != nil {
		return "", 0, err
	}
	if !ok {
		return "", 0, apperr.NotFound("address")
	}
	return plugin, sub, nil
}

// sdkPluginName is the name of an SDK plugin per language, for the page
// of leaving its list mail (empty if the plugin is gone).
func (s *Server) sdkPluginName(id string) map[string]string {
	if s.app.Instance != nil && s.app.Instance.SDK != nil {
		for _, p := range s.app.Instance.SDK.List() {
			if p.ID == id && p.Name != nil {
				return p.Name
			}
		}
	}
	return map[string]string{}
}
