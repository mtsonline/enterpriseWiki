package server_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestLoginLimitIPv6 (security review N2): failed sign-ins from different
// addresses of one IPv6 /64 network count together; another network has
// its own count.
func TestLoginLimitIPv6(t *testing.T) {
	e := setup(t)
	if err := e.app.Config.UpdateTrusted(func(c *config.Config) error { c.Server.TrustedProxies = []string{"127.0.0.1"}; return nil }); err != nil {
		t.Fatal(err)
	}
	login := func(from string, i int) int {
		body := fmt.Sprintf(`{"username":"nobody%d","password":"wrong-password"}`, i)
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/auth/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "ewiki")
		req.Header.Set("X-Forwarded-For", from)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	limited := false
	for i := 0; i < 40 && !limited; i++ {
		// a new address of the same /64 every time
		limited = login(fmt.Sprintf("2001:db8:1:2::%x", i+1), i) == 429
	}
	if !limited {
		t.Fatal("40 failed sign-ins from one /64 network were not limited")
	}
	if code := login("2001:db8:1:3::1", 99); code == 429 {
		t.Fatal("another /64 network is limited too")
	}
}
