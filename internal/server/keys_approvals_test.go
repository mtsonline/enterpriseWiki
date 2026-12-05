package server_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/server"
)

// keyRequest is a request for a critical key action as the API returns it.
type keyRequest struct {
	ID          int64      `json:"id"`
	Action      string     `json:"action"`
	State       string     `json:"state"`
	RequestedBy int64      `json:"requested_by"`
	Error       string     `json:"error"`
	ReadyAt     *time.Time `json:"ready_at"`
	Policy      struct {
		Approvals int `json:"approvals"`
		WaitHours int `json:"wait_hours"`
	} `json:"policy"`
	Votes []struct {
		UserID      int64  `json:"user_id"`
		Vote        string `json:"vote"`
		SignatureID int64  `json:"signature_id"`
	} `json:"votes"`
}

// keyVoter is a person with a passkey who votes on requests.
type keyVoter struct {
	c   *client
	key *authenticator
}

// passkeyEnv sets the relying party of passkeys to the test server.
func passkeyEnv(t *testing.T, e *env) string {
	t.Helper()
	origin := "http://localhost:" + mustPort(e.srv.URL)
	e.setPluginSettings(t, "mfa.webauthn", map[string]any{"rp_id": "localhost", "origins": []any{origin}})
	return origin
}

// newKeyVoter gives the signed-in client c a passkey.
func newKeyVoter(t *testing.T, c *client, origin string) *keyVoter {
	t.Helper()
	key := newAuthenticator(t, origin)
	enrollWebAuthn(t, c, key, "Key", false)
	return &keyVoter{c: c, key: key}
}

// vote signs a vote on request id with the passkey and sends it; the
// status of the vote and the request afterwards.
func (v *keyVoter) vote(t *testing.T, id int64, vote string) (int, keyRequest) {
	t.Helper()
	var st struct {
		Token     string `json:"token"`
		Challenge struct {
			Public map[string]any `json:"public"`
		} `json:"challenge"`
	}
	path := fmt.Sprintf("/api/v1/admin/keys/requests/%d", id)
	if code := v.c.do("POST", path+"/sign", map[string]any{"vote": vote, "method": "signature.passkey"}, &st); code != 200 {
		return code, keyRequest{}
	}
	var out keyRequest
	code := v.c.do("POST", path+"/votes", map[string]any{"vote": vote, "signature": map[string]any{"token": st.Token, "answer": v.key.get(st.Challenge.Public)}}, &out)
	return code, out
}

// request asks for action with params; the new request.
func (v *keyVoter) request(t *testing.T, action string, params map[string]any) keyRequest {
	t.Helper()
	var r keyRequest
	v.c.must("POST", "/api/v1/admin/keys/requests", map[string]any{"action": action, "params": params}, &r, 201)
	return r
}

// renewSeal renews the seal through a request confirmed by v (the
// policy "single person").
func (v *keyVoter) renewSeal(t *testing.T) {
	t.Helper()
	r := v.request(t, "core.keys.renew", map[string]any{"name": "core/seal"})
	if code, after := v.vote(t, r.ID, "confirm"); code != 200 || after.State != "done" {
		t.Fatalf("renew the seal: %d %+v", code, after)
	}
}

// TestKeyApprovals (K3b): a critical key action runs only through a
// request. The person who asks confirms it with a signature; the policy
// of the action says how many others approve (each with a signature) and
// how long it then waits for a veto. The person who asks never approves;
// a policy that nobody could meet is refused; a weaker policy needs the
// approvals of the current one.
func TestKeyApprovals(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		_, err := e.app.KeyStore.EnsureHybrid(ctx, tx, "core", "core/seal", "keys.purpose.seal")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	origin := passkeyEnv(t, e)
	admin := e.client()
	admin.login("admin", adminPW)
	pw := "Passw0rd!Passw0rd"
	people := map[string]*client{}
	ids := map[string]int64{}
	for n, keys := range map[string][]string{"keeper": {"core.keys.manage"}, "approver": {"core.keys.approve"}, "viewer": {"core.keys.view"}} {
		var u, role struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keys " + n, "permissions": keys}, &role, 201)
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		people[n] = e.client()
		people[n].login(n, pw)
		ids[n] = u.ID
	}
	keeper := newKeyVoter(t, people["keeper"], origin)
	approver := newKeyVoter(t, people["approver"], origin)
	boss := newKeyVoter(t, admin, origin)
	version := func() int {
		t.Helper()
		cur, err := e.app.KeyStore.Current(ctx, e.app.DB, "core/seal")
		if err != nil {
			t.Fatal(err)
		}
		return cur.Version
	}
	renewParams := map[string]any{"name": "core/seal"}

	// rights: viewing alone asks for nothing; an unknown key is refused
	if code := people["viewer"].do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.keys.renew", "params": renewParams}, nil); code != 403 {
		t.Fatalf("a request with view only: %d", code)
	}
	if code := people["keeper"].do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.keys.renew", "params": map[string]any{"name": "core/vault"}}, nil); code != 400 {
		t.Fatalf("a request to renew a key without a renewal: %d", code)
	}

	// the default "single person": the signed confirmation is enough
	r := keeper.request(t, "core.keys.renew", renewParams)
	if r.State != "open" || version() != 1 {
		t.Fatalf("a new request runs before its confirmation: %+v", r)
	}
	// without a signature nothing happens
	if code := people["keeper"].do("POST", fmt.Sprintf("/api/v1/admin/keys/requests/%d/votes", r.ID), map[string]any{"vote": "confirm"}, nil); code != 428 {
		t.Fatalf("a vote without a signature: %d", code)
	}
	// only the person who asked confirms; nobody approves the own request
	if code, _ := approver.vote(t, r.ID, "confirm"); code != 403 {
		t.Fatalf("someone else confirms: %d", code)
	}
	if code, _ := keeper.vote(t, r.ID, "approve"); code != 403 {
		t.Fatalf("the person who asked approves: %d", code)
	}
	// a signature of one vote does not count for another
	var st struct {
		Token     string `json:"token"`
		Challenge struct {
			Public map[string]any `json:"public"`
		} `json:"challenge"`
	}
	approver.c.must("POST", fmt.Sprintf("/api/v1/admin/keys/requests/%d/sign", r.ID), map[string]any{"vote": "approve", "method": "signature.passkey"}, &st, 200)
	if code := approver.c.do("POST", fmt.Sprintf("/api/v1/admin/keys/requests/%d/votes", r.ID), map[string]any{"vote": "veto", "signature": map[string]any{"token": st.Token, "answer": approver.key.get(st.Challenge.Public)}}, nil); code != 409 {
		t.Fatalf("an approval signed, a veto sent: %d", code)
	}
	if code, after := keeper.vote(t, r.ID, "confirm"); code != 200 || after.State != "done" || version() != 2 {
		t.Fatalf("confirmed: %d %+v (version %d)", code, after, version())
	}
	if code, _ := keeper.vote(t, r.ID, "confirm"); code != 409 {
		t.Fatalf("a vote on a closed request: %d", code)
	}

	// a policy nobody could meet is refused (approver and admin may
	// approve – managing keys is not approving: two, so at most one
	// approval besides the person who asks)
	pol := func(c *client, approvals, wait int, want int) keyRequest {
		t.Helper()
		var out keyRequest
		c.must("PUT", "/api/v1/admin/keys/policies", map[string]any{"action": "core.keys.renew", "approvals": approvals, "wait_hours": wait, "valid_hours": 72, "require": "advanced"}, &out, want)
		return out
	}
	if code := people["keeper"].do("PUT", "/api/v1/admin/keys/policies", map[string]any{"action": "core.keys.renew", "approvals": 2, "wait_hours": 0, "valid_hours": 72, "require": "advanced"}, nil); code != 400 {
		t.Fatalf("a policy nobody can meet: %d", code)
	}
	if code := people["approver"].do("PUT", "/api/v1/admin/keys/policies", map[string]any{"action": "core.keys.renew", "approvals": 1, "wait_hours": 0, "valid_hours": 72, "require": "advanced"}, nil); code != 403 {
		t.Fatalf("a policy changed by who may only approve: %d", code)
	}
	// stronger: at once
	pol(people["keeper"], 1, 0, 200)

	// four eyes: confirmed, it waits for an approval of someone else
	r = keeper.request(t, "core.keys.renew", renewParams)
	if _, after := keeper.vote(t, r.ID, "confirm"); after.State != "open" || version() != 2 {
		t.Fatalf("four eyes ran without an approval: %+v", after)
	}
	if code := people["viewer"].do("POST", fmt.Sprintf("/api/v1/admin/keys/requests/%d/sign", r.ID), map[string]any{"vote": "approve", "method": "signature.passkey"}, nil); code != 403 {
		t.Fatalf("an approval with view only: %d", code)
	}
	if code, after := approver.vote(t, r.ID, "approve"); code != 200 || after.State != "done" || version() != 3 || len(after.Votes) != 2 {
		t.Fatalf("approved: %d %+v (version %d)", code, after, version())
	}
	// the approver was told; the signature is evidence for who sees keys
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id=$1 AND kind='keys_request'`, ids["approver"]).Scan(&n); err != nil || n == 0 {
		t.Fatalf("notifications of the approver: %d %v", n, err)
	}

	// a veto ends a request
	r = keeper.request(t, "core.keys.renew", renewParams)
	keeper.vote(t, r.ID, "confirm")
	if code, after := approver.vote(t, r.ID, "veto"); code != 200 || after.State != "vetoed" || version() != 3 {
		t.Fatalf("vetoed: %d %+v", code, after)
	}

	// a waiting time: approved, it waits; until then a veto still stops it
	pol(people["keeper"], 1, 24, 200)
	r = keeper.request(t, "core.keys.renew", renewParams)
	keeper.vote(t, r.ID, "confirm")
	if _, after := approver.vote(t, r.ID, "approve"); after.State != "waiting" {
		t.Fatalf("approved with a waiting time: %+v", after)
	}
	run := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "keys.requests"); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if version() != 3 {
		t.Fatal("a request ran before its waiting time")
	}
	if code, after := boss.vote(t, r.ID, "veto"); code != 200 || after.State != "vetoed" {
		t.Fatalf("a veto while waiting: %d %+v", code, after)
	}
	r = keeper.request(t, "core.keys.renew", renewParams)
	keeper.vote(t, r.ID, "confirm")
	approver.vote(t, r.ID, "approve")
	if _, err := e.app.DB.Exec(ctx, `UPDATE key_requests SET ready_at = now() - interval '1 minute' WHERE id=$1`, r.ID); err != nil {
		t.Fatal(err)
	}
	run()
	run()
	if version() != 4 {
		t.Fatalf("after the waiting time: version %d", version())
	}

	// weaker needs the approvals of the current policy (one approval,
	// 24 hours): a request, not a change – fewer approvals alone are weaker
	weaker := pol(people["keeper"], 0, 24, 202)
	if weaker.Action != "core.keys.policy" || weaker.Policy.Approvals != 1 || weaker.Policy.WaitHours != 24 {
		t.Fatalf("a weaker policy: %+v", weaker)
	}
	keeper.vote(t, weaker.ID, "confirm")
	approver.vote(t, weaker.ID, "approve")
	if _, err := e.app.DB.Exec(ctx, `UPDATE key_requests SET ready_at = now() - interval '1 minute' WHERE id=$1`, weaker.ID); err != nil {
		t.Fatal(err)
	}
	run()
	var policies struct {
		Policies []struct {
			Action    string `json:"action"`
			Approvals int    `json:"approvals"`
			WaitHours int    `json:"wait_hours"`
		} `json:"policies"`
		Approvers int `json:"approvers"`
	}
	people["viewer"].must("GET", "/api/v1/admin/keys/policies", nil, &policies, 200)
	if len(policies.Policies) != 1 || policies.Policies[0].Approvals != 0 || policies.Policies[0].WaitHours != 24 || policies.Approvers != 2 {
		t.Fatalf("policies after the approved change: %+v", policies)
	}

	// open requests end when they are no longer valid; cancelled ones stay
	r = keeper.request(t, "core.keys.renew", renewParams)
	if _, err := e.app.DB.Exec(ctx, `UPDATE key_requests SET expires_at = now() - interval '1 minute' WHERE id=$1`, r.ID); err != nil {
		t.Fatal(err)
	}
	run()
	if code, _ := keeper.vote(t, r.ID, "confirm"); code != 409 {
		t.Fatalf("a vote on an expired request: %d", code)
	}
	r = keeper.request(t, "core.keys.renew", renewParams)
	if code := people["approver"].do("POST", fmt.Sprintf("/api/v1/admin/keys/requests/%d/cancel", r.ID), nil, nil); code != 403 {
		t.Fatalf("cancelled by someone else without core.keys.manage: %d", code)
	}
	var cancelled keyRequest
	people["keeper"].must("POST", fmt.Sprintf("/api/v1/admin/keys/requests/%d/cancel", r.ID), nil, &cancelled, 200)
	var list struct {
		Requests   []keyRequest `json:"requests"`
		CanApprove bool         `json:"can_approve"`
	}
	people["viewer"].must("GET", "/api/v1/admin/keys/requests", nil, &list, 200)
	states := map[string]int{}
	for _, q := range list.Requests {
		states[q.State]++
	}
	if list.CanApprove || states["done"] != 4 || states["vetoed"] != 2 || states["expired"] != 1 || states["cancelled"] != 1 {
		t.Fatalf("requests: %+v", states)
	}
	if version() != 4 {
		t.Fatalf("version at the end: %d", version())
	}

	// every step is in the key log
	var events []string
	rows, err := e.app.DB.Query(ctx, `SELECT DISTINCT event FROM key_log`)
	if err != nil {
		t.Fatal(err)
	}
	events, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"request", "vote", "request_done", "request_vetoed", "request_expired", "request_cancelled", "policy"} {
		found := false
		for _, ev := range events {
			found = found || ev == want
		}
		if !found {
			t.Fatalf("the key log has no %q: %v", want, events)
		}
	}
}

// TestRoutePermByMethod: an entry of adminPerms with a method wins over
// the same path without one, and only for that method.
func TestRoutePermByMethod(t *testing.T) {
	for pattern, want := range map[string]string{
		"GET /api/v1/admin/keys/policies":              "core.keys.view",
		"PUT /api/v1/admin/keys/policies":              "core.keys.manage",
		"GET /api/v1/admin/keys/requests":              "core.keys.view",
		"POST /api/v1/admin/keys/requests":             "core.keys.manage",
		"POST /api/v1/admin/keys/requests/{id}/votes":  "core.keys.view",
		"POST /api/v1/admin/keys/requests/{id}/cancel": "core.keys.view",
	} {
		if got := server.RoutePerm(pattern); got != want {
			t.Errorf("%s: %q, want %q", pattern, got, want)
		}
	}
}
