package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRealTPM binds a key file to a real TPM 2.0 (swtpm,
// tests/keystores/tpm.sh): it opens there with its password, not without
// the TPM, not with a wrong password and not on another TPM; binding twice
// is refused; unbinding gives the same keys back; a changed file does not
// open.
func TestRealTPM(t *testing.T) {
	tpm, other := os.Getenv("EWIKI_TEST_TPM"), os.Getenv("EWIKI_TEST_TPM_OTHER")
	if tpm == "" || other == "" {
		t.Skip("EWIKI_TEST_TPM not set (tests/keystores/tpm.sh)")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.key")
	const pw = "correct horse battery staple"
	if err := NewKeyFile(path, pw); err != nil {
		t.Fatal(err)
	}
	before, err := Load(ModePQ, path, pw, false)
	if err != nil {
		t.Fatal(err)
	}
	fp := before.Fingerprint()

	got, err := TPMWrapKeyFile(path, tpm, pw)
	if err != nil || got != fp {
		t.Fatalf("bind: %v %s", err, got)
	}
	if _, err := os.Stat(path + ".new"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the new file was left behind")
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode of the bound file: %v %v", err, st.Mode())
	}
	box, err := LoadTPM(ModePQ, path, pw, tpm, false)
	if err != nil || box.Fingerprint() != fp || !box.TPMBound() || !box.Wrapped() {
		t.Fatalf("open with TPM and password: %v", err)
	}
	if _, err := Load(ModePQ, path, pw, false); !errors.Is(err, ErrTPMNeeded) {
		t.Fatalf("open without the TPM: %v", err)
	}
	if _, err := LoadTPM(ModePQ, path, "wrong", tpm, false); err == nil || !strings.Contains(err.Error(), "wrong password") {
		t.Fatalf("open with a wrong password: %v", err)
	}
	if _, err := LoadTPM(ModePQ, path, pw, other, false); err == nil || !strings.Contains(err.Error(), "another TPM") {
		t.Fatalf("open on another TPM: %v", err)
	}
	if _, err := TPMWrapKeyFile(path, tpm, pw); err == nil {
		t.Fatal("bound twice")
	}
	// sealing works on every TPM, but each opens only its own
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(raw), `"data": "`, `"data": "A`, 1)
	bad := filepath.Join(dir, "changed.key")
	if err := os.WriteFile(bad, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTPM(ModePQ, bad, pw, tpm, false); err == nil {
		t.Fatal("a changed file opened")
	}

	got, err = TPMUnwrapKeyFile(path, tpm, pw)
	if err != nil || got != fp {
		t.Fatalf("unbind: %v %s", err, got)
	}
	back, err := Load(ModePQ, path, pw, false)
	if err != nil || back.Fingerprint() != fp || back.TPMBound() || !back.Wrapped() {
		t.Fatalf("after unbinding: %v", err)
	}
	if _, err := TPMUnwrapKeyFile(path, tpm, pw); err == nil {
		t.Fatal("unbound twice")
	}
	// without a password the TPM alone protects the file
	plainPath := filepath.Join(dir, "plain.key")
	if err := NewKeyFile(plainPath, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := TPMWrapKeyFile(plainPath, tpm, ""); err != nil {
		t.Fatal(err)
	}
	if b, err := LoadTPM(ModeAES, plainPath, "", tpm, false); err != nil || !b.TPMBound() || b.Wrapped() {
		t.Fatalf("bound without a password: %v", err)
	}
	if raw, _ := os.ReadFile(plainPath); strings.Contains(string(raw), `"aes"`) {
		t.Fatal("the keys stand in the clear in the bound file")
	}
}
