package keys

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// validateCBOM checks a CBOM against the official JSON schema of
// CycloneDX 1.7 (testdata/cyclonedx).
func validateCBOM(t *testing.T, raw []byte) error {
	t.Helper()
	c := jsonschema.NewCompiler()
	dir := filepath.Join("testdata", "cyclonedx")
	for _, f := range []string{"spdx.schema.json", "jsf-0.82.schema.json", "cryptography-defs.schema.json", "bom-1.7.schema.json"} {
		b, err := os.ReadFile(filepath.Join(dir, f)) // #nosec G304 -- test data
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.AddResource("http://cyclonedx.org/schema/"+f, doc); err != nil {
			t.Fatal(err)
		}
	}
	sch, err := c.Compile("http://cyclonedx.org/schema/bom-1.7.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return sch.Validate(v)
}

func TestCBOM(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	exp := now.AddDate(1, 0, 0)
	n := 3
	items := []Item{
		{ID: "core/seal@2", Owner: "core", Kind: "key", Purpose: "keys.purpose.seal", Algorithm: "Ed25519 + ML-DSA-65", Store: StoreDatabase, Protected: true, Created: &now, Light: Green},
		{ID: "core/seal@1", Owner: "core", Kind: "key", Algorithm: "Ed25519 + ML-DSA-65", Store: StoreDatabase, Protected: true, Created: &now, Retired: &now, Light: Green},
		{ID: "core/vault", Owner: "core", Kind: "key", Algorithm: "ML-KEM-1024 + X25519 + AES-256-GCM", Store: StoreProgram, Protected: true, Light: Green},
		{ID: "signature.smime/org#1", Owner: "signature.smime", Kind: "certificate", Algorithm: "RSA-2048", Created: &now, Expires: &exp, Light: Yellow, Advice: "signature.smime.keys_renew"},
		{ID: "core/trust:core.mail:abc", Kind: "certificate", Algorithm: "ECDSA P-256", Light: Yellow},
		{ID: "mfa.webauthn/credentials", Kind: "public", Algorithm: "WebAuthn (ES256 / EdDSA / RS256)", Count: &n, Light: Yellow},
		{ID: "core/secrets.webhooks", Kind: "secrets", Algorithm: "HMAC-SHA256 / TOTP", Light: Green},
		{ID: "core/ssh.sk-ssh-ed25519@openssh.com", Kind: "public", Algorithm: "sk-ssh-ed25519@openssh.com", Light: Yellow},
		{ID: "x/odd", Kind: "key", Algorithm: "SomethingNew-9"},
		{ID: "x/none", Kind: "key", Algorithm: "plain", Advice: "keys.advice.vault_plain"},
	}
	b := BuildCBOM(items, "Example Wiki", "1.0.0", now)
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCBOM(t, raw); err != nil {
		t.Fatalf("not a valid CycloneDX 1.7 document: %v\n%s", err, raw)
	}
	// the check itself finds a wrong document
	if validateCBOM(t, bytes.Replace(raw, []byte(`"primitive": "kem"`), []byte(`"primitive": "kemx"`), 1)) == nil {
		t.Fatal("the schema check accepts a wrong primitive")
	}

	byRef := map[string]Component{}
	for _, c := range b.Components {
		byRef[c.BOMRef] = c
	}
	// methods: each once, with its facts
	mldsa := byRef["crypto/algorithm/ML-DSA-65"].CryptoProperties
	if mldsa == nil || mldsa.AlgorithmProperties.Primitive != "signature" || mldsa.AlgorithmProperties.NISTQuantumSecurityLevel != 3 {
		t.Fatalf("ML-DSA-65: %+v", mldsa)
	}
	kem := byRef["crypto/algorithm/ML-KEM-1024"].CryptoProperties
	if kem == nil || kem.AlgorithmProperties.Primitive != "kem" || kem.AlgorithmProperties.NISTQuantumSecurityLevel != 5 {
		t.Fatalf("ML-KEM-1024: %+v", kem)
	}
	if rsa := byRef["crypto/algorithm/RSA-2048"].CryptoProperties; rsa == nil || rsa.AlgorithmProperties.NISTQuantumSecurityLevel != 0 {
		t.Fatalf("RSA-2048: %+v", rsa)
	}
	for _, name := range []string{"Ed25519", "ECDSA P-256", "RSA", "HMAC-SHA256", "X25519", "AES-256-GCM", "SomethingNew-9"} {
		if _, ok := byRef["crypto/algorithm/"+name]; !ok {
			t.Errorf("method %s missing", name)
		}
	}
	if _, ok := byRef["crypto/algorithm/TOTP"]; ok {
		t.Error("a word that is no method became one")
	}
	// keys and certificates refer to their methods; states and kinds
	seal := byRef["crypto/key/core/seal@2"].CryptoProperties.MaterialProperties
	if seal.Type != "private-key" || seal.State != "active" || len(seal.Related) != 2 {
		t.Fatalf("seal: %+v", seal)
	}
	if st := byRef["crypto/key/core/seal@1"].CryptoProperties.MaterialProperties.State; st != "deactivated" {
		t.Errorf("retired key: %s", st)
	}
	if ty := byRef["crypto/key/core/vault"].CryptoProperties.MaterialProperties.Type; ty != "secret-key" {
		t.Errorf("vault: %s", ty)
	}
	cert := byRef["crypto/certificate/signature.smime/org#1"].CryptoProperties.CertificateProperties
	if cert.NotValidAfter != "2027-12-05T12:00:00Z" || len(cert.Related) != 1 {
		t.Fatalf("certificate: %+v", cert)
	}
	// facts only: no value of a secret, the traffic light as a property
	if strings.Contains(string(raw), `"value"`) && !strings.Contains(string(raw), `"name": "ewiki:`) {
		t.Fatal("unexpected values")
	}
	if !strings.Contains(string(raw), `"name": "ewiki:light"`) || !strings.HasPrefix(b.SerialNumber, "urn:uuid:") {
		t.Fatalf("properties or serial number missing:\n%s", raw)
	}
}
