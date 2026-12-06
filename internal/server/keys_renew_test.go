package server_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/keys"
)

// TestKeyRenewal: renewing a key (K2a) makes a new version that signs from
// then on; the old one is retired and still verifies what it signed. Only
// with core.keys.manage, only keys whose renewal is registered, and only
// through a confirmed request (K3b, TestKeyApprovals).
func TestKeyRenewal(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	st := e.app.KeyStore
	var first *keys.Stored
	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		var err error
		first, err = st.EnsureHybrid(ctx, tx, "core", "core/seal", "keys.purpose.seal")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sig, err := st.SignHybrid(ctx, e.app.DB, "core", first, []byte("evidence"), "test")
	if err != nil {
		t.Fatal(err)
	}
	origin := passkeyEnv(t, e)
	admin := e.client()
	admin.login("admin", adminPW)
	pw := "Passw0rd!Passw0rd"
	clients := map[string]*client{}
	for n, key := range map[string]string{"viewer": "core.keys.view", "keeper": "core.keys.manage"} {
		var u, role struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keys " + n, "permissions": []string{key}}, &role, 201)
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		clients[n] = e.client()
		clients[n].login(n, pw)
	}
	var inv struct {
		Items []struct {
			ID        string  `json:"id"`
			Renewable bool    `json:"renewable"`
			Retired   *string `json:"retired"`
		} `json:"items"`
	}
	clients["keeper"].must("GET", "/api/v1/admin/keys", nil, &inv, 200)
	found := false
	for _, it := range inv.Items {
		if it.ID == "core/seal@1" {
			found = it.Renewable
		}
		if it.ID == "core/vault" && it.Renewable {
			t.Fatal("a key without a registered renewal is offered for renewal")
		}
	}
	if !found {
		t.Fatalf("the seal is not offered for renewal: %+v", inv.Items)
	}
	renew := func(cl *client, name string) int {
		return cl.do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.keys.renew", "params": map[string]any{"name": name}}, nil)
	}
	if code := renew(clients["viewer"], "core/seal"); code != 403 {
		t.Fatalf("renewing with view only: %d", code)
	}
	if code := renew(clients["keeper"], "core/vault"); code != 400 {
		t.Fatalf("renewing a key without a registered renewal: %d", code)
	}
	newKeyVoter(t, clients["keeper"], origin).renewSeal(t)
	cur, err := st.Current(ctx, e.app.DB, "core/seal")
	if err != nil || cur.Version != 2 {
		t.Fatalf("current version after the renewal: %+v %v", cur, err)
	}
	vs, err := st.Versions(ctx, e.app.DB, "core/seal")
	if err != nil || len(vs) != 2 || vs[0].Retired == nil || vs[1].Retired != nil {
		t.Fatalf("versions: %+v %v", vs, err)
	}
	// the old version only verifies
	if _, err := st.SignHybrid(ctx, e.app.DB, "core", &vs[0], []byte("x"), "test"); err == nil {
		t.Fatal("a retired version still signs")
	}
	if ed, ml := keys.VerifyHybrid(vs[0].Algorithm, vs[0].Public, []byte("evidence"), sig, "test"); !ed || !ml {
		t.Fatal("the retired version no longer verifies what it signed")
	}
	if _, err := st.SignHybrid(ctx, e.app.DB, "core", cur, []byte("new"), "test"); err != nil {
		t.Fatalf("the new version does not sign: %v", err)
	}
}

// TestKeyExpiryWarnings: an entry of the key inventory that ends soon is
// announced 60, 30 and 7 days before and when it has ended, once each, to
// whoever manages keys – not to people who may only view them; a renewed
// key warns no more about its old version.
func TestKeyExpiryWarnings(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	st := e.app.KeyStore
	var k *keys.Stored
	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		var err error
		k, err = st.EnsureHybrid(ctx, tx, "core", "core/seal", "keys.purpose.seal")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	origin := passkeyEnv(t, e)
	admin := e.client()
	admin.login("admin", adminPW)
	ids := map[string]int64{}
	for n, key := range map[string]string{"viewer": "core.keys.view", "keeper": "core.keys.manage"} {
		var u, role struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Passw0rd!Passw0rd", "display_name": n, "email": n + "@example.com"}, &u, 201)
		admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keys " + n, "permissions": []string{key}}, &role, 201)
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		ids[n] = u.ID
	}
	warnings := func(who string) int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id=$1 AND kind='keys_expiry'`, ids[who]).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	run := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "keys.expiry"); err != nil {
			t.Fatal(err)
		}
	}
	setEnd := func(id int64, d string) {
		t.Helper()
		if _, err := e.app.DB.Exec(ctx, `UPDATE keys SET not_after = now() + $2::interval WHERE id=$1`, id, d); err != nil {
			t.Fatal(err)
		}
	}
	// 90 days: nothing yet; 20 days: the warning of 30 days, once
	setEnd(k.ID, "90 days")
	run()
	if warnings("keeper") != 0 {
		t.Fatal("a warning 90 days before the end")
	}
	setEnd(k.ID, "20 days")
	run()
	run()
	if warnings("keeper") != 1 || warnings("viewer") != 0 {
		t.Fatalf("warnings 20 days before: keeper %d, viewer %d", warnings("keeper"), warnings("viewer"))
	}
	// ended: one more
	setEnd(k.ID, "-1 day")
	run()
	if warnings("keeper") != 2 {
		t.Fatalf("warnings after the end: %d", warnings("keeper"))
	}
	// renewed: the old version is retired and warns no more
	newKeyVoter(t, admin, origin).renewSeal(t)
	if _, err := e.app.DB.Exec(ctx, `DELETE FROM key_warnings`); err != nil {
		t.Fatal(err)
	}
	run()
	if warnings("keeper") != 2 {
		t.Fatalf("a retired version warns: %d", warnings("keeper"))
	}
}

// TestKeyLog (K3a): events about keys land in a chained log that only
// grows; checkpoints seal it; the check finds a changed or missing entry.
func TestKeyLog(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	st := e.app.KeyStore
	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		_, err := st.EnsureHybrid(ctx, tx, "core", "core/seal", "keys.purpose.seal")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	origin := passkeyEnv(t, e)
	admin := e.client()
	admin.login("admin", adminPW)
	newKeyVoter(t, admin, origin).renewSeal(t)
	if err := e.app.Workers.RunOnce(ctx, "keys.log.checkpoint"); err != nil {
		t.Fatal(err)
	}
	var log []struct {
		Seq   int64  `json:"seq"`
		Event string `json:"event"`
		Key   string `json:"key"`
		Actor string `json:"actor"`
	}
	admin.must("GET", "/api/v1/admin/keys/log", nil, &log, 200)
	// newest first: the end of the request, the renewal it carried out,
	// the confirmation and the request itself; the seal was made first
	if len(log) < 5 || log[0].Event != "request_done" || log[1].Event != "renew" || log[1].Key != "core/seal@2" || log[1].Actor == "system" ||
		log[2].Event != "vote" || log[3].Event != "request" || log[len(log)-1].Event != "create" {
		t.Fatalf("key log: %+v", log)
	}
	type check struct {
		OK          bool   `json:"ok"`
		Entries     int64  `json:"entries"`
		Checkpoints int    `json:"checkpoints"`
		Problem     string `json:"problem"`
		At          int64  `json:"at"`
	}
	verify := func() check {
		t.Helper()
		var c check
		admin.must("GET", "/api/v1/admin/keys/log/verify", nil, &c, 200)
		return c
	}
	if c := verify(); !c.OK || c.Checkpoints != 1 || c.Entries != int64(len(log)) {
		t.Fatalf("a sound log: %+v", c)
	}
	// it only grows
	if _, err := e.app.DB.Exec(ctx, `UPDATE key_log SET actor='mallory' WHERE seq=1`); err == nil {
		t.Fatal("an entry of the key log was changed")
	}
	if _, err := e.app.DB.Exec(ctx, `DELETE FROM key_log WHERE seq=1`); err == nil {
		t.Fatal("an entry of the key log was deleted")
	}
	// someone with full access to the database goes around the rule: found
	if _, err := e.app.DB.Exec(ctx, `ALTER TABLE key_log DISABLE TRIGGER key_log_append_only; ALTER TABLE key_log_checkpoints DISABLE TRIGGER key_log_checkpoints_append_only; UPDATE key_log SET actor='mallory' WHERE seq=1`); err != nil {
		t.Fatal(err)
	}
	if c := verify(); c.OK || c.At != 1 {
		t.Fatalf("a changed entry: %+v", c)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE key_log SET actor=$1 WHERE seq=1`, log[len(log)-1].Actor); err != nil {
		t.Fatal(err)
	}
	if c := verify(); !c.OK {
		t.Fatalf("restored: %+v", c)
	}
	// a checkpoint whose seal does not fit
	if _, err := e.app.DB.Exec(ctx, `UPDATE key_log_checkpoints SET sig_mldsa = sha256(sig_mldsa)`); err != nil {
		t.Fatal(err)
	}
	if c := verify(); c.OK {
		t.Fatalf("a checkpoint with a wrong seal: %+v", c)
	}
	if _, err := e.app.DB.Exec(ctx, `DELETE FROM key_log_checkpoints`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `DELETE FROM key_log WHERE seq=1`); err != nil {
		t.Fatal(err)
	}
	if c := verify(); c.OK || c.At != 1 {
		t.Fatalf("a missing entry: %+v", c)
	}
}
