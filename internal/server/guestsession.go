package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
	"sync"
)

// The session of a guest (cookie ewiki_guest): set only when a guest opens
// a list from a source of an SDK plugin that is read through the
// connection of the wiki, so the list can be kept for this guest alone and
// counted against the guests' limits (decision of the project owner of
// 16.12.2026). It is technically necessary for that and holds nothing but
// a random value; the wiki keeps only its hash. It lives one day.
const (
	guestCookie    = "ewiki_guest"
	guestCookieAge = 24 * 60 * 60
)

var guestValueRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// guestSession returns a function that gives the hash of the guest's
// session, setting the cookie on w the first time it is asked when the
// request has none (or one that is not ours).
func (s *Server) guestSession(w http.ResponseWriter, r *http.Request) func() string {
	return sync.OnceValue(func() string {
		if c, err := r.Cookie(guestCookie); err == nil && guestValueRe.MatchString(c.Value) {
			return guestHash(c.Value)
		}
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return ""
		}
		v := hex.EncodeToString(b)
		// #nosec G124 -- HttpOnly, SameSite=Lax; Secure as configured
		http.SetCookie(w, &http.Cookie{Name: guestCookie, Value: v, Path: "/", MaxAge: guestCookieAge, HttpOnly: true,
			Secure: s.app.Config.Get().Server.SecureCookies, SameSite: http.SameSiteLaxMode})
		return guestHash(v)
	})
}

// guestHash is what the wiki keeps of a guest's session.
func guestHash(v string) string {
	sum := sha256.Sum256([]byte("ewiki-guest:" + v))
	return hex.EncodeToString(sum[:])
}
