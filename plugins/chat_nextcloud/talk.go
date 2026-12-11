package chat_nextcloud

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The bot API of Nextcloud Talk (capability bots-v1): Talk calls the wiki
// with a webhook for every message in a conversation where the bot is
// enabled, the wiki answers with its own call. Both directions are signed
// with HMAC-SHA256 and the secret given to `occ talk:bot:install`.

// reRoom is the form of a conversation token.
var reRoom = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)

// sign returns the signature of the bot API: HMAC-SHA256 over the random
// value and the signed text, in hex.
func sign(secret []byte, random, text string) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(random))
	m.Write([]byte(text))
	return hex.EncodeToString(m.Sum(nil))
}

// verify checks the signature of a webhook (over random and body) in
// constant time.
func verify(secret []byte, random, signature string, body []byte) bool {
	if len(secret) == 0 || len(random) < 32 || len(random) > 128 {
		return false
	}
	want := sign(secret, random, string(body))
	return hmac.Equal([]byte(want), []byte(strings.ToLower(signature)))
}

// newRandom returns 64 hex characters for a signature or a reference.
func newRandom() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// activity is a webhook of Talk (Activity Streams 2.0).
type activity struct {
	Type  string `json:"type"`
	Actor struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"actor"`
	Object struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		Name      string `json:"name"`
		Content   string `json:"content"`
		MediaType string `json:"mediaType"`
	} `json:"object"`
	Target struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"target"`
}

// text returns the text of a chat message ("" for anything else). The
// content is itself JSON: {"message": "...", "parameters": {...}}.
func (a activity) text() string {
	if a.Type != "Create" || a.Object.Type != "Note" {
		return ""
	}
	var c struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(a.Object.Content), &c) != nil {
		return ""
	}
	return c.Message
}

// client sends messages of the bot to one Nextcloud.
type client struct {
	base   string // https://cloud.example.com (no trailing slash)
	secret []byte
	http   *http.Client
}

// maxMessage is the longest message Talk takes.
const maxMessage = 32000

// send posts message to the conversation room. reference makes a repeated
// send of the same message recognisable for Talk.
func (c *client) send(ctx context.Context, room, message, reference string) error {
	if !reRoom.MatchString(room) {
		return fmt.Errorf("invalid conversation %q", room)
	}
	if len(message) > maxMessage {
		message = message[:maxMessage]
	}
	body, err := json.Marshal(map[string]any{"message": message, "referenceId": reference})
	if err != nil {
		return err
	}
	random := newRandom()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/ocs/v2.php/apps/spreed/api/v1/bot/"+url.PathEscape(room)+"/message", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("OCS-APIRequest", "true")
	req.Header.Set("X-Nextcloud-Talk-Bot-Random", random)
	req.Header.Set("X-Nextcloud-Talk-Bot-Signature", sign(c.secret, random, message))
	res, err := c.http.Do(req) // #nosec G704 -- the address of the Nextcloud server the administration set
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	switch res.StatusCode {
	case http.StatusCreated, http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return permanent{fmt.Errorf("Nextcloud Talk refused the bot (401): is the bot enabled in the conversation and the secret right?")}
	case http.StatusNotFound:
		return permanent{fmt.Errorf("Nextcloud Talk does not know the conversation (404)")}
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		return permanent{fmt.Errorf("Nextcloud Talk refused the message (%d)", res.StatusCode)}
	}
	return fmt.Errorf("Nextcloud Talk answered %d", res.StatusCode)
}

// status checks that the address is a Nextcloud that is installed and not
// in maintenance (status.php, no sign-in needed).
func (c *client) status(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/status.php", nil)
	if err != nil {
		return "", err
	}
	res, err := c.http.Do(req) // #nosec G704 -- the address of the Nextcloud server the administration set
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var s struct {
		Installed   bool   `json:"installed"`
		Maintenance bool   `json:"maintenance"`
		Version     string `json:"versionstring"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&s) != nil {
		return "", fmt.Errorf("no Nextcloud at this address (status.php answered %d)", res.StatusCode)
	}
	if !s.Installed || s.Maintenance {
		return s.Version, fmt.Errorf("Nextcloud %s is not ready (installed %v, maintenance %v)", s.Version, s.Installed, s.Maintenance)
	}
	return s.Version, nil
}

// permanent marks an error that another attempt would not change.
type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }
