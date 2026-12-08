package server_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/server"
	"github.com/mtsonline/enterprisewiki/internal/shamir"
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
	// the bounds of a policy are limits of the expert settings
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.keys.wait_hours_max": 12}}, nil, 200)
	if code := people["keeper"].do("PUT", "/api/v1/admin/keys/policies", map[string]any{"action": "core.keys.renew", "approvals": 0, "wait_hours": 24, "valid_hours": 72, "require": "advanced"}, nil); code != 400 {
		t.Fatalf("a waiting time beyond the limit: %d", code)
	}
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.keys.wait_hours_max": nil}}, nil, 200)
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
	// the policies of the actions besides the trust lists (which have one
	// policy per purpose): the key backup, the emergency code and the renewal
	var renewPolicy struct {
		Action    string `json:"action"`
		Approvals int    `json:"approvals"`
		WaitHours int    `json:"wait_hours"`
	}
	others := 0
	for _, p := range policies.Policies {
		if strings.HasPrefix(p.Action, "core.keys.trust.") {
			continue
		}
		others++
		if p.Action == "core.keys.renew" {
			renewPolicy = p
		}
	}
	// backup, emergency code, renewal and the keys for plugin packages
	if others != 4 || renewPolicy.Action != "core.keys.renew" || renewPolicy.Approvals != 0 || renewPolicy.WaitHours != 24 || policies.Approvers != 2 {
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

// TestKeyApproversByGroup (K3b): a policy can name who approves – people,
// groups with a minimum each ("1 from IT and 1 from data protection"),
// roles. Others with core.keys.approve may not vote and are not told. A
// request runs only when every group has its minimum; a policy whose
// groups could not reach their minimum is refused; letting more people
// approve is weaker and needs approval.
func TestKeyApproversByGroup(t *testing.T) {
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
	var it, dp struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "IT"}, &it, 201)
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Data protection"}, &dp, 201)
	var approve, manage struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Approvers", "permissions": []string{"core.keys.approve"}}, &approve, 201)
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keepers", "permissions": []string{"core.keys.manage"}}, &manage, 201)
	pw := "Passw0rd!Passw0rd"
	voters := map[string]*keyVoter{}
	ids := map[string]int64{}
	for n, grp := range map[string]int64{"keeper": 0, "it1": it.ID, "it2": it.ID, "dp1": dp.ID, "other": 0} {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		role := approve.ID
		if n == "keeper" {
			role = manage.ID
		}
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role}}, nil, 200)
		if grp != 0 {
			admin.must("PUT", fmt.Sprintf("/api/v1/admin/groups/%d/members/%d", grp, u.ID), nil, nil, 204)
		}
		c := e.client()
		c.login(n, pw)
		voters[n] = newKeyVoter(t, c, origin)
		ids[n] = u.ID
	}
	keeper := voters["keeper"]
	policy := func(approvals int, approvers map[string]any) map[string]any {
		return map[string]any{"action": "core.keys.renew", "approvals": approvals, "wait_hours": 0, "valid_hours": 72, "require": "advanced", "approvers": approvers}
	}
	twoGroups := map[string]any{"groups": []map[string]any{{"id": it.ID, "min": 1}, {"id": dp.ID, "min": 1}}}
	// not possible: the minimums are more than the approvals; data
	// protection has only one person; a group of a category; nobody
	for _, bad := range []map[string]any{
		policy(1, twoGroups),
		policy(2, map[string]any{"groups": []map[string]any{{"id": it.ID, "min": 0}, {"id": dp.ID, "min": 2}}}),
		policy(2, map[string]any{"users": []int64{ids["it1"], 999999}}),
	} {
		if code := keeper.c.do("PUT", "/api/v1/admin/keys/policies", bad, nil); code != 400 {
			t.Fatalf("an impossible policy %v: %d", bad, code)
		}
	}
	var cat struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &cat, 201)
	var local struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/groups", cat.ID), map[string]any{"name": "Locals"}, &local, 201)
	if code := keeper.c.do("PUT", "/api/v1/admin/keys/policies", policy(1, map[string]any{"groups": []map[string]any{{"id": local.ID, "min": 0}}}), nil); code != 400 {
		t.Fatalf("a group of a category approves keys: %d", code)
	}
	// a list of approvers is narrower than everybody: at once
	keeper.c.must("PUT", "/api/v1/admin/keys/policies", policy(2, twoGroups), nil, 200)
	var pols struct {
		Policies []struct {
			Action    string `json:"action"`
			Approvers struct {
				Groups []struct {
					ID  int64 `json:"id"`
					Min int   `json:"min"`
				} `json:"groups"`
			} `json:"approvers"`
		} `json:"policies"`
		Names map[string]map[string]string `json:"names"`
	}
	keeper.c.must("GET", "/api/v1/admin/keys/policies", nil, &pols, 200)
	groups := -1
	for _, p := range pols.Policies {
		if p.Action == "core.keys.renew" {
			groups = len(p.Approvers.Groups)
		}
	}
	if groups != 2 || pols.Names["groups"][fmt.Sprint(dp.ID)] != "Data protection" {
		t.Fatalf("policies: %+v", pols)
	}

	r := keeper.request(t, "core.keys.renew", map[string]any{"name": "core/seal"})
	keeper.vote(t, r.ID, "confirm")
	// someone with the permission, but in neither group, may not vote
	if code, _ := voters["other"].vote(t, r.ID, "approve"); code != 403 {
		t.Fatalf("an approval from outside the groups: %d", code)
	}
	if code, after := voters["it1"].vote(t, r.ID, "approve"); code != 200 || after.State != "open" {
		t.Fatalf("one of IT: %d %+v", code, after)
	}
	// two approvals, but none from data protection: it waits for it
	if code, after := voters["it2"].vote(t, r.ID, "approve"); code != 200 || after.State != "open" {
		t.Fatalf("two of IT, none of data protection: %d %+v", code, after)
	}
	if code, after := voters["dp1"].vote(t, r.ID, "approve"); code != 200 || after.State != "done" {
		t.Fatalf("with data protection: %d %+v", code, after)
	}
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id=$1 AND kind='keys_request'`, ids["other"]).Scan(&n); err != nil || n != 0 {
		t.Fatalf("someone outside the approvers was told: %d %v", n, err)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id=$1 AND kind='keys_request'`, ids["dp1"]).Scan(&n); err != nil || n == 0 {
		t.Fatalf("an approver was not told: %d %v", n, err)
	}
	// letting a person approve who was not listed, or lowering a minimum,
	// is weaker: a request
	more := map[string]any{"groups": []map[string]any{{"id": it.ID, "min": 1}, {"id": dp.ID, "min": 1}}, "users": []int64{ids["other"]}}
	keeper.c.must("PUT", "/api/v1/admin/keys/policies", policy(2, more), nil, 202)
	lower := map[string]any{"groups": []map[string]any{{"id": it.ID, "min": 1}, {"id": dp.ID, "min": 0}}}
	keeper.c.must("PUT", "/api/v1/admin/keys/policies", policy(2, lower), nil, 202)
	// the same approvers with a qualified signature are stronger: at once
	stronger := policy(2, twoGroups)
	stronger["require"] = "qualified"
	keeper.c.must("PUT", "/api/v1/admin/keys/policies", stronger, nil, 200)
}

// TestKeyEmergency (K3c): the emergency code is made in the browser and
// split into shares; the wiki keeps only its hash, and making it is a
// request like other key actions. Enough shares carry out a confirmed
// request without its missing approvals; the code is then spent, and
// every administrator is told. Wrong shares are logged and change nothing.
func TestKeyEmergency(t *testing.T) {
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
	for n, perms := range map[string][]string{"keeper": {"core.keys.manage"}, "approver": {"core.keys.approve"}, "viewer": {"core.keys.view"}} {
		var u, role struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keys " + n, "permissions": perms}, &role, 201)
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		people[n] = e.client()
		people[n].login(n, pw)
	}
	keeper := newKeyVoter(t, people["keeper"], origin)
	// what the browser does: a code of 32 bytes, split, only the hash sent
	code := make([]byte, 32)
	if _, err := rand.Read(code); err != nil {
		t.Fatal(err)
	}
	split, err := shamir.Split(code, 3, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(code)
	hash := hex.EncodeToString(sum[:])
	for _, bad := range []map[string]any{{"hash": hash, "shares": 11, "threshold": 2}, {"hash": hash, "shares": 3, "threshold": 1}, {"hash": "abc", "shares": 3, "threshold": 2}} {
		if code := keeper.c.do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.keys.emergency", "params": bad}, nil); code != 400 {
			t.Fatalf("an emergency code %v: %d", bad, code)
		}
	}
	made := keeper.request(t, "core.keys.emergency", map[string]any{"hash": hash, "shares": 3, "threshold": 2})
	if _, after := keeper.vote(t, made.ID, "confirm"); after.State != "done" {
		t.Fatalf("the emergency code was not made: %+v", after)
	}
	var st struct {
		Active *struct {
			Shares    int `json:"shares"`
			Threshold int `json:"threshold"`
		} `json:"active"`
		MaxShares int `json:"max_shares"`
	}
	people["viewer"].must("GET", "/api/v1/admin/keys/emergency", nil, &st, 200)
	if st.Active == nil || st.Active.Shares != 3 || st.Active.Threshold != 2 || st.MaxShares != 10 {
		t.Fatalf("emergency code: %+v", st)
	}
	// four eyes for renewing; the approver is away
	keeper.c.must("PUT", "/api/v1/admin/keys/policies", map[string]any{"action": "core.keys.renew", "approvals": 1, "wait_hours": 24, "valid_hours": 72, "require": "advanced"}, nil, 200)
	r := keeper.request(t, "core.keys.renew", map[string]any{"name": "core/seal"})
	path := fmt.Sprintf("/api/v1/admin/keys/requests/%d/emergency", r.ID)
	texts := func(ss ...shamir.Share) []string {
		var out []string
		for _, s := range ss {
			out = append(out, s.String())
		}
		return out
	}
	// not before the confirmation
	if c := keeper.c.do("POST", path, map[string]any{"shares": texts(split[0], split[2])}, nil); c != 409 {
		t.Fatalf("emergency code on an unconfirmed request: %d", c)
	}
	keeper.vote(t, r.ID, "confirm")
	if c := people["viewer"].do("POST", path, map[string]any{"shares": texts(split[0], split[2])}, nil); c != 403 {
		t.Fatalf("emergency code by who may only view: %d", c)
	}
	if c := keeper.c.do("POST", path, map[string]any{"shares": texts(split[0])}, nil); c != 400 {
		t.Fatalf("one share: %d", c)
	}
	other, _ := shamir.Split(make([]byte, 32), 3, 2, nil)
	if c := keeper.c.do("POST", path, map[string]any{"shares": texts(other[0], other[1])}, nil); c != 403 {
		t.Fatalf("shares of another code: %d", c)
	}
	var failed int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM key_log WHERE event='emergency_failed'`).Scan(&failed); err != nil || failed != 1 {
		t.Fatalf("the failed use was not logged: %d %v", failed, err)
	}
	var after keyRequest
	keeper.c.must("POST", path, map[string]any{"shares": texts(split[2], split[0])}, &after, 200)
	cur, err := e.app.KeyStore.Current(ctx, e.app.DB, "core/seal")
	if err != nil || after.State != "done" || cur.Version != 2 {
		t.Fatalf("with the emergency code: %+v, version %v %v", after, cur, err)
	}
	// spent; every administrator was told
	people["viewer"].must("GET", "/api/v1/admin/keys/emergency", nil, &st, 200)
	if st.Active != nil {
		t.Fatalf("the emergency code is still in force: %+v", st)
	}
	var told int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username='admin' AND n.kind='keys_request' AND n.title LIKE '%mergency%'`).Scan(&told); err != nil || told == 0 {
		t.Fatalf("the administrator was not told: %d %v", told, err)
	}
	r2 := keeper.request(t, "core.keys.renew", map[string]any{"name": "core/seal"})
	keeper.vote(t, r2.ID, "confirm")
	if c := keeper.c.do("POST", fmt.Sprintf("/api/v1/admin/keys/requests/%d/emergency", r2.ID), map[string]any{"shares": texts(split[1], split[2])}, nil); c != 409 {
		t.Fatalf("a spent emergency code used again: %d", c)
	}
}

// TestKeyApprovalChain (K2d basis): a policy with a fixed order – one step
// after the other; only the step whose turn it is approves, anyone of the
// order may veto. Changing the mode, the order or a step is weaker;
// adding steps at the end is stronger.
func TestKeyApprovalChain(t *testing.T) {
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
	voters := map[string]*keyVoter{}
	ids := map[string]int64{}
	for n, perms := range map[string][]string{"keeper": {"core.keys.manage"}, "first": {"core.keys.approve"}, "second": {"core.keys.approve"}} {
		var u, role struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keys " + n, "permissions": perms}, &role, 201)
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		c := e.client()
		c.login(n, pw)
		voters[n] = newKeyVoter(t, c, origin)
		ids[n] = u.ID
	}
	keeper, first, second := voters["keeper"], voters["first"], voters["second"]
	chain := func(steps ...int64) map[string]any {
		var cs []map[string]any
		for _, id := range steps {
			cs = append(cs, map[string]any{"users": []int64{id}})
		}
		return map[string]any{"action": "core.keys.renew", "mode": "chain", "chain": cs, "wait_hours": 0, "valid_hours": 72, "require": "advanced"}
	}
	// a step nobody can approve is refused
	var nobody struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Empty", "permissions": []string{"core.keys.approve"}}, &nobody, 201)
	bad := chain(ids["first"])
	bad["chain"] = []map[string]any{{"roles": []int64{nobody.ID}}}
	if c := keeper.c.do("PUT", "/api/v1/admin/keys/policies", bad, nil); c != 400 {
		t.Fatalf("a step nobody can approve: %d", c)
	}
	// another mode is weaker: a request under the single-person policy
	var change keyRequest
	keeper.c.must("PUT", "/api/v1/admin/keys/policies", chain(ids["first"], ids["second"]), &change, 202)
	if _, after := keeper.vote(t, change.ID, "confirm"); after.State != "done" {
		t.Fatalf("the change to a fixed order: %+v", after)
	}
	version := func() int {
		cur, err := e.app.KeyStore.Current(ctx, e.app.DB, "core/seal")
		if err != nil {
			t.Fatal(err)
		}
		return cur.Version
	}
	r := keeper.request(t, "core.keys.renew", map[string]any{"name": "core/seal"})
	keeper.vote(t, r.ID, "confirm")
	if c, _ := second.vote(t, r.ID, "approve"); c != 403 {
		t.Fatalf("the second step before the first: %d", c)
	}
	if c, after := first.vote(t, r.ID, "approve"); c != 200 || after.State != "open" || version() != 1 {
		t.Fatalf("the first step: %d %+v", c, after)
	}
	if c, after := second.vote(t, r.ID, "approve"); c != 200 || after.State != "done" || version() != 2 {
		t.Fatalf("the second step: %d %+v", c, after)
	}
	// anyone of the order may veto, also before their turn
	r = keeper.request(t, "core.keys.renew", map[string]any{"name": "core/seal"})
	keeper.vote(t, r.ID, "confirm")
	if c, after := second.vote(t, r.ID, "veto"); c != 200 || after.State != "vetoed" {
		t.Fatalf("a veto before one's turn: %d %+v", c, after)
	}
	// a step more at the end is stronger; a step less or another order is weaker
	keeper.c.must("PUT", "/api/v1/admin/keys/policies", chain(ids["first"], ids["second"], 1), nil, 200)
	keeper.c.must("PUT", "/api/v1/admin/keys/policies", chain(ids["first"], ids["second"]), nil, 202)
	keeper.c.must("PUT", "/api/v1/admin/keys/policies", chain(ids["second"], ids["first"], 1), nil, 202)
	var pols struct {
		Policies []struct {
			Action string `json:"action"`
			Mode   string `json:"mode"`
			Chain  []struct {
				Users []int64 `json:"users"`
			} `json:"chain"`
			Approvals int `json:"approvals"`
		} `json:"policies"`
		Names map[string]map[string]string `json:"names"`
	}
	keeper.c.must("GET", "/api/v1/admin/keys/policies", nil, &pols, 200)
	i := -1
	for n, p := range pols.Policies {
		if p.Action == "core.keys.renew" {
			i = n
		}
	}
	if i < 0 {
		t.Fatalf("no policy of the renewal: %+v", pols)
	}
	p := pols.Policies[i]
	if p.Action != "core.keys.renew" || p.Mode != "chain" || len(p.Chain) != 3 || p.Approvals != 3 || pols.Names["users"][fmt.Sprint(ids["second"])] != "second" {
		t.Fatalf("policies: %+v", pols)
	}
}

// TestTrustLists (K2d): per purpose the authorities trusted besides those
// of the system; added and removed only through requests, each list with a
// policy of its own. Only certificates of an authority are taken. S/MIME
// counts a certificate as trusted once its authority is on the list.
func TestTrustLists(t *testing.T) {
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
	voters := map[string]*keyVoter{}
	for n, perms := range map[string][]string{"keeper": {"core.keys.manage"}, "approver": {"core.keys.approve"}} {
		var u, role struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keys " + n, "permissions": perms}, &role, 201)
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		c := e.client()
		c.login(n, pw)
		voters[n] = newKeyVoter(t, c, origin)
	}
	keeper, approver := voters["keeper"], voters["approver"]
	type lists struct {
		Lists []struct {
			ID      string `json:"id"`
			Action  string `json:"action"`
			Anchors []struct {
				Fingerprint string `json:"fingerprint"`
				Subject     string `json:"subject"`
			} `json:"anchors"`
		} `json:"lists"`
	}
	anchors := func(purpose string) []string {
		t.Helper()
		var l lists
		keeper.c.must("GET", "/api/v1/admin/keys/trust", nil, &l, 200)
		for _, x := range l.Lists {
			if x.ID == purpose {
				out := []string{}
				for _, a := range x.Anchors {
					out = append(out, a.Fingerprint)
				}
				return out
			}
		}
		t.Fatalf("no list %s: %+v", purpose, l)
		return nil
	}
	if len(anchors("core.mail")) != 0 || len(anchors("auth.ldap")) != 0 || len(anchors("signature.smime")) != 0 {
		t.Fatal("trust lists are not empty at the start")
	}
	ca := newTestCA(t)
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}))
	leaf, leafKey := ca.issue(t, []string{"wiki@example.com"}, 365*24*time.Hour, false)
	// only certificates of an authority
	leafPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw}))
	if c := keeper.c.do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.keys.trust.signature.smime", "params": map[string]any{"add": leafPEM}}, nil); c != 400 {
		t.Fatalf("a certificate of no authority: %d", c)
	}
	// S/MIME before: the certificate of the organisation is not trusted
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"mail": map[string]any{"from": "wiki@example.com"}}, nil, 200)
	var cert struct {
		ID      int64 `json:"id"`
		Trusted bool  `json:"trusted"`
	}
	admin.must("POST", "/api/v1/x/signature.smime/certs", map[string]any{"scope": "org", "file": ca.p12(t, leaf, leafKey, "s"), "password": "s"}, &cert, 201)
	if cert.Trusted {
		t.Fatal("trusted without the authority on the list")
	}
	// added through a request (single person: the confirmation)
	r := keeper.request(t, "core.keys.trust.signature.smime", map[string]any{"add": caPEM})
	if _, after := keeper.vote(t, r.ID, "confirm"); after.State != "done" {
		t.Fatalf("adding the authority: %+v", after)
	}
	fps := anchors("signature.smime")
	if len(fps) != 1 || len(anchors("core.mail")) != 0 {
		t.Fatalf("lists after adding: %v", fps)
	}
	trustedCerts := func() int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_smime_certs WHERE trusted`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// the certificate uploaded before is rated again with the list
	if trustedCerts() != 1 {
		t.Fatalf("certificates trusted after the change of the list: %d", trustedCerts())
	}
	leaf2, leafKey2 := ca.issue(t, []string{"wiki@example.com"}, 400*24*time.Hour, false)
	admin.must("POST", "/api/v1/x/signature.smime/certs", map[string]any{"scope": "org", "file": ca.p12(t, leaf2, leafKey2, "s"), "password": "s"}, &cert, 201)
	if !cert.Trusted {
		t.Fatal("not trusted with the authority on the list")
	}
	// the inventory lists it
	var inv struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	keeper.c.must("GET", "/api/v1/admin/keys", nil, &inv, 200)
	found := false
	for _, it := range inv.Items {
		found = found || it.ID == "core/trust:signature.smime:"+fps[0][:16]
	}
	if !found {
		t.Fatalf("the authority is not in the inventory: %+v", inv.Items)
	}
	// each list has its own policy: removing now needs an approval
	keeper.c.must("PUT", "/api/v1/admin/keys/policies", map[string]any{"action": "core.keys.trust.signature.smime", "approvals": 1, "wait_hours": 0, "valid_hours": 72, "require": "advanced"}, nil, 200)
	r = keeper.request(t, "core.keys.trust.signature.smime", map[string]any{"remove": fps[0]})
	keeper.vote(t, r.ID, "confirm")
	if len(anchors("signature.smime")) != 1 {
		t.Fatal("removed without the approval")
	}
	approver.vote(t, r.ID, "approve")
	if len(anchors("signature.smime")) != 0 {
		t.Fatal("not removed after the approval")
	}
	if trustedCerts() != 0 {
		t.Fatalf("certificates still trusted after the authority was removed: %d", trustedCerts())
	}
	if c := keeper.c.do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.keys.trust.signature.smime", "params": map[string]any{"remove": fps[0]}}, nil); c != 404 {
		t.Fatalf("removing an authority that is not on the list: %d", c)
	}
}
