package sdkplugins

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckInbound: an inbound endpoint is called by another system only,
// with a verification the host offers, a secret from a secret field of the
// settings, and no header that carries credentials or the caller's
// address.
func TestCheckInbound(t *testing.T) {
	settings := map[string]any{"properties": map[string]any{"hook_secret": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}}}
	endpoint := func(change func(*pluginv1.Action)) *pluginv1.Manifest {
		a := &pluginv1.Action{Id: "acme.x.hook", Category: pluginv1.Action_CATEGORY_PROTOCOL, Method: "POST", Path: "hook",
			Inbound: &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_HMAC_SHA256, SignatureHeader: "X-Signature",
				TimestampHeader: "X-Timestamp", SignedPayload: "{timestamp}.{body}", KeySetting: "hook_secret", PassHeaders: []string{"X-Event"}}}
		if change != nil {
			change(a)
		}
		return &pluginv1.Manifest{Id: "acme.x", Actions: []*pluginv1.Action{a}}
	}
	if err := checkInbound(endpoint(nil), settings); err != nil {
		t.Fatalf("a signed endpoint: %v", err)
	}
	if err := checkInbound(endpoint(func(a *pluginv1.Action) {
		a.Inbound = &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_TOKEN, SignatureHeader: "X-Token", KeySetting: "hook_secret"}
	}), settings); err != nil {
		t.Fatalf("a token: %v", err)
	}
	// the ways of real services: a prefix and Base64 in Authorization
	// (Teams), a header in what is signed (Nextcloud Talk)
	if err := checkInbound(endpoint(func(a *pluginv1.Action) {
		a.Inbound = &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_HMAC_SHA256, SignatureHeader: "Authorization", SignaturePrefix: "HMAC ",
			SignatureEncoding: pluginv1.Inbound_ENCODING_BASE64, KeyEncoding: pluginv1.Inbound_KEY_ENCODING_BASE64, KeySetting: "hook_secret"}
	}), settings); err != nil {
		t.Fatalf("Teams: %v", err)
	}
	if err := checkInbound(endpoint(func(a *pluginv1.Action) {
		a.Inbound = &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_HMAC_SHA256, SignatureHeader: "X-Nextcloud-Talk-Signature",
			SignedPayload: "{header:X-Nextcloud-Talk-Random}{body}", KeySetting: "hook_secret"}
	}), settings); err != nil {
		t.Fatalf("Nextcloud Talk: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*pluginv1.Action)
		want   string
	}{
		"no category":   {func(a *pluginv1.Action) { a.Category = pluginv1.Action_CATEGORY_ACTION }, "both"},
		"no inbound":    {func(a *pluginv1.Action) { a.Inbound = nil }, "both"},
		"get":           {func(a *pluginv1.Action) { a.Method = "GET" }, "POST or PUT"},
		"public":        {func(a *pluginv1.Action) { a.Public = true }, "no permission"},
		"permission":    {func(a *pluginv1.Action) { a.Permission = &pluginv1.Permission{Key: "acme.x.use"} }, "no permission"},
		"jwt":           {func(a *pluginv1.Action) { a.Inbound.Verification = pluginv1.Inbound_VERIFICATION_JWT }, "not supported"},
		"by the plugin": {func(a *pluginv1.Action) { a.Inbound.Verification = pluginv1.Inbound_VERIFICATION_PLUGIN }, "not supported"},
		"none":          {func(a *pluginv1.Action) { a.Inbound.Verification = 0 }, "needs a verification"},
		"cookie":        {func(a *pluginv1.Action) { a.Inbound.SignatureHeader = "Cookie" }, "signature_header"},
		"authorization": {func(a *pluginv1.Action) { a.Inbound.TimestampHeader = "Authorization" }, "timestamp_header"},
		"signed cookie": {func(a *pluginv1.Action) { a.Inbound.SignedPayload = "{header:Cookie}{body}" }, "not a header the host reads"},
		"prefix":        {func(a *pluginv1.Action) { a.Inbound.SignaturePrefix = "sha256=<script>" }, "signature_prefix"},
		"token encoded": {func(a *pluginv1.Action) {
			a.Inbound = &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_TOKEN, SignatureHeader: "X-Token", KeySetting: "hook_secret", KeyEncoding: pluginv1.Inbound_KEY_ENCODING_BASE64}
		}, "compared as text"},
		"cookie passed": {func(a *pluginv1.Action) { a.Inbound.PassHeaders = []string{"Cookie"} }, "pass_headers"},
		"address":       {func(a *pluginv1.Action) { a.Inbound.PassHeaders = []string{"X-Forwarded-For"} }, "pass_headers"},
		"twice":         {func(a *pluginv1.Action) { a.Inbound.PassHeaders = []string{"X-Event", "x-event"} }, "pass_headers"},
		"plain key":     {func(a *pluginv1.Action) { a.Inbound.KeySetting = "name" }, "key_setting"},
		"unknown key":   {func(a *pluginv1.Action) { a.Inbound.KeySetting = "other_secret" }, "key_setting"},
		"no timestamp":  {func(a *pluginv1.Action) { a.Inbound.TimestampHeader = "" }, "needs a timestamp_header"},
		"no body":       {func(a *pluginv1.Action) { a.Inbound.SignedPayload = "{timestamp}" }, "signs the {body}"},
		"placeholder":   {func(a *pluginv1.Action) { a.Inbound.SignedPayload = "{method}{body}" }, "knows {timestamp}, {body} and {header:Name}"},
		"tolerance":     {func(a *pluginv1.Action) { a.Inbound.ToleranceSeconds = 3600 }, "tolerance_seconds"},
		"jwks":          {func(a *pluginv1.Action) { a.Inbound.JwksSetting = "jwks_url" }, "belong to verification JWT"},
		"token signs":   {func(a *pluginv1.Action) { a.Inbound.Verification = pluginv1.Inbound_VERIFICATION_TOKEN }, "signs nothing"},
	} {
		if err := checkInbound(endpoint(c.change), settings); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// TestVerifyInbound: only a request signed with the secret, with a fresh
// timestamp, passes; what it signed is built as the endpoint says.
func TestVerifyInbound(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"text":"hi"}`)
	in := &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_HMAC_SHA256, SignatureHeader: "X-Signature",
		TimestampHeader: "X-Timestamp", SignedPayload: "v0:{timestamp}:{body}"}
	sign := func(secret, ts string, b []byte) string {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte("v0:" + ts + ":"))
		m.Write(b)
		return hex.EncodeToString(m.Sum(nil))
	}
	head := func(sig, ts string) http.Header {
		h := http.Header{}
		h.Set("X-Signature", sig)
		h.Set("X-Timestamp", ts)
		return h
	}
	ts := strconv.FormatInt(now.Unix(), 10)
	v, err := VerifyInbound(in, "s3cret", head(sign("s3cret", ts, body), ts), body, now, time.Hour)
	if err != nil || len(v.Seen) != 32 || v.Keep != 10*time.Minute {
		t.Fatalf("a signed request: %+v %v", v, err)
	}
	old := strconv.FormatInt(now.Add(-6*time.Minute).Unix(), 10)
	for name, c := range map[string]struct {
		secret string
		h      http.Header
		body   []byte
	}{
		"no secret set":   {"", head(sign("", ts, body), ts), body},
		"other secret":    {"s3cret", head(sign("other", ts, body), ts), body},
		"changed body":    {"s3cret", head(sign("s3cret", ts, body), ts), []byte(`{"text":"ho"}`)},
		"old timestamp":   {"s3cret", head(sign("s3cret", old, body), old), body},
		"no signature":    {"s3cret", head("", ts), body},
		"no timestamp":    {"s3cret", head(sign("s3cret", "", body), ""), body},
		"broken encoding": {"s3cret", head("zz"+sign("s3cret", ts, body)[2:], ts), body},
	} {
		var refusal ErrInbound
		if _, err := VerifyInbound(in, c.secret, c.h, c.body, now, time.Hour); !errors.As(err, &refusal) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// Ed25519: the public key of the other system in the settings (hex)
	pub, priv, _ := ed25519.GenerateKey(nil)
	ed := &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_ED25519, SignatureHeader: "X-Signature-Ed25519",
		TimestampHeader: "X-Signature-Timestamp", SignedPayload: "{timestamp}{body}"}
	eh := http.Header{}
	eh.Set("X-Signature-Ed25519", hex.EncodeToString(ed25519.Sign(priv, append([]byte(ts), body...))))
	eh.Set("X-Signature-Timestamp", ts)
	if _, err := VerifyInbound(ed, hex.EncodeToString(pub), eh, body, now, time.Hour); err != nil {
		t.Fatalf("Ed25519: %v", err)
	}
	other, _, _ := ed25519.GenerateKey(nil)
	if _, err := VerifyInbound(ed, hex.EncodeToString(other), eh, body, now, time.Hour); err == nil {
		t.Error("Ed25519 with another key: accepted")
	}

	// a token: no signature to remember, nothing to replay against
	tok := &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_TOKEN, SignatureHeader: "X-Token"}
	th := http.Header{}
	th.Set("X-Token", "t0ken")
	if v, err := VerifyInbound(tok, "t0ken", th, body, now, time.Hour); err != nil || v.Seen != nil {
		t.Fatalf("a token: %+v %v", v, err)
	}
	if _, err := VerifyInbound(tok, "t0ken2", th, body, now, time.Hour); err == nil {
		t.Error("a wrong token: accepted")
	}

	// GitHub: "sha256=" before the hex signature of the body
	gh := &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_HMAC_SHA256, SignatureHeader: "X-Hub-Signature-256", SignaturePrefix: "sha256="}
	mg := hmac.New(sha256.New, []byte("s3cret"))
	mg.Write(body)
	ghh := http.Header{}
	ghh.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mg.Sum(nil)))
	if _, err := VerifyInbound(gh, "s3cret", ghh, body, now, time.Hour); err != nil {
		t.Fatalf("with a prefix: %v", err)
	}
	ghh.Set("X-Hub-Signature-256", hex.EncodeToString(mg.Sum(nil)))
	if _, err := VerifyInbound(gh, "s3cret", ghh, body, now, time.Hour); err == nil {
		t.Error("without the prefix: accepted")
	}
	// Teams: "HMAC " and Base64, the secret in Base64
	teamsKey := []byte("a key of thirty-two bytes, ok!!!")
	tm := &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_HMAC_SHA256, SignatureHeader: "Authorization", SignaturePrefix: "HMAC ",
		SignatureEncoding: pluginv1.Inbound_ENCODING_BASE64, KeyEncoding: pluginv1.Inbound_KEY_ENCODING_BASE64}
	mt := hmac.New(sha256.New, teamsKey)
	mt.Write(body)
	tmh := http.Header{}
	tmh.Set("Authorization", "HMAC "+base64.StdEncoding.EncodeToString(mt.Sum(nil)))
	if _, err := VerifyInbound(tm, base64.StdEncoding.EncodeToString(teamsKey), tmh, body, now, time.Hour); err != nil {
		t.Fatalf("Base64: %v", err)
	}
	if _, err := VerifyInbound(tm, "not base64!", tmh, body, now, time.Hour); err == nil {
		t.Error("a secret that is not Base64: accepted")
	}
	// Nextcloud Talk: the random value of a header, then the body
	talk := &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_HMAC_SHA256, SignatureHeader: "X-Nextcloud-Talk-Signature",
		SignedPayload: "{header:X-Nextcloud-Talk-Random}{body}"}
	mk := hmac.New(sha256.New, []byte("s3cret"))
	mk.Write([]byte("r4nd0m"))
	mk.Write(body)
	th2 := http.Header{}
	th2.Set("X-Nextcloud-Talk-Random", "r4nd0m")
	th2.Set("X-Nextcloud-Talk-Signature", hex.EncodeToString(mk.Sum(nil)))
	if _, err := VerifyInbound(talk, "s3cret", th2, body, now, time.Hour); err != nil {
		t.Fatalf("a header in what is signed: %v", err)
	}
	th2.Set("X-Nextcloud-Talk-Random", "other")
	if _, err := VerifyInbound(talk, "s3cret", th2, body, now, time.Hour); err == nil {
		t.Error("another random value: accepted")
	}

	// without a timestamp a signature is remembered for the replay hours
	plain := &pluginv1.Inbound{Verification: pluginv1.Inbound_VERIFICATION_HMAC_SHA256, SignatureHeader: "X-Hub-Signature"}
	m := hmac.New(sha256.New, []byte("s3cret"))
	m.Write(body)
	ph := http.Header{}
	ph.Set("X-Hub-Signature", hex.EncodeToString(m.Sum(nil)))
	if v, err := VerifyInbound(plain, "s3cret", ph, body, now, 24*time.Hour); err != nil || v.Keep != 24*time.Hour {
		t.Fatalf("without a timestamp: %+v %v", v, err)
	}
}
