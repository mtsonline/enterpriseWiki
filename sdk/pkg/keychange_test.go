package pkg

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestKeyChange: a package signed with a new key carries the change from
// the old key, signed by both, for this plugin; the verdict names the old
// key. A change for another plugin or key, with one signature missing or
// from a revoked key is refused. The change does not make the new key
// trusted.
func TestKeyChange(t *testing.T) {
	oldKey, newKey, stranger := mustKey(t), mustKey(t), mustKey(t)
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	trust := Trust{Organization: []PublicKey{oldKey.Public(), newKey.Public()}, Now: now}
	data := pack(t, layout(t, nil))
	signWith := func(key *PrivateKey, c *KeyChange) ([]byte, error) {
		var out bytes.Buffer
		err := SignWith(bytes.NewReader(data), &out, "acme.board", "1.0.0", key, SignOptions{KeyChange: c}, DefaultLimits())
		return out.Bytes(), err
	}
	change, err := ChangeKey(oldKey, newKey, "acme.board", now)
	if err != nil {
		t.Fatal(err)
	}
	signedNew, err := signWith(newKey, change)
	if err != nil {
		t.Fatal(err)
	}
	v, err := readPkg(t, signedNew).Verify("acme.board", "1.0.0", trust)
	if err != nil || v.Level != LevelOrganization || v.Key != newKey.Public().ID() || v.KeyChangedFrom != oldKey.Public().ID() {
		t.Fatalf("the key change: %+v %v", v, err)
	}
	// without a change the verdict names none
	if v, err := readPkg(t, signed(t, data, newKey, nil)).Verify("acme.board", "1.0.0", trust); err != nil || v.KeyChangedFrom != "" {
		t.Fatalf("without a key change: %+v %v", v, err)
	}
	// signing refuses a change that does not fit
	if _, err := signWith(stranger, change); err == nil {
		t.Error("a change for another key was signed")
	}
	other, err := ChangeKey(oldKey, newKey, "acme.other", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signWith(newKey, other); err == nil {
		t.Error("a change for another plugin was signed")
	}
	if _, err := ChangeKey(oldKey, oldKey, "acme.board", now); err == nil {
		t.Error("a change to the same key was made")
	}
	// a changed MANIFEST.sig: the wiki refuses what signing would refuse
	tamper := func(edit func(c *KeyChange)) error {
		p := readPkg(t, signedNew)
		var s Signature
		if err := json.Unmarshal(p.SigFile, &s); err != nil {
			t.Fatal(err)
		}
		c := *s.KeyChange
		edit(&c)
		s.KeyChange = &c
		p.SigFile, _ = json.Marshal(s)
		_, err := p.Verify("acme.board", "1.0.0", trust)
		return err
	}
	for name, edit := range map[string]func(c *KeyChange){
		"only the new key signed": func(c *KeyChange) { c.OldSig = c.NewSig },
		"only the old key signed": func(c *KeyChange) { c.NewSig = c.OldSig },
		"another plugin":          func(c *KeyChange) { c.Plugin = "acme.other" },
		"another old key":         func(c *KeyChange) { c.Old = stranger.Public().String() },
		"another date":            func(c *KeyChange) { c.Date = "2026-12-24" },
		"an unknown format":       func(c *KeyChange) { c.Format = "other" },
	} {
		if err := tamper(edit); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// a change from a revoked key is refused
	revoked := trust
	revoked.Revoked = &Revocations{Entries: []Revocation{{Key: oldKey.Public().ID(), Reason: "stolen"}}}
	if _, err := readPkg(t, signedNew).Verify("acme.board", "1.0.0", revoked); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Errorf("a change from a revoked key: %v", err)
	}
	// the change does not make the new key trusted
	only := Trust{Organization: []PublicKey{oldKey.Public()}, Now: now}
	if _, err := readPkg(t, signedNew).Verify("acme.board", "1.0.0", only); err == nil {
		t.Error("the new key was trusted through the change alone")
	}
}
