package sdkplugins

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Inbound endpoints of SDK plugins (plan-sdk-eingehende-endpunkte-technik.md):
// an action with category PROTOCOL is called by another system (a chat
// service, a webhook), never by a person. The host checks every request
// before the plugin sees it: the signature with the secret from the
// plugin's settings, the age of the timestamp, and that the same signature
// did not come before (replay). A request that fails gets 401 and never
// reaches the plugin. Verification by JWT and by the plugin itself are
// part of the contract but not offered yet.

const (
	// maxPassHeaders bounds the further headers an endpoint passes on.
	maxPassHeaders = 10
	// defaultTolerance and maxTolerance bound the age of a timestamp.
	defaultTolerance = 300
	maxTolerance     = 900
	// maxSignature bounds the header values the host reads.
	maxSignature = 1024
)

// headerName is a header name as RFC 9110 allows it (a token).
var headerName = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,64}$")

// signaturePrefix is the text before a signature ("sha256=", "v0=",
// "HMAC ").
var signaturePrefix = regexp.MustCompile(`^[A-Za-z0-9=:_ -]{1,20}$`)

// headerPlaceholder is {header:Name} in what is signed.
var headerPlaceholder = regexp.MustCompile(`\{header:([^{}]*)\}`)

// refusedHeader reports headers no endpoint may read or pass on: the
// caller's credentials and what the proxy in front says about the caller.
func refusedHeader(name string) bool {
	n := strings.ToLower(name)
	return n == "cookie" || n == "authorization" || n == "proxy-authorization" || n == "host" || n == "forwarded" ||
		strings.HasPrefix(n, "x-forwarded-") || n == "x-real-ip" || n == "x-csrf-token"
}

// checkInbound checks the inbound endpoints of a manifest; settings is the
// schema of the plugin's settings (the secret must be one of its fields).
func checkInbound(mf *pluginv1.Manifest, settings map[string]any) error {
	for _, a := range mf.GetActions() {
		in := a.GetInbound()
		protocol := a.GetCategory() == pluginv1.Action_CATEGORY_PROTOCOL
		switch {
		case in == nil && !protocol:
			continue
		case in == nil || !protocol:
			return fmt.Errorf("action %s: an inbound endpoint has the category PROTOCOL and inbound, both", a.GetId())
		}
		if err := checkEndpoint(a, in, settings); err != nil {
			return fmt.Errorf("action %s: %w", a.GetId(), err)
		}
	}
	return nil
}

func checkEndpoint(a *pluginv1.Action, in *pluginv1.Inbound, settings map[string]any) error {
	if a.GetMethod() != http.MethodPost && a.GetMethod() != http.MethodPut {
		return errors.New("an inbound endpoint takes POST or PUT")
	}
	if a.GetPermission().GetKey() != "" || a.GetSignedIn() || a.GetPublic() {
		return errors.New("an inbound endpoint is called by another system: no permission, signed_in or public")
	}
	switch in.GetVerification() {
	case pluginv1.Inbound_VERIFICATION_HMAC_SHA256, pluginv1.Inbound_VERIFICATION_ED25519, pluginv1.Inbound_VERIFICATION_TOKEN:
	case pluginv1.Inbound_VERIFICATION_JWT, pluginv1.Inbound_VERIFICATION_PLUGIN:
		return fmt.Errorf("verification %s is not supported for SDK plugins yet", in.GetVerification())
	default:
		return errors.New("inbound needs a verification")
	}
	if in.GetJwksSetting() != "" || in.GetIssuerSetting() != "" || in.GetAudienceSetting() != "" {
		return errors.New("jwks_setting, issuer_setting and audience_setting belong to verification JWT")
	}
	for what, h := range map[string]string{"signature_header": in.GetSignatureHeader(), "timestamp_header": in.GetTimestampHeader()} {
		if h == "" && what == "timestamp_header" {
			continue
		}
		// the signature may stand in Authorization (an outgoing webhook of
		// Teams): no session counts at an inbound endpoint, and the plugin
		// never gets the header
		if !headerName.MatchString(h) || (refusedHeader(h) && !(what == "signature_header" && strings.EqualFold(h, "Authorization"))) {
			return fmt.Errorf("%s %q is not a header the host reads", what, h)
		}
	}
	if p := in.GetSignaturePrefix(); p != "" && !signaturePrefix.MatchString(p) {
		return fmt.Errorf("signature_prefix %q: up to 20 letters, digits, spaces and = : _ -", p)
	}
	payload := in.GetSignedPayload()
	if in.GetVerification() == pluginv1.Inbound_VERIFICATION_TOKEN {
		switch {
		case payload != "":
			return errors.New("a token signs nothing: signed_payload is empty")
		case in.GetSignatureEncoding() != pluginv1.Inbound_ENCODING_UNSPECIFIED || in.GetKeyEncoding() != pluginv1.Inbound_KEY_ENCODING_UNSPECIFIED:
			return errors.New("a token is compared as text: no signature_encoding or key_encoding")
		}
	} else if err := checkPayload(payload, in.GetTimestampHeader() != ""); err != nil {
		return err
	}
	if t := in.GetToleranceSeconds(); t < 0 || t > maxTolerance {
		return fmt.Errorf("tolerance_seconds is 1 to %d (0: %d)", maxTolerance, defaultTolerance)
	}
	key := in.GetKeySetting()
	props, _ := settings["properties"].(map[string]any)
	if !config.IsSecretKey(key) || props[key] == nil {
		return fmt.Errorf("key_setting %q is a field of the settings whose name marks a secret (…secret, …_key, …token, …password)", key)
	}
	if len(in.GetPassHeaders()) > maxPassHeaders {
		return fmt.Errorf("pass_headers: at most %d", maxPassHeaders)
	}
	seen := map[string]bool{}
	for _, h := range in.GetPassHeaders() {
		if !headerName.MatchString(h) || refusedHeader(h) || seen[strings.ToLower(h)] {
			return fmt.Errorf("pass_headers: %q is not a header the host passes on (or twice)", h)
		}
		seen[strings.ToLower(h)] = true
	}
	return nil
}

// checkPayload: what is signed is made of {timestamp}, {body},
// {header:Name} and fixed text; {timestamp} only with a timestamp header,
// never a header that carries a session or what a proxy says.
func checkPayload(p string, timestamp bool) error {
	if p == "" {
		return nil // {body}
	}
	for _, m := range headerPlaceholder.FindAllStringSubmatch(p, -1) {
		if !headerName.MatchString(m[1]) || refusedHeader(m[1]) {
			return fmt.Errorf("signed_payload: %q is not a header the host reads", m[1])
		}
	}
	rest := strings.NewReplacer("{body}", "", "{timestamp}", "").Replace(headerPlaceholder.ReplaceAllString(p, ""))
	switch {
	case strings.ContainsAny(rest, "{}"):
		return errors.New("signed_payload knows {timestamp}, {body} and {header:Name}")
	case !strings.Contains(p, "{body}"):
		return errors.New("signed_payload signs the {body}")
	case strings.Contains(p, "{timestamp}") && !timestamp:
		return errors.New("signed_payload with {timestamp} needs a timestamp_header")
	case len(p) > 200:
		return errors.New("signed_payload: at most 200 characters")
	}
	return nil
}

// ErrInbound is the reason an inbound request was refused, a code the
// administration translates (plugins.sdk.inbound.reason_<code>); it goes
// into the audit log, the caller only sees 401.
type ErrInbound struct{ Reason string }

func (e ErrInbound) Error() string { return "inbound request refused: " + e.Reason }

func refused(reason string) error { return ErrInbound{Reason: reason} }

// Verified is a checked inbound request: Seen identifies its signature for
// the check of replays (nil: no check, a token is the same every time) and
// Keep how long it is remembered.
type Verified struct {
	Seen []byte
	Keep time.Duration
}

// VerifyInbound checks a request of another system for the endpoint in:
// secret comes from the plugin's settings (empty: the administrator has
// not set it, so nothing passes). replayKeep is how long a signature
// without a timestamp is remembered.
func VerifyInbound(in *pluginv1.Inbound, secret string, h http.Header, body []byte, now time.Time, replayKeep time.Duration) (Verified, error) {
	if secret == "" {
		return Verified{}, refused("no_secret")
	}
	sig := h.Get(in.GetSignatureHeader())
	if sig == "" || len(sig) > maxSignature {
		return Verified{}, refused("no_signature")
	}
	if p := in.GetSignaturePrefix(); p != "" {
		rest, ok := strings.CutPrefix(sig, p)
		if !ok {
			return Verified{}, refused("no_signature")
		}
		sig = rest
	}
	key, err := decodeKey(in.GetKeyEncoding(), secret)
	if err != nil {
		return Verified{}, refused("bad_key")
	}
	tol := time.Duration(cmpOr(in.GetToleranceSeconds(), defaultTolerance)) * time.Second
	ts, keep := "", replayKeep
	if th := in.GetTimestampHeader(); th != "" {
		ts = h.Get(th)
		n, err := strconv.ParseInt(ts, 10, 64)
		if err != nil || len(ts) > 20 {
			return Verified{}, refused("no_timestamp")
		}
		if d := now.Sub(time.Unix(n, 0)); d > tol || d < -tol {
			return Verified{}, refused("old_timestamp")
		}
		keep = 2 * tol
	}
	switch in.GetVerification() {
	case pluginv1.Inbound_VERIFICATION_TOKEN:
		// compared as hashes: constant time, also for the length
		a, b := sha256.Sum256([]byte(sig)), sha256.Sum256(key)
		if !hmac.Equal(a[:], b[:]) {
			return Verified{}, refused("wrong_token")
		}
		return Verified{}, nil
	case pluginv1.Inbound_VERIFICATION_HMAC_SHA256:
		got, err := decodeSignature(in.GetSignatureEncoding(), sig)
		m := hmac.New(sha256.New, key)
		m.Write(signedPayload(in.GetSignedPayload(), ts, h, body))
		if err != nil || !hmac.Equal(got, m.Sum(nil)) {
			return Verified{}, refused("wrong_signature")
		}
	case pluginv1.Inbound_VERIFICATION_ED25519:
		// the public key: hex as text, or Base64
		pub := key
		if in.GetKeyEncoding() != pluginv1.Inbound_KEY_ENCODING_BASE64 {
			pub, err = hex.DecodeString(strings.TrimSpace(secret))
		}
		got, serr := decodeSignature(in.GetSignatureEncoding(), sig)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			return Verified{}, refused("bad_key")
		}
		if serr != nil || len(got) != ed25519.SignatureSize || !ed25519.Verify(ed25519.PublicKey(pub), signedPayload(in.GetSignedPayload(), ts, h, body), got) {
			return Verified{}, refused("wrong_signature")
		}
	default:
		return Verified{}, refused("not_offered")
	}
	seen := sha256.Sum256([]byte(strings.ToLower(sig)))
	return Verified{Seen: seen[:], Keep: keep}, nil
}

// decodeSignature reads a signature as its endpoint writes it.
func decodeSignature(e pluginv1.Inbound_Encoding, sig string) ([]byte, error) {
	if e == pluginv1.Inbound_ENCODING_BASE64 {
		return base64.StdEncoding.DecodeString(sig)
	}
	return hex.DecodeString(sig)
}

// decodeKey reads the secret of the settings: its bytes, or decoded from
// Base64.
func decodeKey(e pluginv1.Inbound_KeyEncoding, secret string) ([]byte, error) {
	if e == pluginv1.Inbound_KEY_ENCODING_BASE64 {
		return base64.StdEncoding.DecodeString(strings.TrimSpace(secret))
	}
	return []byte(secret), nil
}

// signedPayload builds what the other system signed.
func signedPayload(p, ts string, h http.Header, body []byte) []byte {
	if p == "" {
		return body
	}
	var out []byte
	for p != "" {
		switch {
		case strings.HasPrefix(p, "{body}"):
			out, p = append(out, body...), p[len("{body}"):]
		case strings.HasPrefix(p, "{timestamp}"):
			out, p = append(out, ts...), p[len("{timestamp}"):]
		case strings.HasPrefix(p, "{header:"):
			end := strings.IndexByte(p, '}')
			out, p = append(out, h.Get(p[len("{header:"):end])...), p[end+1:]
		default:
			out, p = append(out, p[0]), p[1:]
		}
	}
	return out
}

// inboundName is the verification of an inbound endpoint as the
// administration shows it ("hmac_sha256"); "" for other actions.
func inboundName(a *pluginv1.Action) string {
	if a.GetInbound() == nil {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(a.GetInbound().GetVerification().String(), "VERIFICATION_"))
}

// PassHeaders are the further headers an inbound endpoint hands to the
// plugin (none for other actions).
func (mt *Match) PassHeaders() []string {
	return mt.Action.GetInbound().GetPassHeaders()
}

func cmpOr(v, d int64) int64 {
	if v == 0 {
		return d
	}
	return v
}
