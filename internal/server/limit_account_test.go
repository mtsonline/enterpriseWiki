package server_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestLoginLimitAccount (security review N3): the user name, the alias,
// "name@provider" and a confirmed address of one account share one count
// of failed sign-ins; another account keeps its own.
func TestLoginLimitAccount(t *testing.T) {
	// the lock of the account itself would hide the limit
	e := setupWith(t, func(c *config.Config) { c.Auth.MaxLoginFails = 1000 })
	ctx := t.Context()
	bea, err := e.app.Auth.CreateLocalUserUnchecked(ctx, auth.NewUser{Username: "bea", Password: "bea-password-123", DisplayName: "Bea"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Auth.CreateLocalUserUnchecked(ctx, auth.NewUser{Username: "cleo", Password: "cleo-password-123", DisplayName: "Cleo"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE users SET alias='bee' WHERE id=$1`, bea.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO user_emails (user_id, email, verified) VALUES ($1, 'bea.other@example.com', true)`, bea.ID); err != nil {
		t.Fatal(err)
	}
	login := func(name string) int {
		body := fmt.Sprintf(`{"username":%q,"password":"wrong-password"}`, name)
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/auth/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "ewiki")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	names := []string{"bea", "BEE", "bea@local", "Bea.Other@example.com"}
	limited := false
	// 6 tries of each form: below the limit for each one alone
	for i := 0; i < 24 && !limited; i++ {
		limited = login(names[i%len(names)]) == 429
	}
	if !limited {
		t.Fatal("24 failed sign-ins with the names of one account were not limited")
	}
	if code := login("cleo"); code == 429 {
		t.Fatal("another account is limited too")
	}
}
