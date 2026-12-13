package pkg

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// signed signs the package of layout(t, nil) for acme.board 1.0.0.
func signed(t *testing.T, data []byte, key *PrivateKey, e *Endorsement) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := Sign(bytes.NewReader(data), &out, "acme.board", "1.0.0", key, e, DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func mustKey(t *testing.T) *PrivateKey {
	t.Helper()
	k, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func readPkg(t *testing.T, data []byte) *Package {
	t.Helper()
	p, err := Read(bytes.NewReader(data), DefaultLimits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSignLevels(t *testing.T) {
	project, partner, org, other := mustKey(t), mustKey(t), mustKey(t), mustKey(t)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	trust := Trust{Official: []PublicKey{project.Public()}, Organization: []PublicKey{org.Public()}, Now: now}
	data := pack(t, layout(t, nil))

	// unsigned
	if v, err := readPkg(t, data).Verify("acme.board", "1.0.0", trust); err != nil || v.Level != LevelUnsigned {
		t.Fatalf("unsigned: %v %v", v, err)
	}
	// official; signing again replaces the signature, the files stay the same
	off := signed(t, data, project, nil)
	p := readPkg(t, off)
	if v, err := p.Verify("acme.board", "1.0.0", trust); err != nil || v.Level != LevelOfficial || v.Key != project.Public().ID() {
		t.Fatalf("official: %v %v", v, err)
	}
	again := readPkg(t, signed(t, off, org, nil))
	if v, err := again.Verify("acme.board", "1.0.0", trust); err != nil || v.Level != LevelOrganization {
		t.Fatalf("re-signed: %v %v", v, err)
	}
	if !bytes.Equal(again.SumsFile, p.SumsFile) || len(again.Paths()) != len(p.Paths()) {
		t.Fatal("signing changed the files")
	}
	// the signature is bound to id and version
	if _, err := p.Verify("acme.other", "1.0.0", trust); !errors.Is(err, ErrInvalid) {
		t.Fatalf("other id: %v", err)
	}
	if _, err := p.Verify("acme.board", "1.0.1", trust); !errors.Is(err, ErrInvalid) {
		t.Fatalf("other version: %v", err)
	}
	// a key the wiki does not trust is refused, not taken for unsigned
	if _, err := readPkg(t, signed(t, data, other, nil)).Verify("acme.board", "1.0.0", trust); err == nil || !strings.Contains(err.Error(), "does not trust") {
		t.Fatalf("untrusted: %v", err)
	}

	// verified: a partner's key endorsed by the project for its namespace
	e, err := Endorse(project, "Acme GmbH", partner.Public(), []string{"acme"}, now.AddDate(0, 0, 30))
	if err != nil {
		t.Fatal(err)
	}
	pv := readPkg(t, signed(t, data, partner, e))
	if v, err := pv.Verify("acme.board", "1.0.0", trust); err != nil || v.Level != LevelVerified || v.Partner != "Acme GmbH" {
		t.Fatalf("verified: %v %v", v, err)
	}
	// valid through its last day, not after
	last := trust
	last.Now = time.Date(2027, 1, 7, 23, 59, 0, 0, time.UTC)
	if _, err := pv.Verify("acme.board", "1.0.0", last); err != nil {
		t.Fatalf("last day: %v", err)
	}
	last.Now = last.Now.Add(2 * time.Minute)
	if _, err := pv.Verify("acme.board", "1.0.0", last); err == nil || !strings.Contains(err.Error(), "ended") {
		t.Fatalf("expired: %v", err)
	}
	// an endorsement of a key that is not the project's
	fake, _ := Endorse(other, "Acme GmbH", partner.Public(), []string{"acme"}, now.AddDate(0, 0, 30))
	if _, err := readPkg(t, signed(t, data, partner, fake)).Verify("acme.board", "1.0.0", trust); err == nil {
		t.Fatal("an endorsement by another key was taken")
	}
	// a partner cannot sign outside its namespaces
	narrow, _ := Endorse(project, "Acme GmbH", partner.Public(), []string{"acme.tools"}, now.AddDate(0, 0, 30))
	if err := Sign(bytes.NewReader(data), &bytes.Buffer{}, "acme.board", "1.0.0", partner, narrow, DefaultLimits()); err == nil {
		t.Fatal("signed outside the endorsement")
	}
	// nor use the endorsement of another key
	if err := Sign(bytes.NewReader(data), &bytes.Buffer{}, "acme.board", "1.0.0", other, e, DefaultLimits()); err == nil {
		t.Fatal("signed with another key than the endorsed one")
	}
	if _, err := Endorse(project, "Evil", partner.Public(), []string{"core"}, now); err == nil {
		t.Fatal("the namespace core was endorsed")
	}
	if _, err := Endorse(project, "Evil\nOther", partner.Public(), []string{"acme"}, now); err == nil {
		t.Fatal("a line break in the partner's name was endorsed")
	}
}

func TestSignatureTampering(t *testing.T) {
	project := mustKey(t)
	trust := Trust{Official: []PublicKey{project.Public()}, Now: time.Now()}
	off := readPkg(t, signed(t, pack(t, layout(t, nil)), project, nil))
	cases := map[string]func(p *Package){
		"other sums": func(p *Package) { p.SumsFile = append(bytes.Clone(p.SumsFile), ' ') },
		"unknown field": func(p *Package) {
			p.SigFile = bytes.Replace(p.SigFile, []byte(`"format"`), []byte(`"x": 1, "format"`), 1)
		},
		"flipped bit": func(p *Package) {
			p.SigFile = bytes.Clone(p.SigFile)
			i := bytes.Index(p.SigFile, []byte(`"sig": "`)) + 9
			p.SigFile[i] ^= 1
		},
		"two values": func(p *Package) { p.SigFile = append(bytes.Clone(p.SigFile), []byte("{}")...) },
	}
	for name, change := range cases {
		p := *off
		change(&p)
		if _, err := p.Verify("acme.board", "1.0.0", trust); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSignatureInArchive(t *testing.T) {
	project := mustKey(t)
	data := pack(t, layout(t, nil))
	off := signed(t, data, project, nil)
	// MANIFEST.sig only right after MANIFEST.sha256
	files := entries(t, off)
	if files[0] != ManifestSums || files[1] != ManifestSig || files[2] != ManifestYAML {
		t.Fatalf("order %v", files)
	}
	moved := rewrite(t, off, func(names []string) []string {
		return append([]string{names[0], names[2], names[1]}, names[3:]...)
	})
	if _, err := Read(bytes.NewReader(moved), DefaultLimits(), nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("MANIFEST.sig after plugin.yaml: %v", err)
	}
}

func TestPrivateKeyFile(t *testing.T) {
	k := mustKey(t)
	back, err := ParsePrivateKey(k.MarshalPrivateKey())
	if err != nil || !bytes.Equal(back.Public(), k.Public()) {
		t.Fatalf("key file: %v", err)
	}
	if _, err := ParsePrivateKey([]byte(`{"format": "ewiki-plugin-key-v1"}`)); err == nil {
		t.Fatal("a key file without seeds was read")
	}
	if _, err := ParsePublicKey(k.Public().String()[:40]); err == nil {
		t.Fatal("a cut public key was read")
	}
}

// entries lists the names of the archive's entries in order.
func entries(t *testing.T, data []byte) []string {
	t.Helper()
	var names []string
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
}

// rewrite writes the archive's entries again in the order order gives.
func rewrite(t *testing.T, data []byte, order func([]string) []string) []byte {
	t.Helper()
	type entry struct {
		h    *tar.Header
		body []byte
	}
	byName := map[string]entry{}
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		byName[h.Name] = entry{h, b}
	}
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	for _, n := range order(entries(t, data)) {
		e := byName[n]
		if err := tw.WriteHeader(e.h); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(e.body)
	}
	_ = tw.Close()
	return out.Bytes()
}

// TestHybridBothParts: a signature counts only if both parts verify; one
// good part with the other made by another key is refused.
func TestHybridBothParts(t *testing.T) {
	a, b := mustKey(t), mustKey(t)
	msg := []byte("message")
	sa, err := a.sign(msg, packageContext)
	if err != nil {
		t.Fatal(err)
	}
	sb, _ := b.sign(msg, packageContext)
	if !a.Public().verify(msg, sa, packageContext) {
		t.Fatal("a good signature was refused")
	}
	edOnly := append(append([]byte{}, sa[:64]...), sb[64:]...)
	mlOnly := append(append([]byte{}, sb[:64]...), sa[64:]...)
	if a.Public().verify(msg, edOnly, packageContext) || a.Public().verify(msg, mlOnly, packageContext) {
		t.Fatal("a signature with only one good part was taken")
	}
	if a.Public().verify(msg, sa, endorsementContext) {
		t.Fatal("a signature counted for another use")
	}
}

// TestVerifyNamespace: a signature made outside the tools (which refuse
// it) with an endorsement for other namespaces is refused by the wiki.
func TestVerifyNamespace(t *testing.T) {
	project, partner := mustKey(t), mustKey(t)
	now := time.Now()
	trust := Trust{Official: []PublicKey{project.Public()}, Now: now}
	p := readPkg(t, pack(t, layout(t, nil)))
	narrow, err := Endorse(project, "Acme GmbH", partner.Public(), []string{"acme.tools", "acmeboard"}, now.AddDate(0, 0, 30))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := partner.sign(packageMessage("acme.board", "1.0.0", p.SumsFile), packageContext)
	if err != nil {
		t.Fatal(err)
	}
	p.SigFile, _ = json.Marshal(Signature{Format: SignatureFormat, Key: partner.Public().String(),
		Sig: base64.StdEncoding.EncodeToString(sig), Endorsement: narrow})
	if _, err := p.Verify("acme.board", "1.0.0", trust); err == nil || !strings.Contains(err.Error(), "does not cover") {
		t.Fatalf("outside the namespaces: %v", err)
	}
}

// TestRevocations: a list signed by the project withdraws plugin versions,
// whole plugins and keys; a list of another key, or a changed list, is
// refused.
func TestRevocations(t *testing.T) {
	project, partner, other := mustKey(t), mustKey(t), mustKey(t)
	now := time.Now()
	data := pack(t, layout(t, nil))
	e, _ := Endorse(project, "Acme GmbH", partner.Public(), []string{"acme"}, now.AddDate(0, 0, 30))
	pv := readPkg(t, signed(t, data, partner, e))
	unsigned := readPkg(t, data)
	list := func(entries ...Revocation) *Revocations {
		t.Helper()
		b, err := Revoke(project, 1, now, entries)
		if err != nil {
			t.Fatal(err)
		}
		r, err := ParseRevocations(b, []PublicKey{project.Public()})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	trust := Trust{Official: []PublicKey{project.Public()}, Now: now}
	for name, r := range map[string]*Revocations{
		"version":     list(Revocation{Plugin: "acme.board", Versions: []string{"1.0.0"}, Reason: "broken"}),
		"plugin":      list(Revocation{Plugin: "acme.board", Reason: "withdrawn"}),
		"partner key": list(Revocation{Key: partner.Public().ID(), Reason: "key lost"}),
	} {
		trust.Revoked = r
		if _, err := pv.Verify("acme.board", "1.0.0", trust); err == nil || !strings.Contains(err.Error(), "revoked") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a revoked version is refused unsigned as well; another version is not
	trust.Revoked = list(Revocation{Plugin: "acme.board", Versions: []string{"1.0.0"}, Reason: "broken"})
	if _, err := unsigned.Verify("acme.board", "1.0.0", trust); err == nil {
		t.Error("an unsigned revoked version was taken")
	}
	if _, err := unsigned.Verify("acme.board", "1.0.1", trust); err != nil {
		t.Errorf("another version: %v", err)
	}
	// only a list of the project, unchanged
	b, _ := Revoke(other, 2, now, []Revocation{})
	if _, err := ParseRevocations(b, []PublicKey{project.Public()}); err == nil {
		t.Error("a list of another key was taken")
	}
	good, _ := Revoke(project, 3, now, []Revocation{{Plugin: "acme.board", Reason: "withdrawn"}})
	changed := bytes.Replace(good, []byte(`"acme.board"`), []byte(`"acme.other"`), 1)
	if _, err := ParseRevocations(changed, []PublicKey{project.Public()}); err == nil {
		t.Error("a changed list was taken")
	}
	if _, err := Revoke(project, 0, now, nil); err == nil {
		t.Error("serial 0 was taken")
	}
	if _, err := Revoke(project, 1, now, []Revocation{{Plugin: "acme.board", Key: partner.Public().ID(), Reason: "x"}}); err == nil {
		t.Error("an entry for a plugin and a key at once was taken")
	}
}
