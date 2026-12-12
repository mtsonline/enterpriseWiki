package server_test

import (
	"context"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/consent"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// testPurpose is announced once for the tests, as a plugin would.
const testPurpose = "test.consent.reading"

func init() {
	consent.Register(consent.Purpose{ID: testPurpose,
		Title: map[string]string{"en": "Reading statistics with your name", "de": "Lesestatistik mit Ihrem Namen"},
		Text:  map[string]string{"en": "We count which pages you read.", "de": "Wir zählen, welche Seiten Sie lesen."}})
}

// TestConsentPurposes: a purpose of a plugin is asked for only once the
// administration switches it on; people agree or decline (both always
// possible, recorded with an audit entry), withdraw at any time, and are
// asked again for a new version; Given says yes only after consent in the
// version in force; a guest's header never counts for a signed-in person;
// the proof lists every choice; old clients that send no purposes keep
// them.
func TestConsentPurposes(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rita", "password": "Rita-Passw0rd!x", "display_name": "Rita"}, &u, 201)
	rita := e.client()
	rita.login("rita", "Rita-Passw0rd!x")
	given := func(header string) bool {
		t.Helper()
		c := consent.WithGuest(identity.With(identity.WithSite(ctx, e.app.Site), &identity.Principal{UserID: u.ID}), header)
		ok, err := consent.Given(c, e.app.DB, e.app.Config.Get().Consent, testPurpose)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	type mine struct {
		Purposes []struct {
			ID      string `json:"id"`
			Version int    `json:"version"`
			Granted *bool  `json:"granted"`
		} `json:"purposes"`
	}
	var m mine
	// announced but off: nobody is asked, nothing is given
	rita.must("GET", "/api/v1/me/consent", nil, &m, 200)
	if len(m.Purposes) != 0 || given("") {
		t.Fatalf("off: %+v", m)
	}
	var listed []struct {
		ID string `json:"id"`
	}
	admin.must("GET", "/api/v1/admin/consent/purposes", nil, &listed, 200)
	found := false
	for _, p := range listed {
		found = found || p.ID == testPurpose
	}
	if !found {
		t.Fatalf("announced purposes: %+v", listed)
	}
	rita.must("GET", "/api/v1/admin/consent/purposes", nil, nil, 403)
	admin.must("PUT", "/api/v1/admin/consent", map[string]any{"purposes": map[string]any{testPurpose: map[string]any{"enabled": true}}}, nil, 200)
	rita.must("GET", "/api/v1/me/consent", nil, &m, 200)
	if len(m.Purposes) != 1 || m.Purposes[0].Granted != nil || m.Purposes[0].Version != 1 || given("") {
		t.Fatalf("asked: %+v", m)
	}
	// wrong requests
	rita.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": testPurpose, "version": 1}, nil, 400)
	rita.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": "test.consent.other", "version": 1, "granted": true}, nil, 404)
	rita.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": testPurpose, "version": 2, "granted": true}, nil, 409)
	// agree, then withdraw
	rita.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": testPurpose, "version": 1, "granted": true}, nil, 200)
	if !given("") {
		t.Fatal("not given after agreeing")
	}
	rita.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": testPurpose, "version": 1, "granted": false}, nil, 200)
	if given("") {
		t.Fatal("given after withdrawing")
	}
	// a guest's header never counts for a signed-in person
	if given(testPurpose) {
		t.Fatal("the header counted for a signed-in person")
	}
	// for a guest it is the only answer
	guest := consent.WithGuest(identity.WithSite(ctx, e.app.Site), testPurpose)
	if ok, _ := consent.Given(guest, e.app.DB, e.app.Config.Get().Consent, testPurpose); !ok {
		t.Fatal("a guest's consent was not taken")
	}
	if ok, _ := consent.Given(identity.WithSite(ctx, e.app.Site), e.app.DB, e.app.Config.Get().Consent, testPurpose); ok {
		t.Fatal("a guest without a choice counts as agreeing")
	}
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('consent.purpose.grant', 'consent.purpose.decline') AND entity_id = $1`, u.ID).Scan(&audited); err != nil || audited != 2 {
		t.Fatalf("audit entries: %d %v", audited, err)
	}
	// the proof shows the choice
	var proof struct {
		Items []struct {
			Username string `json:"username"`
			Granted  bool   `json:"granted"`
		} `json:"items"`
	}
	admin.must("GET", "/api/v1/admin/consents?purpose="+testPurpose, nil, &proof, 200)
	if len(proof.Items) != 1 || proof.Items[0].Username != "rita" || proof.Items[0].Granted {
		t.Fatalf("proof: %+v", proof)
	}
	admin.must("GET", "/api/v1/admin/consents?purpose=bad%20id", nil, nil, 400)
	// agree again, then a new version asks again and counts nothing yet
	rita.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": testPurpose, "version": 1, "granted": true}, nil, 200)
	admin.must("PUT", "/api/v1/admin/consent", map[string]any{"purposes": map[string]any{testPurpose: map[string]any{"enabled": true, "version": 2}}}, nil, 200)
	rita.must("GET", "/api/v1/me/consent", nil, &m, 200)
	if m.Purposes[0].Version != 2 || m.Purposes[0].Granted != nil || given("") {
		t.Fatalf("new version: %+v", m)
	}
	admin.must("PUT", "/api/v1/admin/consent", map[string]any{"purposes": map[string]any{testPurpose: map[string]any{"enabled": true, "version": 1}}}, nil, 400)
	// a client that sends no purposes keeps them
	admin.must("PUT", "/api/v1/admin/consent", map[string]any{"privacy": map[string]any{"enabled": false}}, nil, 200)
	var site struct {
		Consent struct {
			Purposes []struct {
				ID string `json:"id"`
			} `json:"purposes"`
		} `json:"consent"`
	}
	e.client().must("GET", "/api/v1/site", nil, &site, 200)
	if len(site.Consent.Purposes) != 1 || site.Consent.Purposes[0].ID != testPurpose {
		t.Fatalf("site: %+v", site)
	}
	// nor does one that sends other purposes only: the version stays 2
	admin.must("PUT", "/api/v1/admin/consent", map[string]any{"purposes": map[string]any{}}, nil, 200)
	rita.must("GET", "/api/v1/me/consent", nil, &m, 200)
	if len(m.Purposes) != 1 || m.Purposes[0].Version != 2 {
		t.Fatalf("purposes left out: %+v", m)
	}
	// switched off: nothing is given, whatever was chosen
	rita.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": testPurpose, "version": 2, "granted": true}, nil, 200)
	if !given("") {
		t.Fatal("not given after agreeing to the new version")
	}
	admin.must("PUT", "/api/v1/admin/consent", map[string]any{"purposes": map[string]any{testPurpose: map[string]any{"enabled": false, "version": 2}}}, nil, 200)
	rita.must("GET", "/api/v1/me/consent", nil, &m, 200)
	if given("") || len(m.Purposes) != 0 {
		t.Fatalf("given or asked while off: %+v", m)
	}
}
