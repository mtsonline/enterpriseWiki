package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// TestSDKPeople: an SDK plugin (the example notes) finds people through
// the People service with exactly the rules of the person who asks: the
// members of the own groups with core.users.list_own, everybody with
// list_all; a card only of a person they may open; an e-mail address only
// where they may see it, and only because the administrator confirmed
// emails.read. Who may not be seen answers like who does not exist, also
// when asked by e-mail address.
func TestSDKPeople(t *testing.T) {
	program := filepath.Join(t.TempDir(), "notes")
	build := exec.Command("go", "build", "-o", program, "./examples/notes")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/notes/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest,
			Grants: []string{"audit.write", "notify.send", "mail.send", "content.read", "users.read", "emails.read", "roles.read"}}}
	})
	t.Cleanup(func() {
		e.app.Instance.SDK.Stop()
		if err := db.ResetForTests(context.Background(), e.app.Instance.Shared); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	var role, team idResp
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Note takers",
		"permissions": []string{"example.notes.use", "core.people.view", "core.users.list_own"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Team"}, &team, 201)
	ids := map[string]int64{}
	user := func(name string, inTeam bool) *client {
		var u idResp
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": name, "password": "Pw-" + name + "-Passw0rd!x",
			"display_name": "Person " + name, "roles": []int64{role.ID}}, &u, 201)
		ids[name] = u.ID
		if inTeam {
			admin.must("PUT", fmt.Sprintf("/api/v1/admin/groups/%d/members/%d", team.ID, u.ID), nil, nil, 204)
		}
		// the confirmed primary address of the person
		if _, err := e.app.DB.Exec(ctx, `INSERT INTO user_emails (user_id, email, verified, verified_at, is_primary) VALUES ($1, $2, true, now(), true)`,
			u.ID, name+"@example.com"); err != nil {
			t.Fatal(err)
		}
		c := e.client()
		c.login(name, "Pw-"+name+"-Passw0rd!x")
		return c
	}
	alice := user("alice", true)
	bob := user("bob", true)
	bob.must("PUT", "/api/v1/me", map[string]any{"language": "de", "time_zone": "Europe/Vienna"}, nil, 204)
	// only a time zone the server knows, never "Local" (the server's own)
	for _, zone := range []string{"Mars/Olympus", "Local", "../etc/passwd", "Europe/Vienna\n"} {
		bob.must("PUT", "/api/v1/me", map[string]any{"time_zone": zone}, nil, 400)
	}
	user("carol", false)

	type found struct {
		People []struct {
			ID     int64  `json:"id"`
			Handle string `json:"handle"`
			Name   string `json:"name"`
		} `json:"people"`
	}
	has := func(f found, name string) bool {
		for _, p := range f.People {
			if p.ID == ids[name] && p.Handle == name+"@local" && p.Name == "Person "+name {
				return true
			}
		}
		return false
	}
	// lists: the members of the own groups, not the others
	var f found
	alice.must("GET", "/api/v1/x/example.notes/people?q=bo", nil, &f, 200)
	if !has(f, "bob") {
		t.Fatalf("alice finds her team: %+v", f)
	}
	alice.must("GET", "/api/v1/x/example.notes/people?q=car", nil, &f, 200)
	if len(f.People) != 0 {
		t.Fatalf("alice finds a person outside her groups: %+v", f)
	}
	// nobody walks through all people without a search
	alice.must("GET", "/api/v1/x/example.notes/people?q=b", nil, nil, 400)
	admin.must("GET", "/api/v1/x/example.notes/people?q=car", nil, &f, 200)
	if !has(f, "carol") {
		t.Fatalf("the administrator finds everybody: %+v", f)
	}

	// cards: by handle, reference and address, with the address the
	// person may see
	var card struct {
		ID       int64          `json:"id"`
		Email    string         `json:"email"`
		Language string         `json:"language"`
		TimeZone string         `json:"time_zone"`
		Card     map[string]any `json:"card"`
	}
	for _, who := range []string{"bob@local", "bob", "bob@example.com", fmt.Sprintf("ewiki:user:%d", ids["bob"])} {
		alice.must("GET", "/api/v1/x/example.notes/people/"+who, nil, &card, 200)
		if card.ID != ids["bob"] || card.Email != "bob@example.com" || card.Language != "de" || card.TimeZone != "Europe/Vienna" {
			t.Fatalf("%s: %+v", who, card)
		}
	}
	// a person outside her groups is not there, whichever way she asks
	for _, who := range []string{"carol@local", "carol@example.com", fmt.Sprintf("ewiki:user:%d", ids["carol"]), "nobody@example.com"} {
		alice.must("GET", "/api/v1/x/example.notes/people/"+who, nil, nil, 404)
	}
	// addresses only where the person may see them
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"people": map[string]any{"email_visibility": "nobody"}}, nil, 200)
	alice.must("GET", "/api/v1/x/example.notes/people/bob@local", nil, &card, 200)
	if card.Email != "" {
		t.Fatalf("an address nobody may see: %+v", card)
	}
	alice.must("GET", "/api/v1/x/example.notes/people/bob@example.com", nil, nil, 404)
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"people": map[string]any{"email_visibility": "users"}}, nil, 200)

	// the cards count against core.people.views_per_hour, as on the
	// person page
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.people.views_per_hour": 10}}, nil, 200)
	limited := false
	for range 12 { // at most 10 cards in the hour, some used above
		if alice.do("GET", "/api/v1/x/example.notes/people/bob@local", nil, nil) == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("no limit of cards per hour")
	}

	// roles: alice sees her own; the people with a role only for who
	// manages roles (here the administrator), also through a group
	var roles struct {
		Roles []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"roles"`
	}
	alice.must("GET", "/api/v1/x/example.notes/roles", nil, &roles, 200)
	if len(roles.Roles) != 1 || roles.Roles[0].ID != role.ID || roles.Roles[0].Name != "Note takers" {
		t.Fatalf("the roles alice sees: %+v", roles)
	}
	alice.must("GET", fmt.Sprintf("/api/v1/x/example.notes/roles/%d/members", role.ID), nil, nil, 404)
	var clubRole, club idResp
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Club", "permissions": []string{}}, &clubRole, 201)
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Club members", "roles": []int64{clubRole.ID}}, &club, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/groups/%d/members/%d", club.ID, ids["carol"]), nil, nil, 204)
	var members struct {
		Members []string `json:"members"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/roles/%d/members", role.ID), nil, &members, 200)
	if strings.Join(members.Members, ",") != "alice@local,bob@local,carol@local" {
		t.Fatalf("the people with the role: %+v", members)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/roles/%d/members", clubRole.ID), nil, &members, 200)
	if strings.Join(members.Members, ",") != "carol@local" {
		t.Fatalf("the people with a role through a group: %+v", members)
	}
	admin.must("GET", "/api/v1/x/example.notes/roles?q=clu", nil, &roles, 200)
	if len(roles.Roles) != 1 || roles.Roles[0].ID != clubRole.ID {
		t.Fatalf("a search in the roles: %+v", roles)
	}
}
