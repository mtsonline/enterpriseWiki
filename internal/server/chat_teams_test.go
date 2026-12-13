package server_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// botFramework is the Bot Framework for the tests: OpenID metadata and
// keys (one endorsed for Teams, one not), the token endpoint of Entra and
// the Bot Connector that takes the bot's messages.
type botFramework struct {
	srv          *httptest.Server
	teams, other *rsa.PrivateKey
	appID        string
	secret       string
	mu           sync.Mutex
	sent         map[string][]string // conversation -> messages
	badToken     int
}

func newBotFramework(t *testing.T, appID, secret string) *botFramework {
	f := &botFramework{appID: appID, secret: secret, sent: map[string][]string{}}
	var err error
	if f.teams, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	if f.other, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/metadata", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": "https://api.botframework.com", "jwks_uri": f.srv.URL + "/keys"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		key := func(k *rsa.PrivateKey, kid string, endorse []string) map[string]any {
			b, _ := jose.JSONWebKey{Key: &k.PublicKey, KeyID: kid, Algorithm: "RS256", Use: "sig"}.MarshalJSON()
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			m["endorsements"] = endorse
			return m
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{key(f.teams, "teams", []string{"msteams", "skype"}), key(f.other, "other", []string{"webchat"})}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_id") != f.appID || r.Form.Get("client_secret") != f.secret || r.Form.Get("scope") != "https://api.botframework.com/.default" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "bot-token", "expires_in": 3600})
	})
	mux.HandleFunc("/teams/v3/conversations/{id}/activities", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer bot-token" {
			f.badToken++
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var a struct {
			Type, Text string
		}
		_ = json.NewDecoder(r.Body).Decode(&a)
		f.sent[r.PathValue("id")] = append(f.sent[r.PathValue("id")], a.Text)
		w.WriteHeader(http.StatusCreated)
	})
	f.srv = httptest.NewServer(mux)
	return f
}

func (f *botFramework) messages(conv string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent[conv]...)
}

// token makes a token of the Bot Connector signed with key.
func (f *botFramework) token(t *testing.T, key *rsa.PrivateKey, kid, aud, serviceURL string, exp time.Time) string {
	t.Helper()
	sig, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", kid).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jwt.Signed(sig).Claims(&jwt.Claims{Issuer: "https://api.botframework.com", Audience: jwt.Audience{aud}, Expiry: jwt.NewNumericDate(exp),
		NotBefore: jwt.NewNumericDate(time.Now().Add(-time.Minute))}).Claims(map[string]any{"serviceurl": serviceURL}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestChatTeams: activities are taken only with a valid token of the Bot
// Connector (key endorsed for Teams, issuer, audience, time, service URL),
// from the own tenant and once; linking with a code in the personal chat,
// notifications there, search with the rights of the linked person, and
// nothing of it in group chats.
func TestChatTeams(t *testing.T) {
	if os.Getenv("EWIKI_TEST_DATABASE_URL") == "" {
		t.Skip("needs EWIKI_TEST_DATABASE_URL")
	}
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	const appID, tenant, secret = "11111111-2222-3333-4444-555555555555", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "client-secret-of-the-test-bot"
	f := newBotFramework(t, appID, secret)
	defer f.srv.Close()
	service := f.srv.URL + "/teams/"

	var rea struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rea", "password": "Passw0rd!Passw0rd"}, &rea, 201)
	u := e.client()
	u.login("rea", "Passw0rd!Passw0rd")
	u.must("POST", "/api/v1/x/chat.teams/me/code", nil, nil, 409)
	settings := map[string]any{"app_id": appID, "app_password": secret, "tenant_id": tenant, "openid_metadata": f.srv.URL + "/metadata",
		"token_url": f.srv.URL + "/token", "service_urls": service}
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"chat.teams": settings}}, nil, 200)
	admin.must("POST", "/api/v1/x/chat.teams/test", nil, nil, 400) // http only on purpose
	settings["insecure_http"] = true
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"chat.teams": settings}}, nil, 200)
	admin.must("POST", "/api/v1/x/chat.teams/test", nil, nil, 200)

	const aad, personal, group = "99999999-8888-7777-6666-555555555555", "a:personal-chat-1", "19:group-chat@thread.v2"
	n := 0
	activity := func(conv, convType, text, tenantID, svc string) map[string]any {
		n++
		return map[string]any{"type": "message", "id": fmt.Sprintf("act-%d", n), "channelId": "msteams", "serviceUrl": svc, "text": text,
			"from":         map[string]any{"id": "29:x", "aadObjectId": aad, "name": "Rea"},
			"conversation": map[string]any{"id": conv, "conversationType": convType, "tenantId": tenantID}}
	}
	send := func(token string, a map[string]any) int {
		t.Helper()
		body, _ := json.Marshal(a)
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/chat.teams/messages", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res.StatusCode
	}
	good := func() string { return f.token(t, f.teams, "teams", appID, service, time.Now().Add(time.Hour)) }
	deliver := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(context.Background(), "chat.teams.outbox"); err != nil {
			t.Fatal(err)
		}
	}

	var code struct {
		Code    string `json:"code"`
		Command string `json:"command"`
	}
	u.must("POST", "/api/v1/x/chat.teams/me/code", nil, &code, 201)
	link := func() map[string]any { return activity(personal, "personal", code.Command, tenant, service) }
	// every check of the token, the tenant and the service URL
	for name, st := range map[string]int{
		"no token":            send("", link()),
		"key not for Teams":   send(f.token(t, f.other, "other", appID, service, time.Now().Add(time.Hour)), link()),
		"other audience":      send(f.token(t, f.teams, "teams", "00000000-0000-0000-0000-000000000000", service, time.Now().Add(time.Hour)), link()),
		"expired":             send(f.token(t, f.teams, "teams", appID, service, time.Now().Add(-time.Hour)), link()),
		"other service URL":   send(f.token(t, f.teams, "teams", appID, "https://evil.example/", time.Now().Add(time.Hour)), link()),
		"other tenant":        send(good(), activity(personal, "personal", code.Command, "00000000-0000-0000-0000-000000000000", service)),
		"service not allowed": send(f.token(t, f.teams, "teams", appID, "http://127.0.0.1:1/", time.Now().Add(time.Hour)), activity(personal, "personal", code.Command, tenant, "http://127.0.0.1:1/")),
	} {
		if st != 401 {
			t.Errorf("%s: %d", name, st)
		}
	}
	a := link()
	if st := send(good(), a); st != 200 {
		t.Fatalf("link: %d", st)
	}
	if st := send(good(), a); st != 401 {
		t.Fatalf("the same activity again: %d", st)
	}
	var me struct {
		Linked      bool   `json:"linked"`
		AADObjectID string `json:"aad_object_id"`
	}
	u.must("GET", "/api/v1/x/chat.teams/me", nil, &me, 200)
	if !me.Linked || me.AADObjectID != aad {
		t.Fatalf("link: %+v", me)
	}
	// in a group chat the bot only asks for the personal chat
	send(good(), activity(group, "groupChat", "search quokka", tenant, service))
	deliver()
	if m := f.messages(personal); len(m) != 1 || !strings.Contains(m[0], "linked") {
		t.Fatalf("answer to linking: %q", m)
	}
	if g := f.messages(group); len(g) != 1 || !strings.Contains(g[0], "personal chat") {
		t.Fatalf("group chat: %q", g)
	}
	// a notification: title and link only
	if _, err := e.app.Notify.Send(context.Background(), []int64{rea.ID}, notify.Message{Kind: "share", Link: "/e/1",
		Text: func(string) (string, string) { return "Shared: the plan", "secret details" }}); err != nil {
		t.Fatal(err)
	}
	// search with the rights of rea
	var open, closed struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": rea.ID, "permissions": 1}, nil, 201)
	for _, c := range []struct {
		cat   int64
		title string
	}{{open.ID, "Quokka visible"}, {closed.ID, "Quokka hidden"}} {
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.cat, "type": "core.html", "title": c.title, "lang": "en",
			"body": map[string]any{"format": "markdown", "source": "quokka"}}, nil, 201)
	}
	send(good(), activity(personal, "personal", "<at>Wiki</at> search quokka", tenant, service))
	deliver()
	m := f.messages(personal)
	if len(m) != 3 || !strings.Contains(m[1], "Shared: the plan") || strings.Contains(m[1], "secret details") ||
		!strings.Contains(m[2], "Quokka visible") || strings.Contains(m[2], "hidden") {
		t.Fatalf("notification and search: %q", m)
	}
	if f.badToken != 0 {
		t.Fatalf("messages without the bot's token: %d", f.badToken)
	}
	// end the link (audited)
	u.must("DELETE", "/api/v1/x/chat.teams/me", nil, nil, 204)
	var audits int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action IN ('chat.teams.link','chat.teams.unlink')`).Scan(&audits); err != nil || audits != 2 {
		t.Fatalf("audit: %d %v", audits, err)
	}
}
