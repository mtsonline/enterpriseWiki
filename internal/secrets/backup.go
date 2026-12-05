package secrets

// A backup of the key file (key management K4b): the database backup holds
// secrets only sealed and never the key file, so without a separate backup
// of the key the secrets are lost with the key file. The keys of the key
// file (128 bytes: the AES key, the seed of ML-KEM-1024 and the X25519 key)
// are kept wrapped with a recovery password (Argon2id, AES-256-GCM) or split
// into printed shares (internal/shamir). The wiki never stores a backup,
// only its fingerprint.

import (
	"bytes"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/argon2"
)

// MaterialSize is the size of the keys of a key file in a backup.
const MaterialSize = 32 + 64 + 32

// BackupKind marks a backup file.
const BackupKind = "ewiki-key-backup"

// ErrNoKeyFile: there is no key file to back up (mode plain without one).
var ErrNoKeyFile = errors.New("there is no key file of the secrets to back up")

// Material returns the keys of the loaded key file (to back them up; the
// caller never keeps or logs them).
func (b *Box) Material() ([]byte, error) {
	if !b.HasKey() {
		return nil, ErrNoKeyFile
	}
	out := make([]byte, 0, MaterialSize)
	out = append(out, b.aes...)
	out = append(out, b.kem.Bytes()...)
	return append(out, b.x.Bytes()...), nil
}

// Fingerprint names the keys of the loaded key file ("" without one): the
// same keys give the same fingerprint; it tells nothing about them.
func (b *Box) Fingerprint() string {
	m, err := b.Material()
	if err != nil {
		return ""
	}
	return FingerprintOf(m)
}

// FingerprintOf is the fingerprint of the keys in material.
func FingerprintOf(material []byte) string {
	sum := sha256.Sum256(append([]byte("ewiki-vault-keys-v1:"), material...))
	return hex.EncodeToString(sum[:16])
}

// boxOf makes a box of the keys in material (checked) in mode.
func boxOf(mode string, material []byte) (*Box, error) {
	if len(material) != MaterialSize {
		return nil, errors.New("the backup does not hold the keys of a key file")
	}
	b := &Box{mode: mode, aes: bytes.Clone(material[:32])}
	var err error
	if b.kem, err = mlkem.NewDecapsulationKey1024(material[32:96]); err != nil {
		return nil, errors.New("the backup does not hold the keys of a key file")
	}
	if b.x, err = ecdh.X25519().NewPrivateKey(material[96:]); err != nil {
		return nil, errors.New("the backup does not hold the keys of a key file")
	}
	return b, nil
}

// Matches checks that material holds the keys of the loaded key file: a
// value sealed now in both encrypting modes opens with them. Nothing is
// changed.
func (b *Box) Matches(material []byte) error {
	if !b.HasKey() {
		return ErrNoKeyFile
	}
	restored, err := boxOf(ModePQ, material)
	if err != nil {
		return err
	}
	probe := make([]byte, 32)
	if _, err := rand.Read(probe); err != nil {
		return err
	}
	for _, mode := range []string{ModeAES, ModePQ} {
		now := &Box{mode: mode, aes: b.aes, kem: b.kem, x: b.x}
		sealed, err := now.Seal(probe, "ewiki-backup-test")
		if err != nil {
			return err
		}
		got, err := restored.Open(sealed, "ewiki-backup-test")
		if err != nil || !bytes.Equal(got, probe) {
			return errors.New("the backup holds other keys than the key file in use")
		}
	}
	return nil
}

// backupFile is a backup wrapped with a recovery password.
type backupFile struct {
	Kind        string    `json:"kind"`
	Version     int       `json:"version"`
	Fingerprint string    `json:"fingerprint"`
	Created     time.Time `json:"created"`
	KDF         string    `json:"kdf"`
	Salt        string    `json:"salt"`
	Time        uint32    `json:"t"`
	Memory      uint32    `json:"m"`
	Lanes       uint8     `json:"p"`
	Nonce       string    `json:"nonce"`
	Data        string    `json:"data"`
}

func backupAAD(fingerprint string) []byte { return []byte(BackupKind + ":" + fingerprint) }

// SealBackup wraps material with password into a backup file (JSON).
func SealBackup(material []byte, password string, now time.Time) ([]byte, error) {
	if len(material) != MaterialSize {
		return nil, errors.New("the backup does not hold the keys of a key file")
	}
	if password == "" {
		return nil, errors.New("a recovery password is required")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	fp := FingerprintOf(material)
	key := argon2.IDKey([]byte(password), salt, kdfTime, kdfMemory, kdfLanes, 32)
	nonce, ct, err := gcmSeal(key, material, backupAAD(fp))
	if err != nil {
		return nil, err
	}
	f := backupFile{Kind: BackupKind, Version: 1, Fingerprint: fp, Created: now.UTC().Truncate(time.Second), KDF: "argon2id",
		Salt: b64(salt), Time: kdfTime, Memory: kdfMemory, Lanes: kdfLanes, Nonce: b64(nonce), Data: b64(ct)}
	out, err := json.MarshalIndent(f, "", "  ")
	return append(out, '\n'), err
}

// OpenBackup unwraps a backup file with its recovery password.
func OpenBackup(file []byte, password string) ([]byte, error) {
	var f backupFile
	if err := json.Unmarshal(file, &f); err != nil || f.Kind != BackupKind || f.Version != 1 || f.KDF != "argon2id" {
		return nil, errors.New("this is no backup of the key file")
	}
	salt, e1 := base64.StdEncoding.DecodeString(f.Salt)
	nonce, e2 := base64.StdEncoding.DecodeString(f.Nonce)
	ct, e3 := base64.StdEncoding.DecodeString(f.Data)
	// bounds against a file made to use much memory or time (the test run
	// opens uploaded files on the server)
	if e1 != nil || e2 != nil || e3 != nil || f.Time == 0 || f.Time > 10 || f.Memory < 8*1024 || f.Memory > 256*1024 || f.Lanes == 0 || f.Lanes > 16 {
		return nil, errors.New("the backup of the key file is damaged")
	}
	key := argon2.IDKey([]byte(password), salt, f.Time, f.Memory, f.Lanes, 32)
	material, err := gcmOpen(key, nonce, ct, backupAAD(f.Fingerprint))
	if err != nil {
		return nil, errors.New("wrong recovery password, or the backup is damaged")
	}
	if len(material) != MaterialSize || FingerprintOf(material) != f.Fingerprint {
		return nil, errors.New("the backup of the key file is damaged")
	}
	return material, nil
}

// RestoreKeyFile writes a key file at path from the keys of a backup
// (ewiki secrets restore-key, on the server); with password it is wrapped
// like a new one. It never replaces an existing key file: the one in use
// might hold other keys, and replacing it would lose them.
func RestoreKeyFile(path string, material []byte, password string) error {
	if _, err := boxOf(ModePQ, material); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("the key file %s exists: move it away first (it is never replaced)", path)
	}
	inner := keyFile{Version: 1, AES: b64(material[:32]), KEM: b64(material[32:96]), X25519: b64(material[96:])}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeKeyFile(path, inner, password)
}
