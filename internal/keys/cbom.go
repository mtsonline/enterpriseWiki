package keys

import (
	"crypto/rand"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A CBOM (cryptography bill of materials) lists the cryptographic assets of
// the wiki in CycloneDX 1.7 (ECMA-424), so that tools of an organisation
// can take the inventory over: every key, certificate and column of
// secrets, and the methods they use. It holds facts only (names, methods,
// dates), never a secret.

// CBOMSpecVersion is the version of CycloneDX the CBOM follows.
const CBOMSpecVersion = "1.7"

// BOM is a CycloneDX document with cryptographic assets.
type BOM struct {
	BOMFormat    string      `json:"bomFormat"`
	SpecVersion  string      `json:"specVersion"`
	SerialNumber string      `json:"serialNumber"`
	Version      int         `json:"version"`
	Metadata     BOMMetadata `json:"metadata"`
	Components   []Component `json:"components"`
}

// BOMMetadata says when and by what the CBOM was made, and of which wiki.
type BOMMetadata struct {
	Timestamp string `json:"timestamp"`
	Tools     struct {
		Components []Component `json:"components"`
	} `json:"tools"`
	Component *Component `json:"component,omitempty"`
}

// Component is a cryptographic asset (or the wiki and the tool in the
// metadata).
type Component struct {
	Type             string            `json:"type"`
	BOMRef           string            `json:"bom-ref,omitempty"`
	Name             string            `json:"name"`
	Version          string            `json:"version,omitempty"`
	CryptoProperties *CryptoProperties `json:"cryptoProperties,omitempty"`
	Properties       []Property        `json:"properties,omitempty"`
}

// Property is a name and a value of the wiki itself (namespace ewiki:).
type Property struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// CryptoProperties describes a cryptographic asset.
type CryptoProperties struct {
	AssetType             string                 `json:"assetType"`
	AlgorithmProperties   *AlgorithmProperties   `json:"algorithmProperties,omitempty"`
	CertificateProperties *CertificateProperties `json:"certificateProperties,omitempty"`
	MaterialProperties    *MaterialProperties    `json:"relatedCryptoMaterialProperties,omitempty"`
}

// AlgorithmProperties describes a method.
type AlgorithmProperties struct {
	Primitive              string `json:"primitive"`
	AlgorithmFamily        string `json:"algorithmFamily,omitempty"`
	ParameterSetIdentifier string `json:"parameterSetIdentifier,omitempty"`
	EllipticCurve          string `json:"ellipticCurve,omitempty"`
	Mode                   string `json:"mode,omitempty"`
	ClassicalSecurityLevel int    `json:"classicalSecurityLevel,omitempty"`
	// NISTQuantumSecurityLevel: 0 means none (broken by a quantum
	// computer), which is a fact worth stating, so it is always written.
	NISTQuantumSecurityLevel int `json:"nistQuantumSecurityLevel"`
}

// CertificateProperties describes a certificate.
type CertificateProperties struct {
	CertificateFormat string         `json:"certificateFormat"`
	NotValidAfter     string         `json:"notValidAfter,omitempty"`
	CreationDate      string         `json:"creationDate,omitempty"`
	Related           []RelatedAsset `json:"relatedCryptographicAssets,omitempty"`
}

// MaterialProperties describes a key or a set of secrets.
type MaterialProperties struct {
	Type           string         `json:"type"`
	State          string         `json:"state,omitempty"`
	CreationDate   string         `json:"creationDate,omitempty"`
	ExpirationDate string         `json:"expirationDate,omitempty"`
	Related        []RelatedAsset `json:"relatedCryptographicAssets,omitempty"`
}

// RelatedAsset points to another asset of the CBOM.
type RelatedAsset struct {
	Type string `json:"type"`
	Ref  string `json:"ref"`
}

// algorithm is a known method: its CycloneDX facts.
type algorithm struct {
	name  string
	props AlgorithmProperties
}

var (
	reMLDSA = regexp.MustCompile(`^ML-DSA-(44|65|87)$`)
	reMLKEM = regexp.MustCompile(`^ML-KEM-(512|768|1024)$`)
	reRSA   = regexp.MustCompile(`^RSA-(\d{3,5})$`)
	reAES   = regexp.MustCompile(`^AES-(128|192|256)-GCM$`)
)

// notMethods are words in the names of methods that are no method of
// their own (a protocol, a mode, a value that says there is none).
var notMethods = map[string]bool{"": true, "?": true, "plain": true, "WebAuthn": true, "TOTP": true}

// algorithmsOf reads the methods out of the text of an entry
// ("Ed25519 + ML-DSA-65", "WebAuthn (ES256 / EdDSA / RS256)", "ECDSA P-256").
func algorithmsOf(text string) []algorithm {
	r := strings.NewReplacer("(", " / ", ")", " / ", ",", " / ", " + ", " / ")
	var out []algorithm
	for _, tok := range strings.Split(r.Replace(text), " / ") {
		tok = strings.TrimSpace(tok)
		if notMethods[tok] {
			continue
		}
		out = append(out, algorithmFor(tok))
	}
	return out
}

// algorithmFor gives the facts of one method. The quantum levels follow
// NIST (ML-DSA-65 and ML-KEM-768: level 3; AES-256: level 5); classical
// public-key methods have none.
func algorithmFor(name string) algorithm {
	a := algorithm{name: name}
	p := &a.props
	switch {
	case reMLDSA.MatchString(name):
		lvl := map[string]int{"44": 2, "65": 3, "87": 5}[reMLDSA.FindStringSubmatch(name)[1]]
		*p = AlgorithmProperties{Primitive: "signature", AlgorithmFamily: "ML-DSA", ParameterSetIdentifier: reMLDSA.FindStringSubmatch(name)[1], NISTQuantumSecurityLevel: lvl}
	case reMLKEM.MatchString(name):
		set := reMLKEM.FindStringSubmatch(name)[1]
		lvl := map[string]int{"512": 1, "768": 3, "1024": 5}[set]
		*p = AlgorithmProperties{Primitive: "kem", AlgorithmFamily: "ML-KEM", ParameterSetIdentifier: set, NISTQuantumSecurityLevel: lvl}
	case reAES.MatchString(name):
		bits := reAES.FindStringSubmatch(name)[1]
		n, _ := strconv.Atoi(bits)
		lvl := map[string]int{"128": 1, "192": 3, "256": 5}[bits]
		*p = AlgorithmProperties{Primitive: "ae", AlgorithmFamily: "AES", ParameterSetIdentifier: bits, Mode: "gcm", ClassicalSecurityLevel: n, NISTQuantumSecurityLevel: lvl}
	case reRSA.MatchString(name):
		*p = AlgorithmProperties{Primitive: "signature", AlgorithmFamily: "RSASSA-PKCS1", ParameterSetIdentifier: reRSA.FindStringSubmatch(name)[1]}
	case name == "Ed25519" || name == "ssh-ed25519" || name == "sk-ssh-ed25519@openssh.com" || name == "EdDSA":
		*p = AlgorithmProperties{Primitive: "signature", AlgorithmFamily: "EdDSA", EllipticCurve: "other/Ed25519", ClassicalSecurityLevel: 128}
		a.name = "Ed25519"
	case name == "X25519":
		*p = AlgorithmProperties{Primitive: "key-agree", AlgorithmFamily: "ECDH", EllipticCurve: "other/Curve25519", ClassicalSecurityLevel: 128}
	case name == "ES256" || name == "ECDSA P-256" || name == "ecdsa-sha2-nistp256" || name == "sk-ecdsa-sha2-nistp256@openssh.com":
		*p = AlgorithmProperties{Primitive: "signature", AlgorithmFamily: "ECDSA", EllipticCurve: "nist/P-256", ClassicalSecurityLevel: 128}
		a.name = "ECDSA P-256"
	case strings.HasPrefix(name, "ECDSA"):
		*p = AlgorithmProperties{Primitive: "signature", AlgorithmFamily: "ECDSA"}
	case name == "RS256" || name == "RSA" || name == "ssh-rsa":
		*p = AlgorithmProperties{Primitive: "signature", AlgorithmFamily: "RSASSA-PKCS1"}
		a.name = "RSA"
	case name == "HMAC-SHA256":
		*p = AlgorithmProperties{Primitive: "mac", AlgorithmFamily: "HMAC", ParameterSetIdentifier: "256", ClassicalSecurityLevel: 256, NISTQuantumSecurityLevel: 5}
	default:
		*p = AlgorithmProperties{Primitive: "unknown"}
	}
	return a
}

// materialType is the kind of key material of an entry.
func materialType(it Item, algs []algorithm) string {
	switch it.Kind {
	case "public":
		return "public-key"
	case "secrets":
		return "secret-key"
	}
	for _, a := range algs {
		if a.props.Primitive == "ae" {
			return "secret-key" // the key file of the vault
		}
	}
	return "private-key"
}

func stamp(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// BuildCBOM makes the CBOM of the entries of the inventory: wiki is the
// name of the wiki, version the version of the program.
func BuildCBOM(items []Item, wiki, version string, now time.Time) BOM {
	b := BOM{BOMFormat: "CycloneDX", SpecVersion: CBOMSpecVersion, SerialNumber: "urn:uuid:" + newUUID(), Version: 1}
	b.Metadata.Timestamp = now.UTC().Format(time.RFC3339)
	b.Metadata.Tools.Components = []Component{{Type: "application", Name: "Enterprise Wiki", Version: version}}
	b.Metadata.Component = &Component{Type: "application", Name: wiki}
	algs := map[string]algorithm{}
	b.Components = []Component{}
	for _, it := range items {
		found := algorithmsOf(it.Algorithm)
		var related []RelatedAsset
		for _, a := range found {
			algs[a.name] = a
			related = append(related, RelatedAsset{Type: "algorithm", Ref: "crypto/algorithm/" + a.name})
		}
		c := Component{Type: "cryptographic-asset", BOMRef: "crypto/" + it.Kind + "/" + it.ID, Name: it.ID, Properties: properties(it)}
		if it.Kind == "certificate" {
			c.CryptoProperties = &CryptoProperties{AssetType: "certificate", CertificateProperties: &CertificateProperties{
				CertificateFormat: "X.509", NotValidAfter: stamp(it.Expires), CreationDate: stamp(it.Created), Related: related}}
		} else {
			state := "active"
			if it.Retired != nil {
				state = "deactivated"
			}
			c.CryptoProperties = &CryptoProperties{AssetType: "related-crypto-material", MaterialProperties: &MaterialProperties{
				Type: materialType(it, found), State: state, CreationDate: stamp(it.Created), ExpirationDate: stamp(it.Expires), Related: related}}
		}
		b.Components = append(b.Components, c)
	}
	names := make([]string, 0, len(algs))
	for n := range algs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		props := algs[n].props
		b.Components = append(b.Components, Component{Type: "cryptographic-asset", BOMRef: "crypto/algorithm/" + n, Name: n,
			CryptoProperties: &CryptoProperties{AssetType: "algorithm", AlgorithmProperties: &props}})
	}
	return b
}

// properties are the facts of the wiki about an entry.
func properties(it Item) []Property {
	out := []Property{{"ewiki:owner", it.Owner}, {"ewiki:purpose", it.Purpose}, {"ewiki:method", it.Algorithm},
		{"ewiki:store", it.Store}, {"ewiki:protected", strconv.FormatBool(it.Protected)}, {"ewiki:light", string(it.Light)}}
	if it.Advice != "" {
		out = append(out, Property{"ewiki:advice", it.Advice})
	}
	if it.Count != nil {
		out = append(out, Property{"ewiki:count", strconv.Itoa(*it.Count)})
	}
	return slices.DeleteFunc(out, func(p Property) bool { return p.Value == "" })
}

// newUUID makes a random UUID (version 4) for the serial number.
func newUUID() string {
	var u [16]byte
	_, _ = rand.Read(u[:])
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}
