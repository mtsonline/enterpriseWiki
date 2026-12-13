package server_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/signature"
)

// TestRealTSA (key management, concept 4.7): the checkpoints of the key
// log are stamped by a real time-stamping authority after RFC 3161 (OpenSSL,
// tests/keystores/tsa.sh). While the authority's CA is not trusted, no stamp
// is stored and the attempt shows its error; once the CA is on the trust
// list "time-stamping authorities" (through a request), every checkpoint
// gets a stamp, the check of the log verifies them, and a stamp cannot be
// changed afterwards.
func TestRealTSA(t *testing.T) {
	tsaURL := os.Getenv("EWIKI_TEST_TSA_URL")
	if tsaURL == "" {
		t.Skip("EWIKI_TEST_TSA_URL not set (tests/keystores/tsa.sh)")
	}
	caPEM, err := os.ReadFile(os.Getenv("EWIKI_TEST_TSA_CA"))
	if err != nil {
		t.Fatal(err)
	}
	e := setup(t)
	ctx := context.Background()
	origin := passkeyEnv(t, e)
	admin := e.client()
	admin.login("admin", adminPW)
	pw := "Passw0rd!Passw0rd"
	var u, role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "keeper", "password": pw, "display_name": "keeper", "email": "keeper@example.com"}, &u, 201)
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keys keeper", "permissions": []string{"core.keys.manage"}}, &role, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	kc := e.client()
	kc.login("keeper", pw)
	keeper := newKeyVoter(t, kc, origin)

	// two checkpoints to stamp
	checkpoint := func() {
		t.Helper()
		if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
			if err := keys.AppendLog(ctx, tx, "test", "core/test", map[string]any{"n": 1}); err != nil {
				return err
			}
			_, err := e.app.KeyStore.Checkpoint(ctx, tx, signature.SealKey)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	checkpoint()
	type status struct {
		URL       string `json:"tsa_url"`
		Anchored  int    `json:"anchored"`
		Pending   int    `json:"pending"`
		LastError string `json:"last_error"`
	}
	var st status
	// a viewer may not set the authority; a bad address is refused
	kc.must("PUT", "/api/v1/admin/keys/log/anchor", map[string]any{"tsa_url": "ftp://tsa.example.com/"}, nil, 400)
	kc.must("PUT", "/api/v1/admin/keys/log/anchor", map[string]any{"tsa_url": tsaURL}, &st, 200)
	if st.URL != tsaURL || st.Pending == 0 {
		t.Fatalf("status after setting: %+v", st)
	}
	// the CA is not trusted: nothing stored, the error shown
	kc.must("POST", "/api/v1/admin/keys/log/anchor/run", nil, &st, 200)
	if st.Anchored != 0 || !strings.Contains(st.LastError, "tsa:") {
		t.Fatalf("stamps of an authority that is not trusted: %+v", st)
	}
	// the CA on the trust list: every checkpoint stamped
	r := keeper.request(t, "core.keys.trust.core.keys.tsa", map[string]any{"add": string(caPEM)})
	if code, after := keeper.vote(t, r.ID, "confirm"); code != 200 || after.State != "done" {
		t.Fatalf("adding the authority: %d %+v", code, after)
	}
	checkpoint()
	st = status{} // last_error is left out when empty
	kc.must("POST", "/api/v1/admin/keys/log/anchor/run", nil, &st, 200)
	if st.Pending != 0 || st.Anchored < 2 || st.LastError != "" {
		t.Fatalf("stamps with the authority trusted: %+v", st)
	}
	var check struct {
		OK      bool `json:"ok"`
		Anchors struct {
			Checked int    `json:"checked"`
			Problem string `json:"problem"`
		} `json:"anchors"`
	}
	kc.must("GET", "/api/v1/admin/keys/log/verify", nil, &check, 200)
	if !check.OK || check.Anchors.Checked != st.Anchored || check.Anchors.Problem != "" {
		t.Fatalf("check of the stamps: %+v", check)
	}
	// a stamp covers exactly its checkpoint
	var token []byte
	if err := e.app.DB.QueryRow(ctx, `SELECT token FROM key_log_anchors ORDER BY seq LIMIT 1`).Scan(&token); err != nil {
		t.Fatal(err)
	}
	pool, err := e.app.TSAPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.VerifyTimeStamp(token, make([]byte, 32), nil, pool); err == nil {
		t.Fatal("a stamp verifies for another digest")
	}
	// a stamp is never changed
	if _, err := e.app.DB.Exec(ctx, `UPDATE key_log_anchors SET token='\x00'`); err == nil {
		t.Fatal("a stamp was changed")
	}
	// without the CA on the list the stored stamps no longer verify
	var fp string
	if err := e.app.DB.QueryRow(ctx, `SELECT fingerprint FROM key_trust_anchors WHERE purpose='core.keys.tsa'`).Scan(&fp); err != nil {
		t.Fatal(err)
	}
	r = keeper.request(t, "core.keys.trust.core.keys.tsa", map[string]any{"remove": fp})
	keeper.vote(t, r.ID, "confirm")
	kc.must("GET", "/api/v1/admin/keys/log/verify", nil, &check, 200)
	if check.Anchors.Problem == "" {
		t.Fatal("stamps of an authority no longer trusted verify")
	}
}
