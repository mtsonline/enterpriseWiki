package server

// Changes asked for in chat, confirmed or refused in the wiki
// (internal/app/chatconfirm.go). Confirming runs the action through the
// whole API, as a request of the person who confirms: sign-in, rights,
// checks, a fresh sign-in and the audit are those of every request.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// maxChatAnswer bounds the answer of a confirmed action kept for the
// person.
const maxChatAnswer = 64 << 10

func (s *Server) routesChatConfirm() {
	// action: core.me.confirmations.list (the open changes asked for in chat)
	s.handle("GET /api/v1/me/confirmations", func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := s.app.ChatConfirmations(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"confirmations": list}, nil
	})
	// action: core.me.confirmations.get (one open change, by the code of its address)
	s.handle("GET /api/v1/me/confirmations/{code}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.app.ChatConfirmation(r.Context(), r.PathValue("code"))
	})
	// action: core.me.confirmations.refuse (refuse a change asked for in chat)
	s.handle("POST /api/v1/me/confirmations/{code}/refuse", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return h.NoContent{}, s.app.RefuseChatConfirmation(r.Context(), r.PathValue("code"))
	})
	// action: core.me.confirmations.confirm (confirm a change asked for in chat: the wiki carries it out)
	s.handle("POST /api/v1/me/confirmations/{code}/confirm", func(w http.ResponseWriter, r *http.Request) (any, error) {
		c, err := s.app.StartChatConfirmation(r.Context(), r.PathValue("code"))
		if err != nil {
			return nil, err
		}
		var body []byte
		if c.Body != nil {
			if body, err = json.Marshal(c.Body); err != nil {
				return nil, err
			}
		}
		// the same request as the person's own: its context (who is
		// signed in, how and when) and its headers (session, origin)
		inner := r.Clone(r.Context())
		inner.Method, inner.RequestURI = c.Method, ""
		inner.URL.Path, inner.URL.RawPath, inner.URL.RawQuery = c.Path, "", ""
		inner.Body = io.NopCloser(bytes.NewReader(body))
		inner.ContentLength = int64(len(body))
		inner.Header.Set("Content-Type", "application/json")
		inner.Header.Del("Content-Length")
		rec := httptest.NewRecorder()
		s.handler.ServeHTTP(rec, inner)
		again := rec.Code == http.StatusForbidden && errorCode(rec.Body.Bytes()) == "reauth_required"
		if err := s.app.EndChatConfirmation(r.Context(), c.ID, rec.Code, again); err != nil {
			return nil, err
		}
		if again {
			return nil, &apperr.Error{Status: http.StatusForbidden, Code: "reauth_required", Msg: "please sign in again to make this change"}
		}
		answer := rec.Body.Bytes()
		if len(answer) > maxChatAnswer || !json.Valid(answer) {
			answer = nil
		}
		return map[string]any{"status": rec.Code, "ok": rec.Code >= 200 && rec.Code < 300, "answer": json.RawMessage(nonEmptyJSON(answer))}, nil
	})
}

// errorCode reads the code of an error answer of the API.
func errorCode(b []byte) string {
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &e)
	return e.Error.Code
}

func nonEmptyJSON(b []byte) []byte {
	if len(bytes.TrimSpace(b)) == 0 {
		return []byte("null")
	}
	return b
}
