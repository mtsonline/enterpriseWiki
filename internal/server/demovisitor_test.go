package server_test

import (
	"fmt"
	"sync"
	"testing"
)

// TestDemoVisitor: the demo creates on request an account "demo" with the
// password "demo" (decision of the project owner, 03.12.2026). It works in
// the demo area like an editor, but nothing of the account itself can be
// changed, its sessions are not shown, failed sign-ins never lock it, and
// it goes with the demo.
func TestDemoVisitor(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	guest := e.client()
	var hint map[string]string
	hint = nil
	guest.must("GET", "/api/v1/auth/demo-visitor", nil, &hint, 200)
	if len(hint) != 0 {
		t.Fatalf("no demo, no hint: %v", hint)
	}
	// without the option: no visitor
	admin.must("POST", "/api/v1/admin/demo", nil, nil, 200)
	hint = nil
	guest.must("GET", "/api/v1/auth/demo-visitor", nil, &hint, 200)
	if len(hint) != 0 {
		t.Fatalf("demo without visitor: %v", hint)
	}
	admin.must("DELETE", "/api/v1/admin/demo", nil, nil, 204)
	admin.must("POST", "/api/v1/admin/demo", map[string]any{"visitor": true}, nil, 200)
	hint = nil
	guest.must("GET", "/api/v1/auth/demo-visitor", nil, &hint, 200)
	if hint["username"] != "demo" || hint["password"] != "demo" {
		t.Fatalf("hint: %v", hint)
	}

	v := e.client()
	// failed sign-ins never lock the account (its password is known to all)
	for i := 0; i < 15; i++ {
		v.must("POST", "/api/v1/auth/login", map[string]string{"username": "demo", "password": fmt.Sprint("wrong", i)}, nil, 401)
	}
	v.login("demo", "demo")
	// it works in the demo area
	var cats []struct {
		ID     int64             `json:"id"`
		Titles map[string]string `json:"titles"`
	}
	v.must("GET", "/api/v1/categories?parent=0", nil, &cats, 200)
	var root int64
	for _, c := range cats {
		if c.Titles["en"] == "Demo: Enterprise Wiki" {
			root = c.ID
		}
	}
	if root == 0 {
		t.Fatalf("the demo area is not visible: %+v", cats)
	}
	v.must("POST", "/api/v1/elements", map[string]any{"category_id": root, "type": "core.html", "title": "Visitor page", "body": map[string]string{"format": "html", "source": "<p>hi</p>"}}, nil, 201)
	// nothing of the account itself
	refused := []struct {
		method, path string
		body         any
	}{
		{"PUT", "/api/v1/me/password", map[string]string{"current": "demo", "new": "Another-Passw0rd!"}},
		{"PUT", "/api/v1/me/profile", map[string]any{"job_title": "x"}},
		{"PUT", "/api/v1/me", map[string]any{"display_name": "Changed"}},
		{"PUT", "/api/v1/me/alias", map[string]any{"alias": "visitor"}},
		{"POST", "/api/v1/me/emails", map[string]any{"email": "visitor@example.com"}},
		{"POST", "/api/v1/me/api-keys", map[string]any{"name": "k"}},
		{"POST", "/api/v1/me/ssh-keys", map[string]any{"name": "k", "public_key": "ssh-ed25519 AAAA"}},
		{"POST", "/api/v1/me/feed-keys", map[string]any{"name": "k"}},
		{"POST", "/api/v1/me/mfa/totp/begin", nil},
		{"DELETE", "/api/v1/me/identities", nil},
		{"DELETE", "/api/v1/me/sessions", nil},
		{"GET", "/api/v1/me/sessions", nil},
		{"PUT", "/api/v1/me/notifications", map[string]any{}},
		{"DELETE", "/api/v1/x/mfa.webauthn/credentials/1", nil},
	}
	for _, x := range refused {
		if c := v.do(x.method, x.path, x.body, nil); c != 403 {
			t.Errorf("%s %s: %d, want 403", x.method, x.path, c)
		}
	}
	// what is shared and harmless stays possible
	if c := v.do("POST", "/api/v1/me/inbox/read", map[string]any{}, nil); c == 403 {
		t.Errorf("inbox: %d", c)
	}
	v.must("GET", "/api/v1/auth/me", nil, nil, 200)
	// the account is still as it was: the password "demo" works
	v2 := e.client()
	v2.login("demo", "demo")

	// it goes with the demo
	admin.must("DELETE", "/api/v1/admin/demo", nil, nil, 204)
	hint = nil
	guest.must("GET", "/api/v1/auth/demo-visitor", nil, &hint, 200)
	if len(hint) != 0 {
		t.Fatalf("hint after the demo: %v", hint)
	}
	e.client().must("POST", "/api/v1/auth/login", map[string]string{"username": "demo", "password": "demo"}, nil, 401)
	var n int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE username='demo'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("account left: %d %v", n, err)
	}

	// a person called "demo" already there: the demo goes on without the visitor
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "demo", "password": "Passw0rd!Passw0rd"}, nil, 201)
	var st struct {
		Skipped []string `json:"skipped"`
	}
	admin.must("POST", "/api/v1/admin/demo", map[string]any{"visitor": true}, &st, 200)
	if len(st.Skipped) == 0 || st.Skipped[len(st.Skipped)-1] != "visitor" {
		t.Fatalf("skipped: %v", st.Skipped)
	}
	hint = nil
	guest.must("GET", "/api/v1/auth/demo-visitor", nil, &hint, 200)
	if len(hint) != 0 {
		t.Fatalf("a real account is never shown: %v", hint)
	}
	admin.must("DELETE", "/api/v1/admin/demo", nil, nil, 204)
	e.client().login("demo", "Passw0rd!Passw0rd") // the real account stays
}

// TestDemoRebuild: the demo is built anew by hand or every day at a set
// time: what visitors changed is gone, the visitor account stays, once a
// day only, and never with more rights than the administrator who created
// the demo has now.
func TestDemoRebuild(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/demo/rebuild", nil, nil, 400) // not installed
	admin.must("PUT", "/api/v1/admin/demo/settings", map[string]string{"rebuild_at": "25:00"}, nil, 400)
	admin.must("PUT", "/api/v1/admin/demo/settings", map[string]string{"rebuild_at": "7:5"}, nil, 400)
	admin.must("POST", "/api/v1/admin/demo", map[string]any{"visitor": true}, nil, 200)
	v := e.client()
	v.login("demo", "demo")
	var cats []struct {
		ID     int64             `json:"id"`
		Titles map[string]string `json:"titles"`
	}
	v.must("GET", "/api/v1/categories?parent=0", nil, &cats, 200)
	var root int64
	for _, c := range cats {
		if c.Titles["en"] == "Demo: Enterprise Wiki" {
			root = c.ID
		}
	}
	var page struct {
		ID int64 `json:"id"`
	}
	v.must("POST", "/api/v1/elements", map[string]any{"category_id": root, "type": "core.html", "title": "Scribble", "body": map[string]string{"format": "html", "source": "<p>x</p>"}}, &page, 201)
	var st struct {
		Installed bool `json:"installed"`
		Visitor   bool `json:"visitor"`
	}
	admin.must("POST", "/api/v1/admin/demo/rebuild", nil, &st, 200)
	if !st.Installed || !st.Visitor {
		t.Fatalf("after the rebuild: %+v", st)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, nil, 404)
	e.client().login("demo", "demo")

	// rebuilds at the same time (by hand while the daily one runs, two
	// nodes) wait for each other: one demo afterwards, with its visitor
	// account (a bug found by the browser test: the visitor was lost)
	if _, err := e.app.DB.Exec(t.Context(), `DELETE FROM demo_rebuilds`); err != nil {
		t.Fatal(err)
	}
	admin.must("PUT", "/api/v1/admin/demo/settings", map[string]string{"rebuild_at": "00:00"}, nil, 200)
	var wg sync.WaitGroup
	codes := make([]int, 3)
	for i := range 2 {
		wg.Go(func() { codes[i], _ = admin.send("POST", "/api/v1/admin/demo/rebuild", nil) })
	}
	var jobErr error
	wg.Go(func() { jobErr = e.app.Workers.RunOnce(t.Context(), "demo.rebuild"); codes[2] = 200 })
	wg.Wait()
	if jobErr != nil || codes[0] != 200 || codes[1] != 200 {
		t.Fatalf("rebuilds at the same time: %v %v", codes, jobErr)
	}
	admin.must("GET", "/api/v1/admin/demo", nil, &st, 200)
	if !st.Installed || !st.Visitor {
		t.Fatalf("after rebuilds at the same time: %+v", st)
	}
	// while a rebuild holds the lock, the status says busy
	conn, err := e.app.DB.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(t.Context(), `SELECT pg_advisory_lock(hashtext($1))`, "ewiki.demo:"+e.app.Site); err != nil {
		t.Fatal(err)
	}
	var busy struct {
		Busy bool `json:"busy"`
	}
	admin.must("GET", "/api/v1/admin/demo", nil, &busy, 200)
	_, _ = conn.Exec(t.Context(), `SELECT pg_advisory_unlock(hashtext($1))`, "ewiki.demo:"+e.app.Site)
	conn.Release()
	if !busy.Busy {
		t.Fatal("the status does not say busy during a rebuild")
	}
	admin.must("GET", "/api/v1/admin/demo", nil, &busy, 200)
	if busy.Busy {
		t.Fatal("still busy after the rebuild")
	}
	var roots int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM demo_objects WHERE kind='creator'`).Scan(&roots); err != nil || roots != 1 {
		t.Fatalf("one demo: %d creators, %v", roots, err)
	}
	e.client().login("demo", "demo")
	admin.must("PUT", "/api/v1/admin/demo/settings", map[string]string{"rebuild_at": ""}, nil, 200)
	if _, err := e.app.DB.Exec(t.Context(), `DELETE FROM demo_rebuilds`); err != nil {
		t.Fatal(err)
	}

	// every day at a time: once a day
	admin.must("PUT", "/api/v1/admin/demo/settings", map[string]string{"rebuild_at": "00:00"}, nil, 200)
	if got := e.app.Config.Get().Demo.RebuildAt; got != "00:00" {
		t.Fatalf("setting: %q", got)
	}
	firstObject := func() string {
		t.Helper()
		var ref string
		if err := e.app.DB.QueryRow(t.Context(), `SELECT ref FROM demo_objects WHERE kind='root' OR kind='category' ORDER BY seq LIMIT 1`).Scan(&ref); err != nil {
			t.Fatalf("the first object of the demo: %v", err) // an empty answer would look like a rebuild
		}
		return ref
	}
	before := firstObject()
	if err := e.app.Workers.RunOnce(t.Context(), "demo.rebuild"); err != nil {
		t.Fatal(err)
	}
	once := firstObject()
	if once == before {
		t.Fatal("the daily rebuild did not run")
	}
	if err := e.app.Workers.RunOnce(t.Context(), "demo.rebuild"); err != nil {
		t.Fatal(err)
	}
	if firstObject() != once {
		t.Fatal("the daily rebuild ran twice the same day")
	}
	// the administrator who created it is no administrator any more: no rebuild
	var other struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "boss", "password": "Passw0rd!Passw0rd"}, &other, 201)
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE demo_objects SET ref=$1 WHERE kind='creator'`, fmt.Sprint(other.ID)); err != nil {
		t.Fatal(err)
	}
	admin.must("POST", "/api/v1/admin/demo/rebuild", nil, nil, 400)
	admin.must("PUT", "/api/v1/admin/demo/settings", map[string]string{"rebuild_at": ""}, nil, 200)
	admin.must("DELETE", "/api/v1/admin/demo", nil, nil, 204)
}
