package secrets

// Binding the key file to the TPM of the server (key management K6, plan
// "TPM 2.0"): the key file is encrypted (AES-256-GCM) with a random key
// that only the TPM can give back. That key is a sealed object under the
// storage root key of the TPM (an ECC P-256 key in the owner hierarchy,
// derived again from the TPM's seed at every start), with fixedTPM and
// fixedParent: it can be unsealed only by this very TPM. Whoever copies
// the key file (a backup, a stolen disk, an image of the container) cannot
// open it elsewhere.
//
// The TPM layer lies around whatever the file was: with a password, opening
// needs the TPM and the password. The unsealed key travels from the TPM
// encrypted (a salted HMAC session with parameter encryption), so it does
// not cross the bus in the clear. No binding to measurements (PCR) by
// default: a firmware or kernel update would lock the file (decision of
// the project owner, 06.12.2026).
//
// The TPM is reached at a device path (/dev/tpmrm0, the kernel's resource
// manager) or, with "unix:", at the socket of a TPM emulator (swtpm, the
// test system).

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/google/go-tpm/tpm2"
	"github.com/google/go-tpm/tpm2/transport"
	"github.com/google/go-tpm/tpm2/transport/linuxtpm"
	"github.com/google/go-tpm/tpm2/transport/linuxudstpm"
)

// tpmBlob is the sealed key in a key file (both parts as the TPM wrote them).
type tpmBlob struct {
	Public  string `json:"public"`
	Private string `json:"private"`
}

// ErrTPMNeeded: the key file is bound to a TPM, but none is set.
var ErrTPMNeeded = errors.New("the key file of the secrets is bound to a TPM: set secrets.tpm")

const tpmAAD = "ewiki-secrets-keyfile-tpm"

// openTPM opens the TPM at path ("unix:" for the socket of an emulator).
func openTPM(path string) (transport.TPMCloser, error) {
	if p, ok := strings.CutPrefix(path, "unix:"); ok {
		return linuxudstpm.Open(p)
	}
	return linuxtpm.Open(path)
}

// srk creates the storage root key again (the same key for the same TPM).
func srk(t transport.TPM) (*tpm2.CreatePrimaryResponse, error) {
	return tpm2.CreatePrimary{PrimaryHandle: tpm2.TPMRHOwner, InPublic: tpm2.New2B(tpm2.ECCSRKTemplate)}.Execute(t)
}

func flush(t transport.TPM, h tpm2.TPMHandle) {
	_, _ = tpm2.FlushContext{FlushHandle: h}.Execute(t)
}

// session is a one-off HMAC session salted with the storage root key that
// encrypts parameters in the direction dir.
func session(primary *tpm2.CreatePrimaryResponse, dir tpm2.AuthOption) (tpm2.Session, error) {
	pub, err := primary.OutPublic.Contents()
	if err != nil {
		return nil, err
	}
	return tpm2.HMAC(tpm2.TPMAlgSHA256, 16, tpm2.Salted(primary.ObjectHandle, *pub), dir), nil
}

// tpmSeal seals secret (at most 128 bytes) in the TPM at path.
func tpmSeal(path string, secret []byte) (*tpmBlob, error) {
	t, err := openTPM(path)
	if err != nil {
		return nil, fmt.Errorf("TPM %s: %w", path, err)
	}
	defer t.Close()
	primary, err := srk(t)
	if err != nil {
		return nil, fmt.Errorf("TPM: storage root key: %w", err)
	}
	defer flush(t, primary.ObjectHandle)
	sess, err := session(primary, tpm2.AESEncryption(128, tpm2.EncryptIn))
	if err != nil {
		return nil, err
	}
	rsp, err := tpm2.Create{
		ParentHandle: tpm2.AuthHandle{Handle: primary.ObjectHandle, Name: primary.Name, Auth: sess},
		InSensitive: tpm2.TPM2BSensitiveCreate{Sensitive: &tpm2.TPMSSensitiveCreate{
			Data: tpm2.NewTPMUSensitiveCreate(&tpm2.TPM2BSensitiveData{Buffer: secret}),
		}},
		InPublic: tpm2.New2B(tpm2.TPMTPublic{
			Type:    tpm2.TPMAlgKeyedHash,
			NameAlg: tpm2.TPMAlgSHA256,
			ObjectAttributes: tpm2.TPMAObject{
				FixedTPM: true, FixedParent: true, UserWithAuth: true, NoDA: true,
			},
		}),
	}.Execute(t)
	if err != nil {
		return nil, fmt.Errorf("TPM: seal: %w", err)
	}
	return &tpmBlob{Public: b64(tpm2.Marshal(rsp.OutPublic)), Private: b64(tpm2.Marshal(rsp.OutPrivate))}, nil
}

// tpmUnseal gives back the secret sealed in b; only the TPM that sealed it can.
func tpmUnseal(path string, b *tpmBlob) ([]byte, error) {
	pubRaw, e1 := base64.StdEncoding.DecodeString(b.Public)
	privRaw, e2 := base64.StdEncoding.DecodeString(b.Private)
	if e1 != nil || e2 != nil {
		return nil, errors.New("the TPM part of the key file is damaged")
	}
	pub, e1 := tpm2.Unmarshal[tpm2.TPM2BPublic](pubRaw)
	priv, e2 := tpm2.Unmarshal[tpm2.TPM2BPrivate](privRaw)
	if e1 != nil || e2 != nil {
		return nil, errors.New("the TPM part of the key file is damaged")
	}
	t, err := openTPM(path)
	if err != nil {
		return nil, fmt.Errorf("TPM %s: %w", path, err)
	}
	defer t.Close()
	primary, err := srk(t)
	if err != nil {
		return nil, fmt.Errorf("TPM: storage root key: %w", err)
	}
	defer flush(t, primary.ObjectHandle)
	loaded, err := tpm2.Load{
		ParentHandle: tpm2.AuthHandle{Handle: primary.ObjectHandle, Name: primary.Name, Auth: tpm2.PasswordAuth(nil)},
		InPrivate:    *priv,
		InPublic:     *pub,
	}.Execute(t)
	if err != nil {
		return nil, fmt.Errorf("TPM: the key file was bound to another TPM (%w)", err)
	}
	defer flush(t, loaded.ObjectHandle)
	sess, err := session(primary, tpm2.AESEncryption(128, tpm2.EncryptOut))
	if err != nil {
		return nil, err
	}
	out, err := tpm2.Unseal{ItemHandle: tpm2.AuthHandle{Handle: loaded.ObjectHandle, Name: loaded.Name, Auth: sess}}.Execute(t)
	if err != nil {
		return nil, fmt.Errorf("TPM: unseal: %w", err)
	}
	return out.OutData.Buffer, nil
}

// tpmWrap encrypts the key file raw with a new key sealed in the TPM.
func tpmWrap(tpmPath string, raw []byte) (keyFile, error) {
	kek := make([]byte, 32)
	if _, err := rand.Read(kek); err != nil {
		return keyFile{}, err
	}
	blob, err := tpmSeal(tpmPath, kek)
	if err != nil {
		return keyFile{}, err
	}
	nonce, ct, err := gcmSeal(kek, raw, []byte(tpmAAD))
	if err != nil {
		return keyFile{}, err
	}
	return keyFile{Version: 1, TPM: blob, Nonce: b64(nonce), Data: b64(ct)}, nil
}

// tpmOpen gives back the key file inside a file bound to the TPM.
func tpmOpen(tpmPath string, k *keyFile) ([]byte, error) {
	if tpmPath == "" {
		return nil, ErrTPMNeeded
	}
	kek, err := tpmUnseal(tpmPath, k.TPM)
	if err != nil {
		return nil, err
	}
	nonce, e1 := base64.StdEncoding.DecodeString(k.Nonce)
	ct, e2 := base64.StdEncoding.DecodeString(k.Data)
	if e1 != nil || e2 != nil || len(kek) != 32 {
		return nil, errors.New("the key file is damaged (tpm)")
	}
	raw, err := gcmOpen(kek, nonce, ct, []byte(tpmAAD))
	if err != nil {
		return nil, errors.New("the key file is damaged (tpm)")
	}
	return raw, nil
}

// TPMWrapKeyFile binds the key file at path to the TPM at tpmPath: a new
// file is written next to it and opened through the TPM (and the
// password, if the file has one) before it takes the place of the old
// one; the old one is removed only then. A file already bound is left.
func TPMWrapKeyFile(path, tpmPath, password string) (string, error) {
	return replaceKeyFile(path, password, tpmPath, func(raw []byte, k *keyFile) ([]byte, error) {
		if k.TPM != nil {
			return nil, errors.New("the key file is already bound to a TPM")
		}
		out, err := tpmWrap(tpmPath, raw)
		if err != nil {
			return nil, err
		}
		return json.MarshalIndent(out, "", "  ")
	})
}

// TPMUnwrapKeyFile undoes TPMWrapKeyFile (for a move to other hardware):
// the file bound to the TPM is replaced by the file inside it.
func TPMUnwrapKeyFile(path, tpmPath, password string) (string, error) {
	return replaceKeyFile(path, password, tpmPath, func(_ []byte, k *keyFile) ([]byte, error) {
		if k.TPM == nil {
			return nil, errors.New("the key file is not bound to a TPM")
		}
		return tpmOpen(tpmPath, k)
	})
}

// replaceKeyFile writes the result of change as the new key file. The new
// file must open (with tpmPath and password) to the same keys as the old
// one before it replaces it; nothing is lost if anything fails. It returns
// the fingerprint of the keys.
func replaceKeyFile(path, password, tpmPath string, change func(raw []byte, k *keyFile) ([]byte, error)) (string, error) {
	before, err := readKey(path, password, tpmPath)
	if err != nil {
		return "", err
	}
	var old Box
	if err := old.setKeys(before); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- path from the configuration
	if err != nil {
		return "", err
	}
	var outer keyFile
	if err := json.Unmarshal(raw, &outer); err != nil {
		return "", fmt.Errorf("the key file %s is damaged", path)
	}
	next, err := change(raw, &outer)
	if err != nil {
		return "", err
	}
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- next to the configured key file
	if err != nil {
		return "", err
	}
	_, werr := f.Write(append(next, '\n'))
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	after, err := readKey(tmp, password, tpmPath)
	var check Box
	if err == nil {
		err = check.setKeys(after)
	}
	if err != nil || check.Fingerprint() != old.Fingerprint() {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("the new key file did not open to the same keys; nothing was changed (%v)", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return old.Fingerprint(), nil
}
