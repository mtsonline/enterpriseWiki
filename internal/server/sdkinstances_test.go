package server_test

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKInstances: permissions of the instances of an SDK plugin's
// element type (the example's greeting cards). They are given on one
// instance like those of a blog, and an action checked on an instance
// runs only for who has the permission on exactly that instance, and only
// for elements of that type.
func TestSDKInstances(t *testing.T) {
	program := filepath.Join(t.TempDir(), "hello")
	build := exec.Command("go", "build", "-o", program, "./examples/hello")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	var open cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	newCard := func(to string) int64 {
		var el elem
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "example.hello.card", "title": "Card " + to, "lang": "en",
			"body": map[string]any{"format": "markdown", "source": "Hi", "fields": map[string]any{"to": to}}}, &el, 201)
		return el.ID
	}
	card, other := newCard("Ann"), newCard("Ben")
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Page", "body": htmlBody("<p>a</p>")}, &page, 201)
	for _, u := range []string{"mara", "olaf"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": "Passw0rd!x-" + u, "display_name": u}, nil, 201)
	}
	mara, olaf := e.client(), e.client()
	mara.login("mara", "Passw0rd!x-mara")
	olaf.login("olaf", "Passw0rd!x-olaf")

	// the card offers its permissions like every instance
	var rights struct {
		Available []struct {
			Key string `json:"key"`
		} `json:"available"`
		Manage bool `json:"manage"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d/rights", card), nil, &rights, 200)
	keys := []string{}
	for _, a := range rights.Available {
		keys = append(keys, a.Key)
	}
	if !rights.Manage || !slices.Equal(keys, []string{"example.hello.card.manage", "example.hello.card.sign"}) {
		t.Fatalf("the rights of a card: %+v", rights)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/rights", card), map[string]any{"rules": []map[string]any{
		{"subject_type": "user", "subject_name": "mara", "actions": []string{"example.hello.card.sign"}}}}, nil, 200)

	sign := func(c *client, id int64) int {
		return c.do("POST", fmt.Sprintf("/api/v1/x/example.hello/cards/%d/sign", id), nil, nil)
	}
	type answer struct {
		Card    string `json:"card"`
		By      string `json:"by"`
		Manages bool   `json:"manages"`
	}
	// the plugin asks the host whether the person also manages this card
	var signed answer
	mara.must("POST", fmt.Sprintf("/api/v1/x/example.hello/cards/%d/sign", card), nil, &signed, 200)
	if signed.By != "mara" || signed.Card != fmt.Sprint(card) || signed.Manages {
		t.Fatalf("signed by mara: %+v", signed)
	}
	var byAdmin answer
	admin.must("POST", fmt.Sprintf("/api/v1/x/example.hello/cards/%d/sign", card), nil, &byAdmin, 200)
	if !byAdmin.Manages {
		t.Fatalf("signed by the administrator: %+v", byAdmin)
	}
	for name, c := range map[string]struct {
		who  *client
		id   int64
		want int
	}{
		"without the permission":         {olaf, card, 403},
		"another card":                   {mara, other, 403},
		"a page of another type":         {mara, page.ID, 403},
		"an element that does not exist": {mara, 999999, 404},
	} {
		if code := sign(c.who, c.id); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	// a block whose setting chooses a card: the list offers only the cards
	// the person may sign, and saving the page checks it again
	var pages cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Pages"}}, &pages, 201)
	for _, u := range []string{"mara", "olaf"} {
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", pages.ID), map[string]any{"subject_type": "user", "subject_name": u, "preset": "editor"}, nil, 201)
	}
	var offered struct {
		Items []struct {
			ID    int64  `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	mara.must("GET", "/api/v1/instances?type=example.hello.card&permission=example.hello.card.sign", nil, &offered, 200)
	if len(offered.Items) != 1 || offered.Items[0].ID != card || offered.Items[0].Title != "Card Ann" {
		t.Fatalf("the cards offered to mara: %+v", offered)
	}
	olaf.must("GET", "/api/v1/instances?type=example.hello.card&permission=example.hello.card.sign", nil, &offered, 200)
	if len(offered.Items) != 0 {
		t.Fatalf("the cards offered to olaf: %+v", offered)
	}
	if code := mara.do("GET", "/api/v1/instances?type=example.hello.card&permission=example.hello.use", nil, nil); code != 400 {
		t.Fatalf("a permission that is not one of instances: %d", code)
	}
	block := func(id int64) map[string]string {
		return map[string]string{"format": "markdown", "source": fmt.Sprintf("Intro\n\n::example.hello.card-greeting{card=\"%d\"}\n", id)}
	}
	var greeted elem
	mara.must("POST", "/api/v1/elements", map[string]any{"category_id": pages.ID, "type": "core.html", "title": "Greeted", "body": block(card)}, &greeted, 201)
	for name, c := range map[string]struct {
		who *client
		id  int64
	}{"a card she may not sign": {mara, other}, "without the permission": {olaf, card}, "a page of another type": {mara, page.ID}, "no page": {mara, 999999}} {
		if code := c.who.do("POST", "/api/v1/elements", map[string]any{"category_id": pages.ID, "type": "core.html", "title": "Bad", "body": block(c.id)}, nil); code != 403 {
			t.Errorf("a block for %s: %d", name, code)
		}
	}
	// olaf edits the page around the block mara placed: it stays
	var view struct {
		Rev int `json:"rev"`
	}
	olaf.must("GET", fmt.Sprintf("/api/v1/elements/%d", greeted.ID), nil, &view, 200)
	olaf.must("PUT", fmt.Sprintf("/api/v1/elements/%d", greeted.ID), map[string]any{"lang": "en", "title": "Greeted", "base_rev": view.Rev,
		"body": map[string]string{"format": "markdown", "source": fmt.Sprintf("Intro, longer\n\n::example.hello.card-greeting{card=\"%d\"}\n", card)}}, nil, 200)
	// a second copy of it is a new use
	if code := olaf.do("PUT", fmt.Sprintf("/api/v1/elements/%d", greeted.ID), map[string]any{"lang": "en", "title": "Greeted",
		"body": map[string]string{"format": "markdown", "source": fmt.Sprintf("::example.hello.card-greeting{card=\"%d\"}\n\n::example.hello.card-greeting{card=\"%d\"}\n", card, card)}}, nil); code != 403 {
		t.Fatalf("olaf copies the block: %d", code)
	}

	// mara may sign, not manage: she cannot give herself more
	if code := mara.do("PUT", fmt.Sprintf("/api/v1/elements/%d/rights", card), map[string]any{"rules": []map[string]any{
		{"subject_type": "user", "subject_name": "mara", "actions": []string{"example.hello.card.manage"}}}}, nil); code != 403 {
		t.Fatalf("a person without manage changes the rights: %d", code)
	}
}
