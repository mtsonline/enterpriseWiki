package server_test

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/auth"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/server"
)

// TestAccountTakeover (security review N11, N13): who only manages
// accounts cannot change an account that has a permission it lacks – not
// its password, addresses, sign-ins, feed keys, profile or directory id –
// so it cannot take the account over (for example with a password reset
// to an address of its own). An account with no more rights stays
// manageable.
func TestAccountTakeover(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	manager := csUser(t, e, admin, "usermanager", "core.users.manage")
	// the target: may manage plugins (run code), which the manager may not
	var role, target, plain struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "plugin keepers", "permissions": []string{"core.plugins.manage"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "keeper", "password": "Keeper-Pw-123456", "display_name": "Keeper"}, &target, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", target.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "plain", "password": "Plain-Pw-1234567", "display_name": "Plain"}, &plain, 201)

	var mail struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/admin/users/%d/emails", target.ID), map[string]any{"email": "keeper@example.com", "verified": true}, &mail, 201)
	u := fmt.Sprintf("/api/v1/admin/users/%d", target.ID)
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"PUT", u, map[string]any{"password": "Taken-Over-123456"}},
		{"POST", u + "/emails", map[string]any{"email": "attacker@example.com", "verified": true}},
		{"POST", fmt.Sprintf("%s/emails/%d/primary", u, mail.ID), nil},
		{"DELETE", fmt.Sprintf("%s/emails/%d", u, mail.ID), nil},
		{"DELETE", u + "/identities?" + url.Values{"provider": {"oidc"}, "subject": {"x"}}.Encode(), nil},
		{"DELETE", u + "/feed-keys", nil},
		{"PUT", u + "/profile", map[string]any{"phone": "+43 1 234"}},
	} {
		if code := manager.do(c.method, c.path, c.body, nil); code != 403 {
			t.Errorf("%s %s on an account with more rights: %d, want 403", c.method, c.path, code)
		}
	}
	// nothing changed
	var addrs []map[string]any
	admin.must("GET", u+"/emails", nil, &addrs, 200)
	if len(addrs) != 1 || addrs[0]["email"] != "keeper@example.com" {
		t.Fatalf("addresses after the refused changes: %v", addrs)
	}
	// an account without more rights stays manageable
	manager.must("POST", fmt.Sprintf("/api/v1/admin/users/%d/emails", plain.ID), map[string]any{"email": "plain@example.com", "verified": true}, nil, 201)
	manager.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", plain.ID), map[string]any{"display_name": "Plain Person"}, nil, 200)

	// the directory id of such an account (whoever signs in with it gets
	// the account)
	ctx := t.Context()
	if _, err := e.app.Auth.SyncDirectory(ctx, auth.DirectorySync{Provider: "ldap", CreateUsers: true, MaxDisablePercent: 100,
		Entries: []*auth.ExternalIdentity{{Provider: "ldap", Subject: "s1", Username: "lena"}}}); err != nil {
		t.Fatal(err)
	}
	var lena int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE provider='ldap' AND username='lena'`).Scan(&lena); err != nil {
		t.Fatal(err)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", lena), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	var managerID int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username='usermanager'`).Scan(&managerID); err != nil {
		t.Fatal(err)
	}
	asManager := identity.With(ctx, &identity.Principal{UserID: managerID, Username: "usermanager", Provider: "local", Via: "session", Perms: []string{"core.users.manage"}})
	if err := e.app.Auth.AdoptDirectoryIdentity(asManager, "ldap", "lena", "s9"); err == nil || !strings.Contains(err.Error(), "core.plugins.manage") {
		t.Fatalf("adopting a directory id onto an account with more rights: %v", err)
	}
}

// TestKeysManageNoAccount (security review N15, R1): a key never manages
// the account – a read-only API key cannot add an SSH key (a full
// session), change the profile, addresses or alias, revoke other keys, or
// change what plugins keep for the account (a deputy, a second factor).
// Everyday changes (notifications, inbox) need a key that may edit. An SSH
// key is added only in the browser.
func TestKeysManageNoAccount(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var key, other struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
	}
	admin.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "read", "permissions": 1}, &key, 201)
	admin.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "other", "permissions": 1}, &other, 201)
	var writer struct {
		Token string `json:"token"`
	}
	admin.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "write", "permissions": 3}, &writer, 201)
	kc := e.client()
	kc.token, kc.csrf = key.Token, false
	const sshKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl test@example.com"
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/v1/me/ssh-keys", map[string]any{"name": "mine", "public_key": sshKey}},
		{"PUT", "/api/v1/me", map[string]any{"display_name": "Changed"}},
		{"PUT", "/api/v1/me/alias", map[string]any{"alias": "changed"}},
		{"POST", "/api/v1/me/emails", map[string]any{"email": "key@example.com"}},
		{"DELETE", fmt.Sprintf("/api/v1/me/api-keys/%d", other.ID), nil},
		{"DELETE", "/api/v1/me/identities?provider=oidc&subject=x", nil},
		{"PUT", "/api/v1/me/profile", map[string]any{"phone": "+43 1 234"}},
		{"PUT", "/api/v1/x/workflow.process/me/deputy", map[string]any{"deputy": "admin", "from": "2027-01-04", "until": "2027-01-08"}},
		{"DELETE", "/api/v1/x/mfa.totp/me", nil},
		// a key limited to reading changes nothing
		{"PUT", "/api/v1/me/notifications", map[string]any{}},
		{"POST", "/api/v1/me/inbox/read", map[string]any{"all": true}},
	} {
		if code := kc.do(c.method, c.path, c.body, nil); code != 403 {
			t.Errorf("%s %s with an API key: %d, want 403", c.method, c.path, code)
		}
	}
	wc := e.client()
	wc.token, wc.csrf = writer.Token, false
	if code := wc.do("PUT", "/api/v1/me/notifications", map[string]any{}, nil); code >= 300 && code != 400 {
		t.Errorf("everyday change with a key that may edit: %d", code)
	}
	if code := wc.do("PUT", "/api/v1/x/workflow.process/me/deputy", map[string]any{"deputy": "admin", "from": "2027-01-04", "until": "2027-01-08"}, nil); code != 403 {
		t.Errorf("a deputy set with a key that may edit: %d, want 403", code)
	}
	// in the browser, freshly signed in, it works
	admin.must("POST", "/api/v1/me/ssh-keys", map[string]any{"name": "mine", "public_key": sshKey}, nil, 201)
}

// TestMeRoutesClassified: every changing route of /api/v1/me is either
// account management (never with a key) or everyday work; a new route has
// to be put in one of the two lists, and the lists name only routes that
// exist.
func TestMeRoutesClassified(t *testing.T) {
	setup(t)
	recorded := map[string]bool{}
	for _, r := range h.Routes() {
		recorded[r] = true
		method, path, ok := strings.Cut(r, " ")
		if !ok || method == "GET" || method == "HEAD" || (path != "/api/v1/me" && !strings.HasPrefix(path, "/api/v1/me/")) {
			continue
		}
		if account, everyday := server.MeRouteClass(r); !account && !everyday {
			t.Errorf("%s is neither in meAccount nor in meEveryday (internal/server/api.go)", r)
		}
	}
	for _, r := range server.MeRoutesListed() {
		if !recorded[r] {
			t.Errorf("%s is listed but no such route exists", r)
		}
	}
}

// TestApproverGuard (security review R3): an account that approves key
// actions is changed only by an administrator, not by someone who manages
// accounts and approves as well (one person, two votes). When an
// administrator changes it, the other approvers are told and the audit
// has it; reading its settings tells nobody.
func TestApproverGuard(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	ctx := t.Context()
	// two approvers, one of whom also manages accounts
	manager := csUser(t, e, admin, "approvingmanager", "core.users.manage", "core.keys.approve")
	var role, other struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "approvers", "permissions": []string{"core.keys.approve"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "approver2", "password": "Approver-Pw-12345", "display_name": "Approver"}, &other, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", other.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	u := fmt.Sprintf("/api/v1/admin/users/%d", other.ID)
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"PUT", u, map[string]any{"password": "Taken-Over-123456"}},
		{"POST", u + "/emails", map[string]any{"email": "second-vote@example.com", "verified": true}},
		{"GET", "/api/v1/x/mfa.network/users/" + strconv.FormatInt(other.ID, 10), nil},
	} {
		if code := manager.do(c.method, c.path, c.body, nil); code != 403 {
			t.Errorf("%s %s by an approver who manages accounts: %d, want 403", c.method, c.path, code)
		}
	}
	notices := func() int {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE kind='keys_approver_account' AND entity_id=$1`, other.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// reading as an administrator tells nobody
	admin.must("GET", "/api/v1/x/mfa.network/users/"+strconv.FormatInt(other.ID, 10), nil, nil, 200)
	if n := notices(); n != 0 {
		t.Fatalf("reading told %d approvers", n)
	}
	// an administrator may; the other approver (the manager) is told
	admin.must("PUT", u, map[string]any{"password": "New-Approver-Pw-123"}, nil, 200)
	var managerID int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username='approvingmanager'`).Scan(&managerID); err != nil {
		t.Fatal(err)
	}
	var told bool
	if err := e.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notifications WHERE kind='keys_approver_account' AND entity_id=$1 AND user_id=$2)`, other.ID, managerID).Scan(&told); err != nil || !told {
		t.Fatalf("the other approver was not told: %v", err)
	}
	var logged int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='user.approver_changed' AND entity_id=$1`, other.ID).Scan(&logged); err != nil || logged == 0 {
		t.Fatalf("no audit entry: %v", err)
	}
}
