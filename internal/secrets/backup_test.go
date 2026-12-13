package secrets

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestKeyBackup(t *testing.T) {
	dir := t.TempDir()
	box, err := Load(ModePQ, filepath.Join(dir, "secrets.key"), "", true)
	if err != nil {
		t.Fatal(err)
	}
	m, err := box.Material()
	if err != nil || len(m) != MaterialSize {
		t.Fatalf("material: %d %v", len(m), err)
	}
	fp := box.Fingerprint()
	if fp == "" || fp != FingerprintOf(m) {
		t.Fatalf("fingerprint %q", fp)
	}

	// wrapped with a recovery password: opens only with it, damage is found
	const pw = "correct horse battery staple"
	file, err := SealBackup(m, pw, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(file, m) || !bytes.Contains(file, []byte(fp)) {
		t.Fatal("the backup file holds the keys in plain, or not its fingerprint")
	}
	got, err := OpenBackup(file, pw)
	if err != nil || !bytes.Equal(got, m) {
		t.Fatalf("open: %v", err)
	}
	if _, err := OpenBackup(file, pw+"x"); err == nil {
		t.Fatal("a wrong password opened the backup")
	}
	if _, err := OpenBackup(bytes.Replace(file, []byte(fp), []byte(strings.Repeat("0", 32)), 1), pw); err == nil {
		t.Fatal("a backup with another fingerprint opened")
	}
	if _, err := OpenBackup([]byte(`{"kind":"ewiki-key-backup","version":1,"kdf":"argon2id","t":100,"m":99999999,"p":1}`), pw); err == nil {
		t.Fatal("a backup asking for too much memory was tried")
	}

	// the test run: the keys of the backup open what the key file seals now
	if err := box.Matches(got); err != nil {
		t.Fatal(err)
	}
	other, err := Load(ModeAES, filepath.Join(dir, "other.key"), "", true)
	if err != nil {
		t.Fatal(err)
	}
	om, _ := other.Material()
	if err := box.Matches(om); err == nil {
		t.Fatal("the keys of another key file passed the test run")
	}
	if err := Plain().Matches(m); err == nil {
		t.Fatal("a test run without a key file passed")
	}

	// restoring writes a key file with the same keys, never over one
	restored := filepath.Join(dir, "restored", "secrets.key")
	if err := RestoreKeyFile(restored, got, "key file password"); err != nil {
		t.Fatal(err)
	}
	back, err := Load(ModePQ, restored, "key file password", false)
	if err != nil {
		t.Fatal(err)
	}
	if back.Fingerprint() != fp || !back.Wrapped() {
		t.Fatalf("restored: %s wrapped %v", back.Fingerprint(), back.Wrapped())
	}
	sealed, err := box.Seal([]byte("value"), "here")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := back.Open(sealed, "here"); err != nil || string(v) != "value" {
		t.Fatalf("a value sealed before opens after the restore: %q %v", v, err)
	}
	if err := RestoreKeyFile(restored, got, ""); err == nil {
		t.Fatal("an existing key file was replaced")
	}
	if err := RestoreKeyFile(filepath.Join(dir, "x.key"), m[:10], ""); err == nil {
		t.Fatal("damaged keys were written")
	}
}
