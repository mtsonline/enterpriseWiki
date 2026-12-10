package server_test

import (
	"net/http"
	"strings"
	"testing"
)

// TestCSRFInvalidCookie (security review N1): a planted, invalid session
// cookie (for example by a sister subdomain) does not skip the check of
// changing requests without a session: a sign-in without the header is
// refused like one without any cookie.
func TestCSRFInvalidCookie(t *testing.T) {
	e := setup(t)
	for name, cookie := range map[string]string{"no cookie": "", "invalid cookie": "garbage"} {
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"`+adminPW+`"}`))
		req.Header.Set("Content-Type", "text/plain")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "ewiki_session", Value: cookie})
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Errorf("%s: a sign-in without the header: %d, want 403", name, res.StatusCode)
		}
		for _, c := range res.Cookies() {
			if c.Name == "ewiki_session" && c.Value != "" {
				t.Errorf("%s: a session cookie was set", name)
			}
		}
	}
}
