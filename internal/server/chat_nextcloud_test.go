package server_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// talkFake is a Nextcloud Talk for the tests: it answers status.php and
// takes messages of the bot, checking their signature like Talk does.
type talkFake struct {
	secret string
	mu     sync.Mutex
	sent   map[string][]string // conversation -> messages
	bad    int                 // messages with a wrong signature
}

func (f *talkFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/status.php" {
		_, _ = w.Write([]byte(`{"installed":true,"maintenance":false,"versionstring":"32.0.0"}`))
		return
	}
	room, ok := strings.CutPrefix(r.URL.Path, "/ocs/v2.php/apps/spreed/api/v1/bot/")
	room, ok2 := strings.CutSuffix(room, "/message")
	if !ok || !ok2 || r.Method != http.MethodPost || r.Header.Get("OCS-APIRequest") != "true" {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Message     string `json:"message"`
		ReferenceID string `json:"referenceId"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &in)
	m := hmac.New(sha256.New, []byte(f.secret))
	m.Write([]byte(r.Header.Get("X-Nextcloud-Talk-Bot-Random") + in.Message))
	f.mu.Lock()
	defer f.mu.Unlock()
	if !hmac.Equal([]byte(hex.EncodeToString(m.Sum(nil))), []byte(r.Header.Get("X-Nextcloud-Talk-Bot-Signature"))) || len(in.ReferenceID) != 64 {
		f.bad++
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.sent[room] = append(f.sent[room], in.Message)
	w.WriteHeader(http.StatusCreated)
}

func (f *talkFake) messages(room string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent[room]...)
}

// TestChatNextcloud: linking a Talk account with a code, signed webhooks
// (sender, signature, replays), notifications in the linked conversation
// with retries, search with the rights of the linked person and only in
// the linked conversation.
func TestChatNextcloud(t *testing.T) {
	if os.Getenv("EWIKI_TEST_DATABASE_URL") == "" {
		t.Skip("needs EWIKI_TEST_DATABASE_URL")
	}
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	const secret = "a-long-random-secret-of-the-bot-for-the-tests-0123456789"
	fake := &talkFake{secret: secret, sent: map[string][]string{}}
	talk := httptest.NewServer(fake)
	defer talk.Close()

	// not set up: no code, no webhook
	var rea struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rea", "password": "Passw0rd!Passw0rd"}, &rea, 201)
	u := e.client()
	u.login("rea", "Passw0rd!Passw0rd")
	u.must("POST", "/api/v1/x/chat.nextcloud/me/code", nil, nil, 409)

	// http only when allowed on purpose
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"chat.nextcloud": map[string]any{"url": talk.URL, "bot_secret": secret}}}, nil, 200)
	admin.must("POST", "/api/v1/x/chat.nextcloud/test", nil, nil, 400)
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"chat.nextcloud": map[string]any{"url": talk.URL, "bot_secret": secret, "insecure_http": true}}}, nil, 200)
	var ver map[string]string
	admin.must("POST", "/api/v1/x/chat.nextcloud/test", nil, &ver, 200)
	if ver["version"] != "32.0.0" {
		t.Fatalf("test: %v", ver)
	}
	u.must("GET", "/api/v1/x/chat.nextcloud/status", nil, nil, 403)

	// a webhook as Talk sends it
	hook := func(backend, sig, random string, a map[string]any) int {
		t.Helper()
		body, _ := json.Marshal(a)
		if random == "" {
			random = hex.EncodeToString([]byte(fmt.Sprintf("%032d", nextRandom())))
		}
		if sig == "" {
			m := hmac.New(sha256.New, []byte(secret))
			m.Write([]byte(random))
			m.Write(body)
			sig = hex.EncodeToString(m.Sum(nil))
		}
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/chat.nextcloud/webhook", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Nextcloud-Talk-Backend", backend)
		req.Header.Set("X-Nextcloud-Talk-Random", random)
		req.Header.Set("X-Nextcloud-Talk-Signature", sig)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	say := func(user, room, text string) map[string]any {
		content, _ := json.Marshal(map[string]any{"message": text, "parameters": map[string]any{}})
		return map[string]any{"type": "Create",
			"actor":  map[string]any{"type": "Person", "id": "users/" + user, "name": user},
			"object": map[string]any{"type": "Note", "id": "1", "name": "message", "content": string(content), "mediaType": "text/markdown"},
			"target": map[string]any{"type": "Collection", "id": room, "name": "Note to self"}}
	}
	deliver := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(context.Background(), "chat.nextcloud.outbox"); err != nil {
			t.Fatal(err)
		}
	}

	// a code of the wiki, sent to the bot from Talk, links the accounts
	var code struct {
		Code    string `json:"code"`
		Command string `json:"command"`
	}
	u.must("POST", "/api/v1/x/chat.nextcloud/me/code", nil, &code, 201)
	// the checks before anything else: sender, signature, replay
	if st := hook("https://other.example.com", "", "", say("rea.talk", "roomA1", code.Command)); st != 403 {
		t.Fatalf("webhook from another Nextcloud: %d", st)
	}
	if st := hook(talk.URL, strings.Repeat("0", 64), "", say("rea.talk", "roomA1", code.Command)); st != 403 {
		t.Fatalf("webhook with a wrong signature: %d", st)
	}
	random := hex.EncodeToString([]byte("a random value of 32 characters!"))
	if st := hook(talk.URL, "", random, say("rea.talk", "roomA1", code.Command)); st != 200 {
		t.Fatalf("webhook: %d", st)
	}
	if st := hook(talk.URL, "", random, say("rea.talk", "roomA1", code.Command)); st != 403 {
		t.Fatalf("the same webhook again (replay): %d", st)
	}
	var link struct {
		Linked       bool   `json:"linked"`
		TalkUser     string `json:"talk_user"`
		Conversation string `json:"conversation"`
		FullText     bool   `json:"full_text"`
	}
	u.must("GET", "/api/v1/x/chat.nextcloud/me", nil, &link, 200)
	if !link.Linked || link.TalkUser != "users/rea.talk" || link.Conversation != "Note to self" || link.FullText {
		t.Fatalf("link: %+v", link)
	}
	// the code is used up
	if st := hook(talk.URL, "", "", say("mallory", "roomM1", code.Command)); st != 200 {
		t.Fatal(st)
	}
	deliver()
	if m := fake.messages("roomA1"); len(m) != 1 || !strings.Contains(m[0], "Note to self") {
		t.Fatalf("answer to linking: %q", m)
	}
	if m := fake.messages("roomM1"); len(m) != 1 || !strings.Contains(m[0], "not valid") {
		t.Fatalf("answer to a used code: %q", m)
	}

	// a notification goes to the linked conversation: title and link only
	if _, err := e.app.Notify.Send(context.Background(), []int64{rea.ID}, notify.Message{Kind: "share", Link: "/e/1",
		Text: func(string) (string, string) { return "Shared: the plan", "secret details of the plan" }}); err != nil {
		t.Fatal(err)
	}
	deliver()
	m := fake.messages("roomA1")
	if len(m) != 2 || !strings.Contains(m[1], "Shared: the plan") || !strings.Contains(m[1], "/e/1") || strings.Contains(m[1], "secret details") {
		t.Fatalf("notification: %q", m)
	}
	// with the text only when chosen; nothing when switched off
	u.must("PUT", "/api/v1/x/chat.nextcloud/me", map[string]any{"full_text": true}, nil, 204)
	_, _ = e.app.Notify.Send(context.Background(), []int64{rea.ID}, notify.Message{Kind: "share", Link: "/e/1",
		Text: func(string) (string, string) { return "Shared again", "the details" }})
	u.must("PUT", "/api/v1/x/chat.nextcloud/me", map[string]any{"notify": false}, nil, 204)
	_, _ = e.app.Notify.Send(context.Background(), []int64{rea.ID}, notify.Message{Kind: "share", Link: "/e/1",
		Text: func(string) (string, string) { return "Not sent", "" }})
	deliver()
	m = fake.messages("roomA1")
	if len(m) != 3 || !strings.Contains(m[2], "the details") {
		t.Fatalf("notifications: %q", m)
	}

	// search: with the rights of the linked person, only in the linked conversation
	var open, closed struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": rea.ID, "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Quokka visible", "lang": "en",
		"body": map[string]any{"format": "markdown", "source": "quokka"}}, nil, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Quokka hidden", "lang": "en",
		"body": map[string]any{"format": "markdown", "source": "quokka"}}, nil, 201)
	hook(talk.URL, "", "", say("rea.talk", "roomA1", "/wiki search quokka"))
	hook(talk.URL, "", "", say("rea.talk", "roomGroup1", "/wiki search quokka"))
	hook(talk.URL, "", "", say("rea.talk", "roomA1", "hello, no command"))
	deliver()
	m = fake.messages("roomA1")
	if len(m) != 4 || !strings.Contains(m[3], "Quokka visible") || strings.Contains(m[3], "hidden") {
		t.Fatalf("search: %q", m)
	}
	if g := fake.messages("roomGroup1"); len(g) != 1 || strings.Contains(g[0], "Quokka") {
		t.Fatalf("search in another conversation: %q", g)
	}

	// a refused message is dropped, a failing one waits
	fake.mu.Lock()
	fake.secret = "another"
	fake.mu.Unlock()
	hook(talk.URL, "", "", say("rea.talk", "roomA1", "/wiki"))
	deliver()
	var pending int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM plugin_chat_nextcloud_outbox`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("outbox after a refused message: %d %v", pending, err)
	}
	if fake.bad != 1 {
		t.Fatalf("refused: %d", fake.bad)
	}

	// end the link (audited); the bot no longer searches for this account
	u.must("DELETE", "/api/v1/x/chat.nextcloud/me", nil, nil, 204)
	u.must("DELETE", "/api/v1/x/chat.nextcloud/me", nil, nil, 404)
	var n int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action IN ('chat.nextcloud.link','chat.nextcloud.unlink')`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("audit: %d %v", n, err)
	}
}

var randomSeq struct {
	sync.Mutex
	n int
}

// nextRandom numbers the random values of the test webhooks.
func nextRandom() int {
	randomSeq.Lock()
	defer randomSeq.Unlock()
	randomSeq.n++
	return randomSeq.n
}

// TestChatNextcloudReal runs the bot against a real Nextcloud with Talk
// (tests/nextcloud/start.sh): the bot is installed with occ, alice links
// her account by sending the code in a conversation, gets a notification
// there and searches. Without EWIKI_TEST_NEXTCLOUD_URL it is skipped.
func TestChatNextcloudReal(t *testing.T) {
	base := os.Getenv("EWIKI_TEST_NEXTCLOUD_URL")
	if os.Getenv("EWIKI_TEST_DATABASE_URL") == "" || base == "" {
		t.Skip("needs EWIKI_TEST_DATABASE_URL and EWIKI_TEST_NEXTCLOUD_URL (tests/nextcloud/start.sh)")
	}
	container, ncUser, ncPW := os.Getenv("EWIKI_TEST_NEXTCLOUD_CONTAINER"), os.Getenv("EWIKI_TEST_NEXTCLOUD_USER"), os.Getenv("EWIKI_TEST_NEXTCLOUD_PASSWORD")
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	secret := strings.Repeat("0123456789abcdef", 4)
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"chat.nextcloud": map[string]any{"url": base, "bot_secret": secret, "insecure_http": true}}}, nil, 200)
	admin.must("POST", "/api/v1/x/chat.nextcloud/test", nil, nil, 200)

	occ := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", append([]string{"exec", "-u", "www-data", container, "php", "occ"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("occ %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	// the OCS API of Talk as alice
	ocs := func(method, path string, form url.Values) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(method, base+"/ocs/v2.php/apps/spreed/api/"+path, strings.NewReader(form.Encode()))
		req.SetBasicAuth(ncUser, ncPW)
		req.Header.Set("OCS-APIRequest", "true")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct {
			OCS struct {
				Data any `json:"data"`
			} `json:"ocs"`
		}
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode >= 300 || json.Unmarshal(body, &out) != nil {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, body)
		}
		if m, ok := out.OCS.Data.(map[string]any); ok {
			return m
		}
		return map[string]any{"list": out.OCS.Data}
	}
	// the bot, installed as the administration of Nextcloud does it
	hook := e.srv.URL + "/api/v1/x/chat.nextcloud/webhook"
	// talk:bot:install answers in words ("Bot installed", "ID: 3"), some
	// versions also as JSON; the list of bots says it for sure
	installed := occ("talk:bot:install", "--feature", "webhook", "--feature", "response", "Wiki", secret, hook)
	var bots []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	list := occ("talk:bot:list", "--output=json")
	if err := json.Unmarshal([]byte(list), &bots); err != nil {
		t.Fatalf("bots: %v\n%s", err, list)
	}
	var bot struct{ ID int }
	for _, b := range bots {
		if b.URL == hook || b.Name == "Wiki" {
			bot.ID = b.ID
		}
	}
	if bot.ID == 0 {
		t.Fatalf("bot not installed: %s\n%s", installed, list)
	}
	room := ocs("POST", "v4/room", url.Values{"roomType": {"3"}, "roomName": {"Wiki test"}})
	token, _ := room["token"].(string)
	if token == "" {
		t.Fatalf("room: %v", room)
	}
	occ("talk:bot:setup", fmt.Sprint(bot.ID), token)
	say := func(text string) { ocs("POST", "v1/chat/"+token, url.Values{"message": {text}}) }
	// the messages of the bot in the conversation (polled: Talk may send
	// the webhook in the background)
	botSaid := func(want string) string {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for time.Now().Before(deadline) {
			_ = e.app.Workers.RunOnce(context.Background(), "chat.nextcloud.outbox")
			list, _ := ocs("GET", "v1/chat/"+token+"?lookIntoFuture=0&limit=50", nil)["list"].([]any)
			for _, x := range list {
				m, _ := x.(map[string]any)
				if m["actorType"] == "bots" && strings.Contains(fmt.Sprint(m["message"]), want) {
					return fmt.Sprint(m["message"])
				}
			}
			time.Sleep(time.Second)
		}
		t.Fatalf("the bot did not say %q", want)
		return ""
	}

	// alice links the wiki account rea
	var rea struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rea", "password": "Passw0rd!Passw0rd"}, &rea, 201)
	u := e.client()
	u.login("rea", "Passw0rd!Passw0rd")
	var code struct {
		Command string `json:"command"`
	}
	u.must("POST", "/api/v1/x/chat.nextcloud/me/code", nil, &code, 201)
	say(code.Command)
	botSaid("Wiki test")
	var link struct {
		Linked   bool   `json:"linked"`
		TalkUser string `json:"talk_user"`
	}
	u.must("GET", "/api/v1/x/chat.nextcloud/me", nil, &link, 200)
	if !link.Linked || link.TalkUser != "users/"+ncUser {
		t.Fatalf("link: %+v", link)
	}
	// a notification arrives in Talk
	if _, err := e.app.Notify.Send(context.Background(), []int64{rea.ID}, notify.Message{Kind: "share", Link: "/e/1",
		Text: func(string) (string, string) { return "Shared: the real plan", "" }}); err != nil {
		t.Fatal(err)
	}
	botSaid("Shared: the real plan")
	// search with the rights of rea
	var cat struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &cat, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "user", "subject_id": rea.ID, "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "Wombat page", "lang": "en",
		"body": map[string]any{"format": "markdown", "source": "wombat"}}, nil, 201)
	say("/wiki search wombat")
	botSaid("Wombat page")
}
